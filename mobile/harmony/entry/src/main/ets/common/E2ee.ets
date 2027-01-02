import { cryptoFramework } from '@kit.CryptoArchitectureKit';
import { util } from '@kit.ArkTS';

// 光埠快传双端协同端到端加密（协议 v3），与电脑端 go/appe2ee.go、Android E2ee.java 保持一致。
// 握手：临时 ECDH P-256（双方公钥为 X.509 DER）→ HKDF-SHA256 派生方向独立 AES-256-GCM 会话密钥。
// 信封：[0x01, kind(1=文本/2=二进制), nonce(12), 密文 + 16 字节 tag]，AAD = 前 2 字节。

const ENV_VERSION: number = 1;
export const E2EE_VERSION: number = 1;
export const E2EE_ALG: string = 'P256-HKDF-SHA256-AES256GCM';
export const E2EE_KIND_TEXT: number = 1;
export const E2EE_KIND_BINARY: number = 2;

export interface E2eeOpened {
  kind: number;
  data: Uint8Array;
}

export interface E2eeHandshake {
  privKey: cryptoFramework.PriKey;
  pubDer: Uint8Array;
  pubB64: string;
}

export function utf8Encode(text: string): Uint8Array {
  return new util.TextEncoder().encodeInto(text);
}

export function utf8Decode(data: Uint8Array): string {
  return new util.TextDecoder().decodeToString(data);
}

export function toArrayBuffer(data: Uint8Array): ArrayBuffer {
  return data.buffer.slice(data.byteOffset, data.byteOffset + data.byteLength) as ArrayBuffer;
}

function concatBytes(parts: Uint8Array[]): Uint8Array {
  let total = 0;
  for (let i = 0; i < parts.length; i++) {
    total += parts[i].length;
  }
  const out = new Uint8Array(total);
  let off = 0;
  for (let i = 0; i < parts.length; i++) {
    out.set(parts[i], off);
    off += parts[i].length;
  }
  return out;
}

function sha256Parts(parts: Uint8Array[]): Uint8Array {
  const md = cryptoFramework.createMd('SHA256');
  for (let i = 0; i < parts.length; i++) {
    md.updateSync({ data: parts[i] });
  }
  return md.digestSync().data;
}

async function hkdfSha256(shared: Uint8Array, salt: Uint8Array, info: string): Promise<Uint8Array> {
  const kdf = cryptoFramework.createKdf('HKDF|SHA256');
  const spec: cryptoFramework.HKDFSpec = {
    algName: 'HKDF',
    key: shared,
    salt: salt,
    info: utf8Encode(info),
    keySize: 32
  };
  const out = await kdf.generateSecret(spec);
  return out.data;
}

export async function newE2eeHandshake(): Promise<E2eeHandshake> {
  const gen = cryptoFramework.createAsyKeyGenerator('ECC256');
  const kp = await gen.generateKeyPair();
  const der = kp.pubKey.getEncoded().data;
  const b64 = new util.Base64Helper().encodeToStringSync(der);
  return { privKey: kp.priKey, pubDer: der, pubB64: b64 };
}

export async function finishE2eeHandshake(hs: E2eeHandshake, pcPubB64: string): Promise<E2eeSession> {
  return finishE2eeHandshakeRole(hs, pcPubB64, false);
}

/** 手机 / 平板直连的接收方使用：收发方向与发起方相反，双方 SAS 保持一致。 */
export async function finishE2eeHandshakeAcceptor(hs: E2eeHandshake, initiatorPubB64: string): Promise<E2eeSession> {
  return finishE2eeHandshakeRole(hs, initiatorPubB64, true);
}

async function finishE2eeHandshakeRole(hs: E2eeHandshake, peerPubB64: string, acceptor: boolean): Promise<E2eeSession> {
  const pcDer = new util.Base64Helper().decodeSync(peerPubB64.trim());
  const gen = cryptoFramework.createAsyKeyGenerator('ECC256');
  const peer = gen.convertKeySync({ data: pcDer }, null);
  const ka = cryptoFramework.createKeyAgreement('ECC256');
  const sharedBlob = await ka.generateSecret(hs.privKey, peer.pubKey);
  const shared = sharedBlob.data;
  if (shared.length !== 32) {
    throw new Error('无效的 ECDH 共享密钥');
  }
  // 派生盐与 SAS 始终按「发起方公钥在前、接收方公钥在后」的顺序计算：
  // 普通电脑协同里手机是发起方（hs 是自己）；直连互传的接收方（acceptor）自己是接收方，
  // 必须把对端（发起方）公钥放前面，否则握手双方派生出的会话密钥不一致。
  const firstDer = acceptor ? pcDer : hs.pubDer;
  const secondDer = acceptor ? hs.pubDer : pcDer;
  const salt = sha256Parts([utf8Encode('lumferry-e2ee-v3'), firstDer, secondDer]);
  const phoneToPc = await hkdfSha256(shared, salt, 'lumferry-e2ee-v3-phone-to-pc');
  const pcToPhone = await hkdfSha256(shared, salt, 'lumferry-e2ee-v3-pc-to-phone');
  const sum = sha256Parts([utf8Encode('lumferry-sas-v3'), firstDer, secondDer, shared]);
  const n = (((sum[0] * 256 + sum[1]) * 256 + sum[2]) * 256 + sum[3]) % 1000000;
  let sas = n.toString();
  while (sas.length < 6) {
    sas = '0' + sas;
  }
  return acceptor ? new E2eeSession(pcToPhone, phoneToPc, sas) : new E2eeSession(phoneToPc, pcToPhone, sas);
}

export class E2eeSession {
  readonly sas: string;
  private sendKey: cryptoFramework.SymKey;
  private recvKey: cryptoFramework.SymKey;

  constructor(sendKeyBytes: Uint8Array, recvKeyBytes: Uint8Array, sas: string) {
    const gen = cryptoFramework.createSymKeyGenerator('AES256');
    this.sendKey = gen.convertKeySync({ data: sendKeyBytes });
    this.recvKey = gen.convertKeySync({ data: recvKeyBytes });
    this.sas = sas;
  }

  seal(kind: number, plain: Uint8Array): Uint8Array {
    if (kind !== E2EE_KIND_TEXT && kind !== E2EE_KIND_BINARY) {
      throw new Error('未知的加密消息类型');
    }
    const nonce = cryptoFramework.createRandom().generateRandomSync(12).data;
    const aad = new Uint8Array([ENV_VERSION, kind]);
    const params: cryptoFramework.GcmParamsSpec = {
      algName: 'GcmParamsSpec',
      iv: { data: nonce },
      aad: { data: aad },
      authTag: { data: new Uint8Array(0) }
    };
    const cipher = cryptoFramework.createCipher('AES256|GCM|NoPadding');
    cipher.initSync(cryptoFramework.CryptoMode.ENCRYPT_MODE, this.sendKey, params);
    const ct = cipher.doFinalSync({ data: plain }).data;
    const out = new Uint8Array(2 + 12 + ct.length);
    out[0] = ENV_VERSION;
    out[1] = kind;
    out.set(nonce, 2);
    out.set(ct, 14);
    return out;
  }

  open(env: Uint8Array): E2eeOpened {
    if (env.length < 2 + 12 + 16) {
      throw new Error('加密消息长度不足');
    }
    if (env[0] !== ENV_VERSION) {
      throw new Error('不支持的加密信封版本');
    }
    const kind = env[1];
    if (kind !== E2EE_KIND_TEXT && kind !== E2EE_KIND_BINARY) {
      throw new Error('未知的加密消息类型');
    }
    const nonce = env.slice(2, 14);
    const aad = env.slice(0, 2);
    const ctLen = env.length - 14 - 16;
    const ct = env.slice(14, 14 + ctLen);
    const tag = env.slice(14 + ctLen);
    const params: cryptoFramework.GcmParamsSpec = {
      algName: 'GcmParamsSpec',
      iv: { data: nonce },
      aad: { data: aad },
      authTag: { data: tag }
    };
    const cipher = cryptoFramework.createCipher('AES256|GCM|NoPadding');
    cipher.initSync(cryptoFramework.CryptoMode.DECRYPT_MODE, this.recvKey, params);
    const plain = cipher.doFinalSync({ data: ct }).data;
    return { kind: kind, data: plain };
  }
}