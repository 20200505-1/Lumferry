package com.lumferry.app;

import android.content.Context;
import android.content.SharedPreferences;

import java.nio.charset.StandardCharsets;
import java.security.SecureRandom;

import javax.crypto.Mac;
import javax.crypto.spec.SecretKeySpec;

/**
 * 光埠快传「附近发现」的本机匿名身份。
 *
 * - 第一次使用时只在本机随机生成 16 字节 ID 与 32 字节密钥（SecureRandom），
 *   不读取 IMEI / Android ID / MAC / 序列号 / 账号，也不上传服务器；
 * - 只写入应用私有 SharedPreferences（lumferry_nearby），清单里 allowBackup=false，
 *   不参与系统云备份；卸载 App 时随 /data/data 下的应用数据一起删除；
 * - Wi-Fi 与蓝牙广播里只放「匿名标签」：HMAC-SHA256(secret, "lumferry-nearby-v1:<10分钟时间片>")
 *   的前 8 字节，每 10 分钟轮换；同一时间片内 Wi-Fi 和蓝牙用同一个标签便于本机合并，
 *   时间片过后无法继续关联；
 * - 稳定 ID 只在本机界面显示，不进入任何广播包。
 */
public final class NearbyIdentity {
    private static final String PREFS = "lumferry_nearby";
    private static final String KEY_ID = "id";
    private static final String KEY_SECRET = "secret";
    private static final String KEY_ENABLED = "enabled";
    public static final int EPOCH_SECONDS = 600;
    public static final int TAG_BYTES = 8;
    private static final String CONTEXT = "lumferry-nearby-v1";

    private NearbyIdentity() {
    }

    private static synchronized SharedPreferences prefs(Context ctx) {
        return ctx.getApplicationContext().getSharedPreferences(PREFS, Context.MODE_PRIVATE);
    }

    private static String randomHex(int bytes) {
        byte[] b = new byte[bytes];
        new SecureRandom().nextBytes(b);
        return toHex(b, bytes);
    }

    static String toHex(byte[] data, int len) {
        StringBuilder sb = new StringBuilder(len * 2);
        for (int i = 0; i < len; i++) {
            sb.append(Character.forDigit((data[i] >> 4) & 0xF, 16));
            sb.append(Character.forDigit(data[i] & 0xF, 16));
        }
        return sb.toString();
    }

    private static String ensureSecret(Context ctx) {
        SharedPreferences sp = prefs(ctx);
        String secret = sp.getString(KEY_SECRET, "");
        if (secret == null || secret.length() != 64 || !isHex(secret)) {
            secret = randomHex(32);
            SharedPreferences.Editor ed = sp.edit().putString(KEY_SECRET, secret);
            String id = sp.getString(KEY_ID, "");
            if (id == null || id.length() != 32 || !isHex(id)) {
                ed.putString(KEY_ID, randomHex(16));
            }
            ed.apply();
        }
        return secret;
    }

    private static String ensureId(Context ctx) {
        SharedPreferences sp = prefs(ctx);
        String id = sp.getString(KEY_ID, "");
        if (id == null || id.length() != 32 || !isHex(id)) {
            ensureSecret(ctx);
            id = sp.getString(KEY_ID, "");
        }
        return id == null ? "" : id.toLowerCase();
    }

    private static boolean isHex(String s) {
        if (s == null || s.isEmpty()) return false;
        for (int i = 0; i < s.length(); i++) {
            char c = s.charAt(i);
            boolean ok = (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F');
            if (!ok) return false;
        }
        return true;
    }

    /** 本机稳定匿名 ID（32 位小写十六进制），只在本地界面/加密通道使用。 */
    public static String idHex(Context ctx) {
        return ensureId(ctx);
    }

    /** 界面展示用短 ID：LF-XXXX-XXXX。 */
    public static String shortId(Context ctx) {
        String id = idHex(ctx).toUpperCase();
        if (id.length() < 8) return "LF-????-????";
        return "LF-" + id.substring(0, 4) + "-" + id.substring(4, 8);
    }

    /** 纯函数：按密钥与 Unix 秒计算 10 分钟时间片的匿名标签（供单测/跨端一致性校验）。 */
    public static String tagForSecretHex(String secretHex, long unixSeconds) {
        try {
            byte[] secret = fromHex(secretHex);
            byte[] key = secret;
            Mac mac = Mac.getInstance("HmacSHA256");
            mac.init(new SecretKeySpec(key, "HmacSHA256"));
            long epoch = Math.floorDiv(unixSeconds, EPOCH_SECONDS);
            byte[] sum = mac.doFinal((CONTEXT + ":" + epoch).getBytes(StandardCharsets.UTF_8));
            return toHex(sum, TAG_BYTES);
        } catch (Exception e) {
            return "";
        }
    }

    private static byte[] fromHex(String hex) {
        int len = hex.length() / 2;
        byte[] out = new byte[len];
        for (int i = 0; i < len; i++) {
            out[i] = (byte) Integer.parseInt(hex.substring(i * 2, i * 2 + 2), 16);
        }
        return out;
    }

    /** 当前时间片的匿名标签（16 位小写十六进制）。 */
    public static String tagHex(Context ctx) {
        return tagAt(ctx, System.currentTimeMillis());
    }

    public static String tagAt(Context ctx, long millis) {
        String secret = ensureSecret(ctx);
        return tagForSecretHex(secret, millis / 1000L);
    }

    public static long epochNow() {
        return System.currentTimeMillis() / 1000L / EPOCH_SECONDS;
    }

    public static String tagShort(String tag) {
        if (tag == null || tag.length() < 4) return "????";
        return tag.substring(0, 4).toUpperCase();
    }

    /** 附近发现总开关，默认开启（卸载即随应用数据删除）。 */
    public static boolean enabled(Context ctx) {
        return prefs(ctx).getBoolean(KEY_ENABLED, true);
    }

    public static void setEnabled(Context ctx, boolean on) {
        prefs(ctx).edit().putBoolean(KEY_ENABLED, on).apply();
    }
}
