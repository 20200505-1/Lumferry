package com.lumferry.app;

import android.Manifest;
import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.content.Context;
import android.content.Intent;
import android.content.SharedPreferences;
import android.content.pm.PackageManager;
import android.graphics.Color;
import android.graphics.drawable.Icon;
import android.os.Build;

import org.json.JSONObject;

import java.io.OutputStream;
import java.net.HttpURLConnection;
import java.net.URL;

/**
 * 光埠快传文件邀请通知：
 * 当手机 App 在前台时由 MainActivity 直接弹确认卡片；当 App 切到后台/锁屏时，
 * 由同一个邀请监听线程保存待确认邀请并发布高优先级通知（带「忽略」「接收」按钮），
 * 用户点通知回到 App（或点接收直接开始接收），避免后台时完全看不到电脑发来的文件邀请。
 */
public final class FileOfferNotifier {
    public static final String CHANNEL_ID = "lumferry_file_offer";
    private static final String PREFS = "lumferry_offer_prefs";
    private static final String KEY_PENDING = "pending_json";
    private static final String KEY_PENDING_AT = "pending_at";
    private static final String KEY_PERM_ASKED = "notif_perm_asked";
    public static final int NOTIF_ID = 20601;
    private static final int PAIR_LOST_NOTIF_ID = 20602;
    private static final long OFFER_TTL_MS = 120_000L;

    public static final String ACTION_ACCEPT = "com.lumferry.app.FILE_OFFER_ACCEPT";
    public static final String ACTION_DECLINE = "com.lumferry.app.FILE_OFFER_DECLINE";
    public static final String EXTRA_OFFER_JSON = "offer_json";
    public static final String EXTRA_ACCEPT_NOW = "accept_now";

    private FileOfferNotifier() {
    }

    public static String buildOffer(String pcName, String ip, int port, int count, long bytes, String jobId) {
        try {
            JSONObject o = new JSONObject();
            o.put("pc", pcName == null ? "电脑" : pcName);
            o.put("ip", ip == null ? "" : ip);
            o.put("port", port);
            o.put("count", count);
            o.put("bytes", bytes);
            o.put("job", jobId == null ? "" : jobId);
            return o.toString();
        } catch (Exception e) {
            return "";
        }
    }

    public static synchronized void savePending(Context ctx, String offerJson) {
        if (ctx == null || offerJson == null || offerJson.isEmpty()) return;
        SharedPreferences sp = ctx.getApplicationContext().getSharedPreferences(PREFS, Context.MODE_PRIVATE);
        sp.edit().putString(KEY_PENDING, offerJson).putLong(KEY_PENDING_AT, System.currentTimeMillis()).apply();
    }

    /** 取出待确认邀请（同时清除）；超过 2 分钟视作过期返回 null。 */
    public static synchronized String consumePending(Context ctx) {
        if (ctx == null) return null;
        SharedPreferences sp = ctx.getApplicationContext().getSharedPreferences(PREFS, Context.MODE_PRIVATE);
        String json = sp.getString(KEY_PENDING, "");
        long at = sp.getLong(KEY_PENDING_AT, 0L);
        sp.edit().remove(KEY_PENDING).remove(KEY_PENDING_AT).apply();
        if (json == null || json.isEmpty()) return null;
        if (at > 0 && System.currentTimeMillis() - at > OFFER_TTL_MS) return null;
        return json;
    }

    public static synchronized void clearPending(Context ctx) {
        if (ctx == null) return;
        ctx.getApplicationContext().getSharedPreferences(PREFS, Context.MODE_PRIVATE)
                .edit().remove(KEY_PENDING).remove(KEY_PENDING_AT).apply();
    }

    /** 是否已经主动弹出过一次 Android 13+ 通知权限系统申请。 */
    public static synchronized boolean wasPermissionPrompted(Context ctx) {
        if (ctx == null) return false;
        return ctx.getApplicationContext().getSharedPreferences(PREFS, Context.MODE_PRIVATE)
                .getBoolean(KEY_PERM_ASKED, false);
    }

    public static synchronized void markPermissionPrompted(Context ctx) {
        if (ctx == null) return;
        ctx.getApplicationContext().getSharedPreferences(PREFS, Context.MODE_PRIVATE)
                .edit().putBoolean(KEY_PERM_ASKED, true).apply();
    }

    /**
     * 综合判断通知是否真的能展示：Android 13+ 运行时权限、系统应用通知开关、以及本应用的「文件接收邀请」渠道是否被关闭。
     * 任意一项关闭都提示用户去开启，避免后台邀请通知静默失效。
     */
    public static boolean notificationsEnabled(Context ctx) {
        if (ctx == null) return false;
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU
                && ctx.checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED) {
            return false;
        }
        try {
            NotificationManager nm = (NotificationManager) ctx.getSystemService(Context.NOTIFICATION_SERVICE);
            if (nm == null) return false;
            if (!nm.areNotificationsEnabled()) return false;
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
                NotificationChannel ch = nm.getNotificationChannel(CHANNEL_ID);
                if (ch != null && ch.getImportance() == NotificationManager.IMPORTANCE_NONE) return false;
            }
            return true;
        } catch (Exception e) {
            return false;
        }
    }

    public static void ensureChannel(Context ctx) {
        if (ctx == null) return;
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.O) return;
        NotificationManager nm = (NotificationManager) ctx.getSystemService(Context.NOTIFICATION_SERVICE);
        if (nm == null) return;
        NotificationChannel ch = new NotificationChannel(CHANNEL_ID, "文件接收邀请", NotificationManager.IMPORTANCE_HIGH);
        ch.setDescription("电脑向手机发送文件时的接收确认提醒");
        ch.enableVibration(true);
        ch.setLockscreenVisibility(Notification.VISIBILITY_PUBLIC);
        nm.createNotificationChannel(ch);
    }

    public static void show(Context ctx, String offerJson) {
        if (ctx == null || offerJson == null || offerJson.isEmpty()) return;
        try {
            JSONObject o = new JSONObject(offerJson);
            String pc = o.optString("pc", "电脑");
            int count = o.optInt("count", 0);
            long bytes = o.optLong("bytes", 0);
            String sizeText = bytes > 0 ? FileOfferNotifier.formatBytes(bytes) : "";
            String title = "电脑「" + pc + "」想发送文件";
            String line = (count > 0 ? "共 " + count + " 个文件" : "电脑发来文件")
                    + (sizeText.isEmpty() ? "" : " · " + sizeText)
                    + " · 端到端加密，点按确认接收";

            ensureChannel(ctx);
            NotificationManager nm = (NotificationManager) ctx.getSystemService(Context.NOTIFICATION_SERVICE);
            if (nm == null) return;

            int flags = PendingIntent.FLAG_UPDATE_CURRENT | PendingIntent.FLAG_IMMUTABLE;

            Intent open = new Intent(ctx, MainActivity.class);
            open.setFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP | Intent.FLAG_ACTIVITY_CLEAR_TOP);
            open.putExtra(EXTRA_OFFER_JSON, offerJson);
            open.putExtra(EXTRA_ACCEPT_NOW, false);
            PendingIntent openPi = PendingIntent.getActivity(ctx, 101, open, flags);

            Intent accept = new Intent(ctx, MainActivity.class);
            accept.setFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP | Intent.FLAG_ACTIVITY_CLEAR_TOP);
            accept.putExtra(EXTRA_OFFER_JSON, offerJson);
            accept.putExtra(EXTRA_ACCEPT_NOW, true);
            PendingIntent acceptPi = PendingIntent.getActivity(ctx, 102, accept, flags);

            Intent decline = new Intent(ctx, FileOfferReceiver.class);
            decline.setAction(ACTION_DECLINE);
            decline.putExtra(EXTRA_OFFER_JSON, offerJson);
            PendingIntent declinePi = PendingIntent.getBroadcast(ctx, 103, decline, flags);

            Notification.Action ignoreAction = new Notification.Action.Builder(
                    Icon.createWithResource(ctx, android.R.drawable.ic_menu_close_clear_cancel), "忽略", declinePi).build();
            Notification.Action acceptAction = new Notification.Action.Builder(
                    Icon.createWithResource(ctx, android.R.drawable.ic_menu_send), "接收", acceptPi).build();

            Notification.Builder b = new Notification.Builder(ctx, CHANNEL_ID)
                    .setSmallIcon(R.drawable.ic_launcher)
                    .setColor(Color.parseColor("#2F7BFF"))
                    .setContentTitle(title)
                    .setContentText(line)
                    .setStyle(new Notification.BigTextStyle().bigText(line))
                    .setPriority(Notification.PRIORITY_HIGH)
                    .setCategory(Notification.CATEGORY_MESSAGE)
                    .setVisibility(Notification.VISIBILITY_PUBLIC)
                    .setAutoCancel(false)
                    .setWhen(System.currentTimeMillis())
                    .setShowWhen(true)
                    .setContentIntent(openPi)
                    .addAction(ignoreAction)
                    .addAction(acceptAction)
                    .setTimeoutAfter(OFFER_TTL_MS);
            nm.notify(NOTIF_ID, b.build());
        } catch (Exception ignored) {
        }
    }

    public static void cancel(Context ctx) {
        if (ctx == null) return;
        try {
            NotificationManager nm = (NotificationManager) ctx.getSystemService(Context.NOTIFICATION_SERVICE);
            if (nm != null) nm.cancel(NOTIF_ID);
        } catch (Exception ignored) {
        }
    }

    /** 收到文件邀请但手机端已没有配对令牌（重装/清除数据/被解除配对）时的提示通知。 */
    public static void showPairingLost(Context ctx, String pcName) {
        if (ctx == null) return;
        try {
            ensureChannel(ctx);
            NotificationManager nm = (NotificationManager) ctx.getSystemService(Context.NOTIFICATION_SERVICE);
            if (nm == null) return;
            String pc = pcName == null || pcName.isEmpty() ? "电脑" : pcName;
            Intent open = new Intent(ctx, MainActivity.class);
            open.setFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP | Intent.FLAG_ACTIVITY_CLEAR_TOP);
            PendingIntent openPi = PendingIntent.getActivity(ctx, 104, open,
                    PendingIntent.FLAG_UPDATE_CURRENT | PendingIntent.FLAG_IMMUTABLE);
            Notification.Builder b = new Notification.Builder(ctx, CHANNEL_ID)
                    .setSmallIcon(R.drawable.ic_launcher)
                    .setColor(Color.parseColor("#2F7BFF"))
                    .setContentTitle("电脑「" + pc + "」想发送文件")
                    .setContentText("配对信息已失效，点按打开光埠快传重新配对")
                    .setStyle(new Notification.BigTextStyle().bigText("手机端没有与这台电脑的配对记录，无法加密接收。请在电脑端解除旧配对后重新配对，或打开光埠快传查看。"))
                    .setPriority(Notification.PRIORITY_HIGH)
                    .setCategory(Notification.CATEGORY_MESSAGE)
                    .setVisibility(Notification.VISIBILITY_PUBLIC)
                    .setAutoCancel(true)
                    .setContentIntent(openPi)
                    .setTimeoutAfter(OFFER_TTL_MS);
            nm.notify(PAIR_LOST_NOTIF_ID, b.build());
        } catch (Exception ignored) {
        }
    }

    public static void cancelPairingLost(Context ctx) {
        if (ctx == null) return;
        try {
            NotificationManager nm = (NotificationManager) ctx.getSystemService(Context.NOTIFICATION_SERVICE);
            if (nm != null) nm.cancel(PAIR_LOST_NOTIF_ID);
        } catch (Exception ignored) {
        }
    }

    /** 后台线程调用：手机通知栏点「忽略」时通知电脑立即结束本次等待。 */
    public static void postDecline(String ip, int port, String jobId) {
        if (ip == null || ip.isEmpty() || port <= 0 || jobId == null || jobId.isEmpty()) return;
        HttpURLConnection conn = null;
        try {
            URL u = new URL("http://" + ip + ":" + port + "/api/app/decline");
            conn = (HttpURLConnection) u.openConnection();
            conn.setConnectTimeout(2500);
            conn.setReadTimeout(2500);
            conn.setRequestMethod("POST");
            conn.setDoOutput(true);
            conn.setRequestProperty("Content-Type", "application/json; charset=utf-8");
            String body = new JSONObject().put("job", jobId).toString();
            try (OutputStream os = conn.getOutputStream()) {
                os.write(body.getBytes("UTF-8"));
            }
            conn.getResponseCode();
        } catch (Exception ignored) {
        } finally {
            if (conn != null) conn.disconnect();
        }
    }

    private static String formatBytes(long v) {
        if (v < 1024) return v + " B";
        if (v < 1024 * 1024) return String.format(java.util.Locale.US, "%.1f KB", v / 1024.0);
        if (v < 1024L * 1024 * 1024) return String.format(java.util.Locale.US, "%.1f MB", v / (1024.0 * 1024));
        return String.format(java.util.Locale.US, "%.2f GB", v / (1024.0 * 1024 * 1024));
    }
}
