package com.lumferry.app;

import java.math.BigInteger;
import java.nio.charset.StandardCharsets;
import java.security.KeyFactory;
import java.security.KeyPair;
import java.security.KeyPairGenerator;
import java.security.MessageDigest;
import java.security.SecureRandom;
import java.security.spec.ECGenParameterSpec;
import java.security.spec.X509EncodedKeySpec;
import java.util.Base64;

import javax.crypto.Cipher;
import javax.crypto.KeyAgreement;
import javax.crypto.Mac;
import javax.crypto.spec.GCMParameterSpec;
import javax.crypto.spec.SecretKeySpec;

/**
 * 光埠快传双端协同端到端加密（协议 v3，与电脑端 go/appe2ee.go 完全一致）。
 *
 * 握手：手机生成临时 ECDH P-256 密钥对，hello 携带公钥；电脑回复 e2ee 消息（电脑公钥 + 6 位 SAS 校验码）。
 * 双方 ECDH 得到 32 字节共享密钥，HKDF-SHA256 派生方向独立的 AES-256-GCM 会话密钥。
 * 加密信封：[0x01, kind(1=文本/2=二进制), nonce(12), AES-GCM 密文 + 16 字节 tag]，AAD = 前 2 字节。
 */
public final class E2ee {
    public static final int VERSION = 1;
    public static final String ALG = "P256-HKDF-SHA256-AES256GCM";
    public static final int KIND_TEXT = 1;
    public static final int KIND_BINARY = 2;
    private static final int ENV_VERSION = 1;
    private static final int NONCE_LEN = 12;
    private static final int TAG_BITS = 128;
    private static final SecureRandom RNG = new SecureRandom();

    private E2ee() {
    }

    public static final class Handshake {
        private final KeyPair keyPair;
        public final byte[] pubDer;
        public final String pubB64;

        Handshake(KeyPair keyPair, byte[] pubDer) {
            this.keyPair = keyPair;
            this.pubDer = pubDer;
            this.pubB64 = Base64.getEncoder().encodeToString(pubDer);
        }
    }

    public static final class Opened {
        public final int kind;
        public final byte[] data;

        Opened(int kind, byte[] data) {
            this.kind = kind;
            this.data = data;
        }
    }

    public static final class Session {
        private final SecretKeySpec sendKey;
        private final SecretKeySpec recvKey;
        public final String sas;

        Session(byte[] sendKey, byte[] recvKey, String sas) {
            this.sendKey = new SecretKeySpec(sendKey, "AES");
            this.recvKey = new SecretKeySpec(recvKey, "AES");
            this.sas = sas;
        }

        public byte[] sealText(String text) throws Exception {
            return seal(KIND_TEXT, text.getBytes(StandardCharsets.UTF_8));
        }

        public byte[] sealBinary(byte[] payload) throws Exception {
            return seal(KIND_BINARY, payload);
        }

        public byte[] seal(int kind, byte[] plain) throws Exception {
            if (kind != KIND_TEXT && kind != KIND_BINARY) {
                throw new IllegalArgumentException("unknown enc kind");
            }
            byte[] nonce = new byte[NONCE_LEN];
            RNG.nextBytes(nonce);
            byte[] aad = new byte[]{ENV_VERSION, (byte) kind};
            Cipher c = Cipher.getInstance("AES/GCM/NoPadding");
            c.init(Cipher.ENCRYPT_MODE, sendKey, new GCMParameterSpec(TAG_BITS, nonce));
            c.updateAAD(aad);
            byte[] ct = c.doFinal(plain);
            byte[] out = new byte[2 + NONCE_LEN + ct.length];
            out[0] = ENV_VERSION;
            out[1] = (byte) kind;
            System.arraycopy(nonce, 0, out, 2, NONCE_LEN);
            System.arraycopy(ct, 0, out, 2 + NONCE_LEN, ct.length);
            return out;
        }

        public Opened open(byte[] env) throws Exception {
            int minLen = 2 + NONCE_LEN + 16;
            if (env == null || env.length < minLen) {
                throw new IllegalArgumentException("加密消息长度不足");
            }
            if ((env[0] & 0xFF) != ENV_VERSION) {
                throw new IllegalArgumentException("不支持的加密信封版本");
            }
            int kind = env[1] & 0xFF;
            if (kind != KIND_TEXT && kind != KIND_BINARY) {
                throw new IllegalArgumentException("未知的加密消息类型");
            }
            byte[] nonce = new byte[NONCE_LEN];
            System.arraycopy(env, 2, nonce, 0, NONCE_LEN);
            Cipher c = Cipher.getInstance("AES/GCM/NoPadding");
            c.init(Cipher.DECRYPT_MODE, recvKey, new GCMParameterSpec(TAG_BITS, nonce));
            c.updateAAD(new byte[]{env[0], env[1]});
            byte[] plain = c.doFinal(env, 2 + NONCE_LEN, env.length - 2 - NONCE_LEN);
            return new Opened(kind, plain);
        }
    }

    public static Handshake newHandshake() throws Exception {
        KeyPairGenerator gen = KeyPairGenerator.getInstance("EC");
        gen.initialize(new ECGenParameterSpec("secp256r1"), RNG);
        KeyPair kp = gen.generateKeyPair();
        byte[] pubDer = kp.getPublic().getEncoded();
        return new Handshake(kp, pubDer);
    }

    public static Session finishHandshake(Handshake hs, String pcPubB64) throws Exception {
        return finish(hs, pcPubB64, false);
    }

    /** 手机/平板直连时接收方使用：握手派生方向与发起方相反，双方 SAS 保持一致。 */
    public static Session finishHandshakeAsAcceptor(Handshake hs, String initiatorPubB64) throws Exception {
        return finish(hs, initiatorPubB64, true);
    }

    private static Session finish(Handshake hs, String pcPubB64, boolean acceptor) throws Exception {
        if (hs == null || pcPubB64 == null || pcPubB64.trim().isEmpty()) {
            throw new IllegalArgumentException("缺少对端公钥");
        }
        byte[] pcDer = Base64.getDecoder().decode(pcPubB64.trim());
        KeyFactory kf = KeyFactory.getInstance("EC");
        java.security.PublicKey pcPub = kf.generatePublic(new X509EncodedKeySpec(pcDer));

        KeyAgreement ka = KeyAgreement.getInstance("ECDH");
        ka.init(hs.keyPair.getPrivate());
        ka.doPhase(pcPub, true);
        byte[] shared = ka.generateSecret();
        if (shared == null || shared.length != 32) {
            throw new IllegalStateException("无效的 ECDH 共享密钥");
        }

        // 派生盐与 SAS 始终按「发起方公钥在前、接收方公钥在后」的顺序计算：
        // 普通电脑协同里手机是发起方（hs 是自己）；直连互传的接收方（acceptor）自己是接收方，
        // 必须把对端（发起方）公钥放前面，否则握手双方派生出的会话密钥不一致。
        byte[] firstDer = acceptor ? pcDer : hs.pubDer;
        byte[] secondDer = acceptor ? hs.pubDer : pcDer;
        byte[] salt = sha256(concat("lumferry-e2ee-v3".getBytes(StandardCharsets.UTF_8), firstDer, secondDer));
        byte[] phoneToPc = hkdfSha256(shared, salt, "lumferry-e2ee-v3-phone-to-pc");
        byte[] pcToPhone = hkdfSha256(shared, salt, "lumferry-e2ee-v3-pc-to-phone");

        byte[] sasSum = sha256(concat("lumferry-sas-v3".getBytes(StandardCharsets.UTF_8), firstDer, secondDer, shared));
        int n = new BigInteger(1, new byte[]{sasSum[0], sasSum[1], sasSum[2], sasSum[3]})
                .mod(BigInteger.valueOf(1000000)).intValue();
        String sas = String.format(java.util.Locale.US, "%06d", n);
        return acceptor ? new Session(pcToPhone, phoneToPc, sas) : new Session(phoneToPc, pcToPhone, sas);
    }

    private static byte[] hkdfSha256(byte[] secret, byte[] salt, String info) throws Exception {
        Mac mac = Mac.getInstance("HmacSHA256");
        mac.init(new SecretKeySpec(salt, "HmacSHA256"));
        byte[] prk = mac.doFinal(secret);
        mac.init(new SecretKeySpec(prk, "HmacSHA256"));
        mac.update(info.getBytes(StandardCharsets.UTF_8));
        mac.update((byte) 0x01);
        return mac.doFinal();
    }

    private static byte[] sha256(byte[] data) throws Exception {
        MessageDigest md = MessageDigest.getInstance("SHA-256");
        return md.digest(data);
    }

    private static byte[] concat(byte[]... parts) {
        int total = 0;
        for (byte[] p : parts) {
            total += p.length;
        }
        byte[] out = new byte[total];
        int off = 0;
        for (byte[] p : parts) {
            System.arraycopy(p, 0, out, off, p.length);
            off += p.length;
        }
        return out;
    }
}