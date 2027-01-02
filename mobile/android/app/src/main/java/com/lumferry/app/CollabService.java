package com.lumferry.app;

import android.app.Activity;
import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.app.Service;
import android.content.BroadcastReceiver;
import android.content.ClipData;
import android.content.ClipboardManager;
import android.content.ContentResolver;
import android.content.Context;
import android.content.Intent;
import android.content.IntentFilter;
import android.database.Cursor;
import android.net.Uri;
import android.provider.OpenableColumns;
import android.content.pm.ServiceInfo;
import android.graphics.PixelFormat;
import android.media.projection.MediaProjection;
import android.media.projection.MediaProjectionManager;
import android.os.Build;
import android.os.Handler;
import android.os.IBinder;
import android.os.Looper;
import android.os.PowerManager;
import android.util.Log;

import org.json.JSONObject;

import java.io.InputStream;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.HashMap;
import java.util.Map;
import java.util.concurrent.atomic.AtomicInteger;

/** 前台协同服务：保持 WebSocket 长连接、共享屏幕编码、回传控制、接收文件与剪贴板同步。 */
public class CollabService extends Service {
    private static final String TAG = "LumferryCollab";

    public static final String ACTION_START = "com.lumferry.app.action.START";
    /** 仅重新配对：不申请录屏、不建立投屏，连接 /ws/app 让电脑自动弹出 6 位配对码，成功后保存新令牌并退出。 */
    public static final String ACTION_PAIR_ONLY = "com.lumferry.app.action.PAIR_ONLY";
    /** 电脑端发来 purpose=files 的文件邀请：不录屏、不建立协同，仅经 /ws/transfer 加密接收文件。 */
    public static final String ACTION_RECEIVE_FILES = "com.lumferry.app.action.RECEIVE_FILES";
    public static final String ACTION_STOP = "com.lumferry.app.action.STOP";
    public static final String ACTION_STATE = "com.lumferry.app.action.STATE";
    public static final String ACTION_SEND_LINK = "com.lumferry.app.action.SEND_LINK";
    public static final String ACTION_LINK = "com.lumferry.app.action.LINK";
    public static final String ACTION_PAIR_REQUEST = "com.lumferry.app.action.PAIR_REQUEST";
    public static final String ACTION_PAIR_CODE = "com.lumferry.app.action.PAIR_CODE";
    public static final String ACTION_PAIR_CANCEL = "com.lumferry.app.action.PAIR_CANCEL";
    public static final String ACTION_SEND_FILES = "com.lumferry.app.action.SEND_FILES";
    public static final String ACTION_TRANSFER = "com.lumferry.app.action.TRANSFER";
    public static final String ACTION_CONTROL = "com.lumferry.app.action.CONTROL";
    public static final String ACTION_CONTROL_CHANGED = "com.lumferry.app.action.CONTROL_CHANGED";
    public static final String EXTRA_TRANSFER_ID = "transferId";
    public static final String EXTRA_TRANSFER_NAME = "transferName";
    public static final String EXTRA_TRANSFER_DIR = "transferDir";
    public static final String EXTRA_TRANSFER_STATE = "transferState";
    public static final String EXTRA_TRANSFER_DONE = "transferDone";
    public static final String EXTRA_TRANSFER_TOTAL = "transferTotal";
    public static final String EXTRA_TRANSFER_LOCATION = "transferLocation";
    public static final String EXTRA_TRANSFER_URI = "transferUri";
    public static final String EXTRA_TRANSFER_ERROR = "transferError";
    public static final String EXTRA_FILE_URIS = "fileUris";
    public static final String EXTRA_CONTROL_READY = "controlReady";
    public static final String EXTRA_CONTROL_HINT = "controlHint";
    public static final String EXTRA_HOST = "host";
    public static final String EXTRA_PORT = "port";
    public static final String EXTRA_RESULT_CODE = "resultCode";
    public static final String EXTRA_RESULT_DATA = "resultData";
    public static final String EXTRA_CONNECTED = "connected";
    public static final String EXTRA_AUTHED = "authed";
    public static final String EXTRA_ACTIVE = "active";
    public static final String EXTRA_STATUS = "status";
    public static final String EXTRA_LINK_URL = "linkUrl";
    public static final String EXTRA_LINK_TITLE = "linkTitle";
    public static final String EXTRA_LINK_FROM = "linkFrom";
    public static final String EXTRA_LINK_DIR = "linkDir";
    public static final String EXTRA_PAIR_RID = "pairRid";
    public static final String EXTRA_PAIR_MSG = "pairMsg";
    public static final String EXTRA_PAIR_ERROR = "pairError";
    public static final String EXTRA_PAIR_CODE_VALUE = "pairCode";

    private static final String CHANNEL_ID = "lumferry_collab";
    private static final String CHANNEL_TRANSFER = "lumferry_transfer";
    private static final String CHANNEL_CONTROL = "lumferry_control";
    private static final int NOTI_ID = 1001;
    private static final int NOTI_TRANSFER = 2101;
    private static final int NOTI_CONTROL = 2201;
    private static final int COLLAB_PROTO = 3;
    private static final String PAIR_PREFS = "lumferry_pair";
    private static volatile CollabService INSTANCE;

    /** 用户在首页改了本机名称后调用：若正在协同，立即把新名称（加密 rename）推给电脑端。 */
    public static void onLocalNameChanged() {
        CollabService s = INSTANCE;
        if (s != null) s.sendRenameNow();
    }

    private void sendRenameNow() {
        if (!connected || !authed || !e2eeReady) return;
        try {
            JSONObject o = new JSONObject();
            o.put("t", "rename");
            o.put("name", DeviceProfile.displayName(this));
            sendJson(o);
        } catch (Exception ignored) {
        }
    }

    private final Handler main = new Handler(Looper.getMainLooper());
    private NotificationManager nm;
    private MediaProjectionManager projectionManager;
    private MediaProjection projection;
    private ScreenEncoder encoder;
    private FileReceiver fileReceiver;
    private ClipboardManager clipboardManager;

    private volatile MiniWs ws;
    private volatile boolean connected;
    private volatile boolean authed;
    private volatile boolean e2eeReady;
    private volatile E2ee.Handshake e2eeHandshake;
    private volatile E2ee.Session e2ee;
    private volatile boolean userStop = true;
    private volatile boolean active;
    private volatile boolean fileOnly;
    private volatile boolean pairOnly;
    private volatile boolean receivingAnyFile;
    private volatile String lastStatus = "未连接";
    private volatile String token = "";
    private volatile String pairRid = "";

    private String host;
    private int port = Discovery.DEFAULT_PORT;
    private boolean reconnectScheduled;
    private int reconnectAttempt;
    private String lastPhoneClip = "";
    private String lastPcClip = "";
    private final AtomicInteger outFileSeq = new AtomicInteger(100000);
    private final Map<Integer, String> outFiles = new HashMap<>();
    private final Map<Integer, Long> outFileTotals = new HashMap<>();
    private long lastTransferNotiMs;
    private String lastProgKey = "";
    private long lastProgAt;
    private long lastProgDone;
    private double progBps;
    private long lastControlWarnMs;
    private BroadcastReceiver controlChangedReceiver;
    private final Object txLock = new Object();
    private final java.util.concurrent.ExecutorService txExecutor = java.util.concurrent.Executors.newSingleThreadExecutor(r -> {
        Thread t = new Thread(r, "LumferryTx");
        t.setDaemon(true);
        return t;
    });

    private final Runnable reconnectRunnable = new Runnable() {
        @Override
        public void run() {
            reconnectScheduled = false;
            if (!userStop && active) connectNow();
        }
    };

    // 文件直传模式（不投屏）的兜底：15 秒内没连上或没开始收文件就收尾，避免服务悬着。
    private final Runnable fileReceiveTimeoutRunnable = new Runnable() {
        @Override
        public void run() {
            if (fileOnly && active && !receivingAnyFile) {
                appendLogLine("未收到电脑发来的文件（请确认手机端已升级到最新版并保持光埠快传打开）");
                broadcastTransfer(-1, "", "in", "batch-failed", 0, 0, "", "等待电脑发送文件超时，请重试", "");
                finishFileReceive();
            }
        }
    };

    private final ClipboardManager.OnPrimaryClipChangedListener clipListener =
            () -> main.post(() -> pullClipboard(false));

    @Override
    public void onCreate() {
        super.onCreate();
        INSTANCE = this;
        nm = (NotificationManager) getSystemService(Context.NOTIFICATION_SERVICE);
        projectionManager = (MediaProjectionManager) getSystemService(Context.MEDIA_PROJECTION_SERVICE);
        clipboardManager = (ClipboardManager) getSystemService(Context.CLIPBOARD_SERVICE);
        fileReceiver = new FileReceiver(this);
        fileReceiver.setListener(new FileReceiver.Listener() {
            @Override
            public void onFileBegin(int id, String name, long total) {
                receivingAnyFile = true;
                main.removeCallbacks(fileReceiveTimeoutRunnable);
                broadcastTransfer(id, name, "in", "begin", 0, total, "", "");
                notifyTransferProgress(name, "in", 0, total, true);
            }

            @Override
            public void onFileProgress(int id, String name, long done, long total) {
                broadcastTransfer(id, name, "in", "progress", done, total, "", "");
                long now = System.currentTimeMillis();
                if (now - lastTransferNotiMs >= 300) {
                    lastTransferNotiMs = now;
                    notifyTransferProgress(name, "in", done, total, true);
                }
            }

            @Override
            public void onFileDone(int id, String name, boolean ok, String location, String error, String uri) {
                broadcastTransfer(id, name, "in", ok ? "done" : "failed", 0, 0, location == null ? "" : location, error == null ? "" : error, uri == null ? "" : uri);
                if (ok) {
                    updateStatus("已收到文件：" + name + "（保存到下载/Lumferry）");
                    notifyTransferDone(name, "in", true, "已保存到 下载/Lumferry");
                    appendLogLine("已收到文件：" + name + " → " + location);
                } else {
                    updateStatus("接收文件失败：" + (error == null ? "未知错误" : error));
                    notifyTransferDone(name, "in", false, error == null ? "文件接收失败" : error);
                    appendLogLine("接收文件失败：" + name + "（" + error + "）");
                }
            }
        });
        if (nm != null && Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            NotificationChannel ch = new NotificationChannel(CHANNEL_ID, "多屏协同", NotificationManager.IMPORTANCE_LOW);
            ch.setShowBadge(false);
            nm.createNotificationChannel(ch);
            NotificationChannel tc = new NotificationChannel(CHANNEL_TRANSFER, "文件传输", NotificationManager.IMPORTANCE_HIGH);
            tc.setDescription("发送与接收文件时的进度与完成提示");
            tc.enableVibration(true);
            nm.createNotificationChannel(tc);
            NotificationChannel cc = new NotificationChannel(CHANNEL_CONTROL, "远程控制提醒", NotificationManager.IMPORTANCE_HIGH);
            cc.setDescription("电脑尝试操作手机但无障碍控制未开启时提醒");
            nm.createNotificationChannel(cc);
        }
        controlChangedReceiver = new BroadcastReceiver() {
            @Override
            public void onReceive(Context context, Intent intent) {
                boolean en = intent != null && intent.getBooleanExtra(EXTRA_CONTROL_READY, false);
                if (active && authed && connected) reportControlState(true);
                if (en) updateStatus("电脑远程控制已就绪");
            }
        };
        IntentFilter cf = new IntentFilter(ACTION_CONTROL_CHANGED);
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            registerReceiver(controlChangedReceiver, cf, Context.RECEIVER_NOT_EXPORTED);
        } else {
            registerReceiver(controlChangedReceiver, cf);
        }
        if (clipboardManager != null) {
            try {
                clipboardManager.addPrimaryClipChangedListener(clipListener);
            } catch (Exception ignored) {
            }
        }
    }

    @Override
    public IBinder onBind(Intent intent) {
        return null;
    }

    @Override
    public int onStartCommand(Intent intent, int flags, int startId) {
        if (intent == null) {
            stopSelf();
            return START_NOT_STICKY;
        }
        String action = intent.getAction();
        if (ACTION_SEND_FILES.equals(action)) {
            ArrayList<String> uris = intent.getStringArrayListExtra(EXTRA_FILE_URIS);
            if (uris != null && !uris.isEmpty()) {
                new Thread(() -> sendFilesToPc(uris), "LumferryFileSend").start();
            }
            return START_NOT_STICKY;
        }
        if (ACTION_SEND_LINK.equals(action)) {
            final String url = intent.getStringExtra(EXTRA_LINK_URL);
            final String title = intent.getStringExtra(EXTRA_LINK_TITLE);
            // WebSocket 写入不能在主线程执行（NetworkOnMainThreadException），放到后台线程发送。
            new Thread(() -> {
                boolean ok = sendLink(url, title);
                main.post(() -> {
                    if (ok) broadcastLink(url, title, "电脑", "out");
                    if (!active || userStop) stopSelf();
                });
            }, "LumferryLinkSend").start();
            return START_NOT_STICKY;
        }
        if (ACTION_PAIR_CODE.equals(action)) {
            final String code = intent.getStringExtra(EXTRA_PAIR_CODE_VALUE);
            // WebSocket 写入不能在主线程执行（NetworkOnMainThreadException），放到后台线程发送。
            new Thread(() -> sendPairCode(code), "LumferryPairCode").start();
            return START_NOT_STICKY;
        }
        if (ACTION_STOP.equals(action)) {
            stopCollab("已停止协同", true);
            return START_NOT_STICKY;
        }
        if (ACTION_RECEIVE_FILES.equals(action)) {
            // 正在协同时不抢占投屏会话；桌面端在协同在线时会直接走 /ws/app 加密会话推送文件。
            if (active && authed && !fileOnly) return START_NOT_STICKY;
            String h = intent.getStringExtra(EXTRA_HOST);
            int p = intent.getIntExtra(EXTRA_PORT, Discovery.DEFAULT_PORT);
            if (h == null || h.trim().isEmpty()) {
                stopSelf();
                return START_NOT_STICKY;
            }
            host = h.trim();
            port = p;
            userStop = false;
            active = true;
            authed = false;
            e2eeReady = false;
            e2ee = null;
            e2eeHandshake = null;
            fileOnly = true;
            receivingAnyFile = false;
            pairRid = "";
            loadToken();
            reconnectScheduled = false;
            reconnectAttempt = 0;
            main.removeCallbacks(reconnectRunnable);
            main.removeCallbacks(fileReceiveTimeoutRunnable);
            main.postDelayed(fileReceiveTimeoutRunnable, 15000);
            MiniWs oldFileWs = ws;
            ws = null;
            connected = false;
            closeWsQuietlyAsync(oldFileWs);
            connectNow();
            return START_NOT_STICKY;
        }
        if (ACTION_PAIR_ONLY.equals(action)) {
            String h = intent.getStringExtra(EXTRA_HOST);
            int p = intent.getIntExtra(EXTRA_PORT, Discovery.DEFAULT_PORT);
            if (h == null || h.trim().isEmpty()) {
                stopSelf();
                return START_NOT_STICKY;
            }
            MiniWs oldPairWs = ws;
            ws = null;
            connected = false;
            closeWsQuietlyAsync(oldPairWs);
            stopEncoderAndProjection();
            host = h.trim();
            port = p;
            userStop = false;
            active = true;
            authed = false;
            e2eeReady = false;
            e2ee = null;
            e2eeHandshake = null;
            pairRid = "";
            fileOnly = false;
            pairOnly = true;
            receivingAnyFile = false;
            token = ""; // 重新配对：强制不携带旧令牌，让电脑弹出新的 6 位配对码
            reconnectScheduled = false;
            reconnectAttempt = 0;
            main.removeCallbacks(reconnectRunnable);
            main.removeCallbacks(fileReceiveTimeoutRunnable);
            connectNow();
            return START_NOT_STICKY;
        }
        if (!ACTION_START.equals(action)) {
            return START_NOT_STICKY;
        }
        host = intent.getStringExtra(EXTRA_HOST);
        port = intent.getIntExtra(EXTRA_PORT, Discovery.DEFAULT_PORT);
        if (host == null || host.trim().isEmpty()) {
            stopSelf();
            return START_NOT_STICKY;
        }
        host = host.trim();
        int resultCode = intent.getIntExtra(EXTRA_RESULT_CODE, Activity.RESULT_CANCELED);
        Intent resultData = intent.getParcelableExtra(EXTRA_RESULT_DATA);
        userStop = false;
        active = true;
        authed = false;
        e2eeReady = false;
        e2ee = null;
        e2eeHandshake = null;
        pairRid = "";
        fileOnly = false;
        receivingAnyFile = false;
        main.removeCallbacks(fileReceiveTimeoutRunnable);
        Presence.acquire(this, "collab");
        loadToken();
        reconnectScheduled = false;
        reconnectAttempt = 0;
        main.removeCallbacks(reconnectRunnable);
        startForegroundCompat("正在准备屏幕采集…");

        // 重新开始协同：清理旧连接与旧采集
        MiniWs oldWs = ws;
        ws = null;
        connected = false;
        closeWsQuietlyAsync(oldWs);
        stopEncoderAndProjection();

        if (resultData != null && resultCode == Activity.RESULT_OK) {
            try {
                projection = projectionManager.getMediaProjection(resultCode, resultData);
                projection.registerCallback(new MediaProjection.Callback() {
                    @Override
                    public void onStop() {
                        main.post(() -> {
                            if (!userStop) updateStatus("屏幕采集已被系统停止，请重新开始协同");
                        });
                    }
                }, main);
                encoder = new ScreenEncoder(new ScreenEncoder.Sink() {
                    @Override
                    public void onConfig(byte[] annexB) {
                        sendVideo(1, 0, annexB);
                    }

                    @Override
                    public void onFrame(byte[] annexB, long ptsMs, boolean keyFrame) {
                        sendVideo(keyFrame ? 2 : 0, ptsMs, annexB);
                    }
                });
                encoder.start(this, projection);
            } catch (Exception e) {
                Log.e(TAG, "start screen capture failed", e);
                updateStatus("无法开始屏幕采集：" + e.getMessage());
            }
        }
        if (encoder == null || !encoder.isRunning()) {
            stopCollab("未获得屏幕采集权限", true);
            return START_NOT_STICKY;
        }
        connectNow();
        return START_NOT_STICKY;
    }

    private void startForegroundCompat(String text) {
        lastStatus = text;
        Notification n = buildNotification(text);
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
            startForeground(NOTI_ID, n, ServiceInfo.FOREGROUND_SERVICE_TYPE_MEDIA_PROJECTION);
        } else {
            startForeground(NOTI_ID, n);
        }
        broadcastState(false, text);
    }

    private Notification buildNotification(String text) {
        Intent open = new Intent(this, MainActivity.class);
        open.setFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP | Intent.FLAG_ACTIVITY_CLEAR_TOP);
        int piFlags = PendingIntent.FLAG_UPDATE_CURRENT;
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.M) piFlags |= PendingIntent.FLAG_IMMUTABLE;
        PendingIntent pi = PendingIntent.getActivity(this, 0, open, piFlags);
        // 通知栏直接提供「停止共享屏幕」动作：手机切到后台或锁屏时也能一键停止协同，不必回到 App。
        Intent stop = new Intent(this, CollabService.class);
        stop.setAction(ACTION_STOP);
        PendingIntent stopPi = PendingIntent.getService(this, 1, stop, piFlags);
        Notification.Builder b = Build.VERSION.SDK_INT >= Build.VERSION_CODES.O
                ? new Notification.Builder(this, CHANNEL_ID)
                : new Notification.Builder(this);
        b.setSmallIcon(R.drawable.ic_launcher)
                .setContentTitle("光埠快传 · 多屏协同")
                .setContentText(text)
                .setOngoing(true)
                .setContentIntent(pi)
                .addAction(android.R.drawable.ic_menu_close_clear_cancel, "停止共享屏幕", stopPi);
        return b.build();
    }

    private void updateStatus(String text) {
        lastStatus = text;
        // 仅接收文件模式不占用协同状态与协同通知，避免首页误以为正在共享屏幕。
        if (fileOnly) return;
        if (active && nm != null) {
            try {
                nm.notify(NOTI_ID, buildNotification(text));
            } catch (Exception ignored) {
            }
        }
        broadcastState(connected, text);
    }

    private void broadcastState(boolean conn, String text) {
        if (fileOnly) return;
        Intent i = new Intent(ACTION_STATE);
        i.setPackage(getPackageName());
        i.putExtra(EXTRA_CONNECTED, conn);
        i.putExtra(EXTRA_AUTHED, authed);
        i.putExtra(EXTRA_ACTIVE, active && !userStop);
        i.putExtra(EXTRA_STATUS, text);
        sendBroadcast(i);
    }

    private String tokenKey() {
        return "token_" + host + ":" + port;
    }

    private void loadToken() {
        try {
            token = getSharedPreferences(PAIR_PREFS, MODE_PRIVATE).getString(tokenKey(), "");
        } catch (Exception e) {
            token = "";
        }
    }

    private void saveToken(String value) {
        token = value == null ? "" : value;
        try {
            getSharedPreferences(PAIR_PREFS, MODE_PRIVATE).edit()
                    .putString(tokenKey(), token)
                    .putLong("saved_at_" + host + ":" + port, System.currentTimeMillis()).apply();
        } catch (Exception ignored) {
        }
    }

    /** 记录已配对电脑名称，供首页「已配对电脑 · 一键连接」展示。 */
    private void savePcName(String name) {
        if (name == null || name.trim().isEmpty()) return;
        try {
            getSharedPreferences(PAIR_PREFS, MODE_PRIVATE).edit()
                    .putString("name_" + host + ":" + port, name.trim())
                    .putLong("saved_at_" + host + ":" + port, System.currentTimeMillis()).apply();
        } catch (Exception ignored) {
        }
    }

    private void clearToken() {
        token = "";
        try {
            getSharedPreferences(PAIR_PREFS, MODE_PRIVATE).edit()
                    .remove(tokenKey()).remove("name_" + host + ":" + port).apply();
        } catch (Exception ignored) {
        }
    }

    private void broadcastPairRequest(String rid, String msg, String error) {
        Intent i = new Intent(ACTION_PAIR_REQUEST);
        i.setPackage(getPackageName());
        i.putExtra(EXTRA_PAIR_RID, rid == null ? "" : rid);
        i.putExtra(EXTRA_PAIR_MSG, msg == null ? "" : msg);
        i.putExtra(EXTRA_PAIR_ERROR, error == null ? "" : error);
        sendBroadcast(i);
    }

    private void broadcastPairCancel() {
        Intent i = new Intent(ACTION_PAIR_CANCEL);
        i.setPackage(getPackageName());
        sendBroadcast(i);
    }

    private void connectNow() {
        if (userStop || !active) return;
        main.removeCallbacks(reconnectRunnable);
        updateStatus("正在连接 " + host + ":" + port + "…");
        final MiniWs[] box = new MiniWs[1];
        String wsPath = fileOnly ? "/ws/transfer" : "/ws/app";
        box[0] = new MiniWs(host, port, wsPath, new MiniWs.Listener() {
            @Override
            public void onOpen() {
                if (ws != box[0]) return;
                connected = true;
                authed = false;
                e2eeReady = false;
                e2ee = null;
                e2eeHandshake = null;
                reconnectAttempt = 0;
                try {
                    e2eeHandshake = E2ee.newHandshake();
                } catch (Exception e) {
                    Log.e(TAG, "e2ee keygen failed", e);
                    updateStatus("端到端加密初始化失败：" + e.getMessage());
                    userStop = true;
                    main.post(() -> stopCollab("端到端加密初始化失败，请重新开始协同", true));
                    return;
                }
                sendHello();
                updateStatus("已加密连接 " + host + " · 正在协商会话密钥…");
            }

            @Override
            public void onText(String text) {
                if (ws != box[0]) return;
                handleText(text);
            }

            @Override
            public void onBinary(byte[] data, int offset, int length) {
                if (ws != box[0]) return;
                handleBinary(data, offset, length);
            }

            @Override
            public void onClosed(String reason) {
                if (ws != box[0]) return;
                Log.i(TAG, "ws closed: " + reason + " (fileOnly=" + fileOnly + ")");
                ws = null;
                connected = false;
                authed = false;
                e2eeReady = false;
                e2ee = null;
                e2eeHandshake = null;
                if (!userStop && active) {
                    updateStatus("连接断开（" + reason + "），正在重连…");
                    scheduleReconnect();
                }
            }
        });
        ws = box[0];
        new Thread(() -> {
            try {
                box[0].connect();
            } catch (Exception e) {
                Log.w(TAG, "connect " + host + ":" + port + " failed: " + e.getMessage());
                if (ws == box[0]) {
                    ws = null;
                    connected = false;
                    if (!userStop && active) {
                        updateStatus("连接失败：" + e.getMessage() + "，正在重试…");
                        scheduleReconnect();
                    }
                }
            }
        }, "LumferryWsConnect").start();
    }

    private void scheduleReconnect() {
        if (userStop || !active || reconnectScheduled) return;
        reconnectScheduled = true;
        int delay = Math.min(15000, 2000 * (1 << Math.min(reconnectAttempt, 3)));
        reconnectAttempt++;
        main.postDelayed(reconnectRunnable, delay);
    }

    /** 本机安装实例的稳定随机标识（仅用于电脑端重新配对时替换同一台手机的旧记录，不含隐私）。 */
    private String clientId() {
        try {
            String id = getSharedPreferences(PAIR_PREFS, MODE_PRIVATE).getString("client_id", "");
            if (id == null || id.isEmpty()) {
                id = java.util.UUID.randomUUID().toString().replace("-", "");
                getSharedPreferences(PAIR_PREFS, MODE_PRIVATE).edit().putString("client_id", id).apply();
            }
            return id;
        } catch (Exception e) {
            return "";
        }
    }

    private void sendHello() {
        try {
            E2ee.Handshake hs = e2eeHandshake;
            if (hs == null) return;
            JSONObject o = new JSONObject();
            o.put("t", "hello");
            o.put("v", COLLAB_PROTO);
            String model = (Build.MANUFACTURER + " " + Build.MODEL).trim();
            o.put("name", DeviceProfile.displayName(this));
            o.put("model", Build.MODEL);
            o.put("platform", "android");
            o.put("kind", DeviceProfile.kind(this));
            o.put("clientId", clientId());
            o.put("w", encoder != null ? encoder.getWidth() : 720);
            o.put("h", encoder != null ? encoder.getHeight() : 1280);
            o.put("fps", 30);
            o.put("codec", "avc1.42E01E");
            o.put("pub", hs.pubB64);
            // hello 是加密握手前唯一允许的明文消息；不含令牌、配对码或任何业务数据。
            sendPlainText(o.toString());
        } catch (Exception ignored) {
        }
    }

    private boolean sendPlainText(String text) {
        MiniWs w = ws;
        return w != null && connected && w.sendText(text);
    }

    private void handleE2eeHandshake(JSONObject o) {
        E2ee.Handshake hs = e2eeHandshake;
        if (hs == null || e2eeReady) return;
        if (o.optInt("v", 0) != E2ee.VERSION || !E2ee.ALG.equals(o.optString("alg", ""))) {
            userStop = true;
            main.post(() -> stopCollab("电脑端加密协议不兼容，请更新电脑端后再试", true));
            return;
        }
        try {
            E2ee.Session session = E2ee.finishHandshake(hs, o.optString("pub", ""));
            String pcSas = o.optString("sas", "");
            if (!pcSas.isEmpty() && !pcSas.equals(session.sas)) {
                throw new IllegalStateException("安全校验码不一致");
            }
            e2ee = session;
            e2eeReady = true;
            log("端到端加密已建立（" + E2ee.ALG + "，校验码 " + session.sas + "）");
            JSONObject auth = new JSONObject();
            auth.put("t", "auth");
            if (token != null && !token.isEmpty()) auth.put("token", token);
            sendJson(auth);
            updateStatus(token != null && !token.isEmpty()
                    ? "已加密连接 · 正在验证已配对设备…"
                    : "已加密连接 · 等待电脑配对确认…");
        } catch (Exception e) {
            Log.e(TAG, "e2ee handshake failed", e);
            userStop = true;
            main.post(() -> stopCollab("端到端加密握手失败：" + e.getMessage(), true));
        }
    }

    private void log(String line) {
        Log.i(TAG, line);
    }

    private void sendPairCode(String code) {
        try {
            JSONObject o = new JSONObject();
            o.put("t", "pair");
            o.put("rid", pairRid == null ? "" : pairRid);
            o.put("code", code == null ? "" : code.trim());
            sendJson(o);
        } catch (Exception ignored) {
        }
    }

    /** 加密通道建立后的所有 JSON 都经 AES-256-GCM 密封后以二进制帧发送。 */
    private boolean sendJson(JSONObject o) {
        if (o == null) return false;
        final String text = o.toString();
        // 主线程（如剪贴板监听、无障碍状态广播）不能直接写 socket，统一转到发送线程。
        if (Looper.myLooper() == Looper.getMainLooper()) {
            try {
                txExecutor.execute(() -> sendJsonText(text));
                return true;
            } catch (Exception e) {
                return false;
            }
        }
        return sendJsonText(text);
    }

    private boolean sendJsonText(String text) {
        MiniWs w = ws;
        E2ee.Session s = e2ee;
        if (w == null || !connected || !e2eeReady || s == null) return false;
        try {
            synchronized (txLock) {
                byte[] env = s.sealText(text);
                return w.sendBinary(env);
            }
        } catch (Exception e) {
            Log.w(TAG, "seal text failed", e);
            return false;
        }
    }

    private boolean sendLink(String url, String title) {
        if (url == null || url.trim().isEmpty()) return false;
        if (!authed) return false;
        try {
            JSONObject o = new JSONObject();
            o.put("t", "link");
            o.put("url", url.trim());
            o.put("title", title == null ? "" : title.trim());
            return sendJson(o);
        } catch (Exception e) {
            return false;
        }
    }

    private void broadcastLink(String url, String title, String from, String dir) {
        Intent i = new Intent(ACTION_LINK);
        i.setPackage(getPackageName());
        i.putExtra(EXTRA_LINK_URL, url == null ? "" : url);
        i.putExtra(EXTRA_LINK_TITLE, title == null ? "" : title);
        i.putExtra(EXTRA_LINK_FROM, from == null ? "" : from);
        i.putExtra(EXTRA_LINK_DIR, dir == null ? "in" : dir);
        sendBroadcast(i);
    }

    private void appendLogLine(String line) {
        // 状态广播只用于界面状态；单独发一条日志广播可在不覆盖连接状态的情况下提示链接事件
        Intent i = new Intent(ACTION_LINK);
        i.setPackage(getPackageName());
        i.putExtra(EXTRA_LINK_URL, "");
        i.putExtra(EXTRA_LINK_FROM, line == null ? "" : line);
        i.putExtra(EXTRA_LINK_DIR, "log");
        sendBroadcast(i);
    }

    // ---------- 文件传输提示 / 通知 ----------
    private void broadcastTransfer(int id, String name, String dir, String state, long done, long total, String location, String error) {
        broadcastTransfer(id, name, dir, state, done, total, location, error, "");
    }

    private void broadcastTransfer(int id, String name, String dir, String state, long done, long total, String location, String error, String uri) {
        Intent i = new Intent(ACTION_TRANSFER);
        i.setPackage(getPackageName());
        i.putExtra(EXTRA_TRANSFER_ID, id);
        i.putExtra(EXTRA_TRANSFER_NAME, name == null ? "" : name);
        i.putExtra(EXTRA_TRANSFER_DIR, dir == null ? "in" : dir);
        i.putExtra(EXTRA_TRANSFER_STATE, state == null ? "progress" : state);
        i.putExtra(EXTRA_TRANSFER_DONE, done);
        i.putExtra(EXTRA_TRANSFER_TOTAL, total);
        i.putExtra(EXTRA_TRANSFER_LOCATION, location == null ? "" : location);
        i.putExtra(EXTRA_TRANSFER_ERROR, error == null ? "" : error);
        i.putExtra(EXTRA_TRANSFER_URI, uri == null ? "" : uri);
        sendBroadcast(i);
    }

    private Notification.Builder baseNotification(String channel, String title, String text) {
        Intent open = new Intent(this, MainActivity.class);
        open.setFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP | Intent.FLAG_ACTIVITY_CLEAR_TOP);
        int piFlags = PendingIntent.FLAG_UPDATE_CURRENT;
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.M) piFlags |= PendingIntent.FLAG_IMMUTABLE;
        PendingIntent pi = PendingIntent.getActivity(this, 1, open, piFlags);
        Notification.Builder b = Build.VERSION.SDK_INT >= Build.VERSION_CODES.O
                ? new Notification.Builder(this, channel)
                : new Notification.Builder(this);
        return b.setSmallIcon(R.drawable.ic_launcher)
                .setContentTitle(title)
                .setContentText(text)
                .setContentIntent(pi);
    }

    private static String fmtRate(double bps) {
        if (bps < 1024) return String.format(java.util.Locale.US, "%.0f B/s", Math.max(0, bps));
        if (bps < 1024 * 1024) return String.format(java.util.Locale.US, "%.1f KB/s", bps / 1024.0);
        return String.format(java.util.Locale.US, "%.1f MB/s", bps / (1024.0 * 1024));
    }

    private static String fmtEta(long sec) {
        if (sec <= 1) return "不到 1 秒";
        if (sec < 60) return sec + " 秒";
        return (sec / 60) + " 分 " + (sec % 60) + " 秒";
    }

    private void notifyTransferProgress(String name, String dir, long done, long total, boolean ongoing) {
        if (nm == null) return;
        try {
            String title = "out".equals(dir) ? "正在发送文件到电脑" : "正在接收文件";
            int pct = total > 0 ? (int) Math.max(0, Math.min(100, done * 100 / total)) : -1;
            long now = System.currentTimeMillis();
            String key = dir + "|" + name;
            if (!key.equals(lastProgKey) || done < lastProgDone) {
                lastProgKey = key;
                lastProgAt = now;
                lastProgDone = done;
                progBps = 0;
            } else {
                long dt = now - lastProgAt;
                if (dt >= 250) {
                    double inst = (done - lastProgDone) * 1000.0 / dt;
                    if (inst >= 0) progBps = progBps <= 0 ? inst : progBps * 0.65 + inst * 0.35;
                    lastProgAt = now;
                    lastProgDone = done;
                }
            }
            StringBuilder text = new StringBuilder("「").append(name).append("」");
            if (pct >= 0) text.append(' ').append(pct).append('%');
            if (progBps > 1) {
                text.append(" · ").append(fmtRate(progBps));
                if (total > done) text.append(" · 剩余 ").append(fmtEta((long) Math.ceil((total - done) / progBps)));
            }
            Notification.Builder b = baseNotification(CHANNEL_TRANSFER, title, text.toString());
            if (Build.VERSION.SDK_INT < Build.VERSION_CODES.O) b.setPriority(Notification.PRIORITY_HIGH);
            b.setOngoing(true).setOnlyAlertOnce(true).setProgress(100, Math.max(0, pct), pct < 0);
            nm.notify(NOTI_TRANSFER, b.build());
        } catch (Exception ignored) {
        }
    }

    private void notifyTransferDone(String name, String dir, boolean ok, String detail) {
        if (nm == null) return;
        try {
            String title = "out".equals(dir)
                    ? (ok ? "文件已发送到电脑" : "文件发送失败")
                    : (ok ? "已收到文件" : "文件接收失败");
            Notification.Builder b = baseNotification(CHANNEL_TRANSFER, title, "「" + name + "」" + detail);
            if (Build.VERSION.SDK_INT < Build.VERSION_CODES.O) {
                b.setPriority(Notification.PRIORITY_HIGH);
            } else {
                b.setTimeoutAfter(9000);
            }
            b.setAutoCancel(true);
            nm.notify(NOTI_TRANSFER, b.build());
        } catch (Exception ignored) {
        }
    }

    private void reportControlState(boolean force) {
        if (!connected || !authed || !e2eeReady) return;
        try {
            boolean ready = ControlAccessibilityService.isEnabled();
            JSONObject o = new JSONObject();
            o.put("t", "control");
            o.put("ready", ready);
            o.put("hint", ready ? "" : "手机端尚未开启无障碍控制：请在手机「光埠快传」点「开启电脑控制」开启后即可用鼠标操作");
            sendJson(o);
        } catch (Exception ignored) {
        }
    }

    /** 电脑发来控制操作但手机无障碍服务未开启：立即回传状态并弹出明显提示，避免“点了没反应”。 */
    private void notifyControlMissing() {
        if (ControlAccessibilityService.isEnabled()) return;
        long now = System.currentTimeMillis();
        if (now - lastControlWarnMs < 2500) return;
        lastControlWarnMs = now;
        reportControlState(false);
        String hint = "手机端尚未开启无障碍控制，请在「光埠快传」点「开启电脑控制」";
        Intent i = new Intent(ACTION_CONTROL);
        i.setPackage(getPackageName());
        i.putExtra(EXTRA_CONTROL_READY, false);
        i.putExtra(EXTRA_CONTROL_HINT, hint);
        sendBroadcast(i);
        if (nm != null) {
            try {
                Notification.Builder b = baseNotification(CHANNEL_CONTROL, "需要开启电脑控制", hint);
                if (Build.VERSION.SDK_INT < Build.VERSION_CODES.O) b.setPriority(Notification.PRIORITY_HIGH);
                else b.setTimeoutAfter(8000);
                b.setAutoCancel(true);
                nm.notify(NOTI_CONTROL, b.build());
            } catch (Exception ignored) {
            }
        }
    }

    // ---------- 手机发送文件到电脑 ----------
    private boolean sendSealedBinary(byte[] payload) {
        MiniWs w = ws;
        E2ee.Session s = e2ee;
        if (w == null || !connected || !authed || !e2eeReady || s == null) return false;
        try {
            synchronized (txLock) {
                return w.sendBinary(s.sealBinary(payload));
            }
        } catch (Exception e) {
            Log.w(TAG, "seal binary failed", e);
            return false;
        }
    }

    private void sendFilesToPc(ArrayList<String> uris) {
        if (!connected || !authed || !e2eeReady) {
            broadcastTransfer(0, "", "out", "failed", 0, 0, "", "尚未连接电脑，请先完成协同");
            notifyTransferDone("文件", "out", false, "尚未连接电脑，请先完成协同");
            return;
        }
        for (String raw : uris) {
            if (raw == null || raw.trim().isEmpty()) continue;
            sendOneFile(Uri.parse(raw));
        }
    }

    private void sendOneFile(Uri uri) {
        int id = outFileSeq.incrementAndGet();
        String name = "文件";
        long size = 0;
        ContentResolver cr = getContentResolver();
        Cursor c = null;
        try {
            c = cr.query(uri, new String[]{OpenableColumns.DISPLAY_NAME, OpenableColumns.SIZE}, null, null, null);
            if (c != null && c.moveToFirst()) {
                int ni = c.getColumnIndex(OpenableColumns.DISPLAY_NAME);
                int si = c.getColumnIndex(OpenableColumns.SIZE);
                if (ni >= 0 && !c.isNull(ni)) name = c.getString(ni);
                if (si >= 0 && !c.isNull(si)) size = c.getLong(si);
            }
        } catch (Exception ignored) {
        } finally {
            if (c != null) try {
                c.close();
            } catch (Exception ignored) {
            }
        }
        if (name == null || name.trim().isEmpty()) name = "文件";
        InputStream in = null;
        try {
            in = cr.openInputStream(uri);
            if (in == null) throw new IllegalStateException("无法读取所选文件");
            synchronized (outFiles) {
                outFiles.put(id, name);
                outFileTotals.put(id, size);
            }
            JSONObject begin = new JSONObject();
            begin.put("t", "file-begin");
            begin.put("id", id);
            begin.put("name", name);
            begin.put("size", size);
            if (!sendJson(begin)) throw new IllegalStateException("连接已断开");
            broadcastTransfer(id, name, "out", "begin", 0, size, "", "");
            notifyTransferProgress(name, "out", 0, size, true);
            appendLogLine("开始发送文件：" + name);
            byte[] buf = new byte[32 * 1024];
            long sent = 0;
            long lastNotify = 0;
            int n;
            while ((n = in.read(buf)) > 0) {
                byte[] frame = new byte[5 + n];
                frame[0] = 0x40;
                frame[1] = (byte) ((id >> 24) & 0xFF);
                frame[2] = (byte) ((id >> 16) & 0xFF);
                frame[3] = (byte) ((id >> 8) & 0xFF);
                frame[4] = (byte) (id & 0xFF);
                System.arraycopy(buf, 0, frame, 5, n);
                if (!sendSealedBinary(frame)) throw new IllegalStateException("连接已断开");
                sent += n;
                broadcastTransfer(id, name, "out", "progress", sent, size, "", "");
                long now = System.currentTimeMillis();
                if (now - lastNotify >= 160) {
                    lastNotify = now;
                    notifyTransferProgress(name, "out", sent, size, true);
                }
            }
            JSONObject end = new JSONObject();
            end.put("t", "file-end");
            end.put("id", id);
            if (!sendJson(end)) throw new IllegalStateException("连接已断开");
        } catch (Exception e) {
            synchronized (outFiles) {
                outFiles.remove(id);
                outFileTotals.remove(id);
            }
            String err = e.getMessage() == null ? "发送失败" : e.getMessage();
            broadcastTransfer(id, name, "out", "failed", 0, size, "", err);
            notifyTransferDone(name, "out", false, err);
            appendLogLine("发送文件失败：" + name + "（" + err + "）");
        } finally {
            if (in != null) try {
                in.close();
            } catch (Exception ignored) {
            }
        }
    }

    private void sendVideo(int flags, long ptsMs, byte[] payload) {
        MiniWs w = ws;
        E2ee.Session s = e2ee;
        if (w == null || !connected || !authed || !e2eeReady || s == null || payload == null || payload.length == 0) return;
        if (payload.length > 4 * 1024 * 1024) return;
        byte[] frame = new byte[5 + payload.length];
        frame[0] = (byte) flags;
        frame[1] = (byte) ((ptsMs >> 24) & 0xFF);
        frame[2] = (byte) ((ptsMs >> 16) & 0xFF);
        frame[3] = (byte) ((ptsMs >> 8) & 0xFF);
        frame[4] = (byte) (ptsMs & 0xFF);
        System.arraycopy(payload, 0, frame, 5, payload.length);
        try {
            synchronized (txLock) {
                w.sendBinary(s.sealBinary(frame));
            }
        } catch (Exception e) {
            Log.w(TAG, "seal video failed", e);
        }
    }

    private void handleText(String text) {
        try {
            JSONObject o = new JSONObject(text);
            String t = o.optString("t");
            if (!e2eeReady) {
                // 握手完成前只接受明文 e2ee 握手响应或 reject，其余消息一律忽略。
                if ("e2ee".equals(t)) {
                    handleE2eeHandshake(o);
                } else if ("reject".equals(t)) {
                    String reason = o.optString("reason", "被电脑拒绝");
                    userStop = true;
                    main.post(() -> stopCollab("电脑拒绝连接：" + reason, true));
                }
                return;
            }
            switch (t) {
                case "pair-required": {
                    authed = false;
                    pairRid = o.optString("rid", "");
                    String reason = o.optString("reason", "首次连接需要配对");
                    String pcDisplayName = o.optString("name", "光埠快传");
                    savePcName(pcDisplayName);
                    String msg = pairOnly
                            ? "电脑「" + (pcDisplayName.isEmpty() ? "光埠快传" : pcDisplayName) + "」已自动显示 6 位配对码，在手机上输入即可（电脑端无需任何操作）。"
                            : "电脑「" + (pcDisplayName.isEmpty() ? "光埠快传" : pcDisplayName) + "」首次连接需要确认：请在下方输入电脑屏幕显示的 6 位配对码。";
                    updateStatus(pairOnly ? "等待配对：请输入电脑自动显示的 6 位配对码" : "等待配对：请输入电脑端显示的 6 位配对码");
                    broadcastPairRequest(pairRid, msg, "");
                    break;
                }
                case "pair-result": {
                    if (!o.optBoolean("ok", false)) {
                        String err = o.optString("error", "配对码不正确");
                        boolean fatal = o.optBoolean("fatal", false);
                        if (fatal) {
                            userStop = true;
                            main.post(() -> stopCollab("配对失败：" + err, true));
                        } else {
                            String msg = "电脑「" + host + "」需要配对确认，请重新输入电脑屏幕显示的 6 位配对码。";
                            updateStatus(err);
                            broadcastPairRequest(pairRid, msg, err);
                        }
                    }
                    break;
                }
                case "paired": {
                    if (o.optBoolean("ok", false)) {
                        String tok = o.optString("token", "");
                        if (!tok.isEmpty()) saveToken(tok);
                        pairRid = "";
                        if (pairOnly) {
                            // 仅重新配对成功：不进入投屏，保存好新令牌直接收尾，之后可以正常发送/接收文件。
                            main.post(() -> {
                                pairOnly = false;
                                stopCollab("配对成功 · 已记住这台电脑，可直接发送", true);
                            });
                            break;
                        }
                        updateStatus("配对成功 · 正在建立协同…");
                    }
                    break;
                }
                case "pair-cancelled": {
                    String reason = o.optString("reason", "电脑端已取消配对");
                    userStop = true;
                    main.post(() -> stopCollab("电脑端已取消配对，请重新开始协同", true));
                    break;
                }
                case "unpaired": {
                    String reason = o.optString("reason", "电脑端已解除配对");
                    clearToken();
                    userStop = true;
                    main.post(() -> stopCollab("电脑端已解除配对，请重新开始协同", true));
                    break;
                }
                case "end": {
                    // 电脑端主动断开协同：立即停止共享屏幕与前台服务，并标记 userStop 防止自动重连。
                    String reason = o.optString("reason", o.optString("msg", "电脑端已结束协同"));
                    userStop = true;
                    main.post(() -> stopCollab("电脑端已断开协同：" + reason, true));
                    break;
                }
                case "welcome": {
                    if (pairOnly) {
                        // 仅重新配对模式下电脑随即会发送 welcome，这里不启动投屏/剪贴板逻辑，等配对收尾自动断开。
                        break;
                    }
                    authed = true;
                    pairRid = "";
                    String name = o.optString("name", "电脑");
                    savePcName(name);
                    if (fileOnly) {
                        // 电脑拖文件到本机圆球/发送台直发：只经 /ws/transfer 收文件，不启动录屏采集。
                        updateStatus("已连接 " + name + " · 正在接收电脑发来的文件…");
                        break;
                    }
                    updateStatus("已连接 " + name + " · 端到端加密 · 屏幕已共享");
                    ScreenEncoder e = encoder;
                    if (e != null) {
                        // 自动重连时编码器仍在运行、configSent 已是 true：先重发缓存的 SPS/PPS，
                        // 再请求 IDR，电脑端的新会话才不会只收到裸关键帧而解码失败。
                        e.resendConfig();
                        e.requestKeyFrame();
                    }
                    main.post(() -> pullClipboard(true));
                    reportControlState(true);
                    break;
                }
                case "files-done": {
                    if (fileOnly) {
                        int n = o.optInt("count", 0);
                        appendLogLine("电脑文件已接收完成（" + n + " 个）");
                        broadcastTransfer(-1, "文件", "in", "batch-done", n, 0, "", "", "");
                        main.postDelayed(this::finishFileReceive, 700);
                    }
                    break;
                }
                case "files-error": {
                    if (fileOnly) {
                        String err = o.optString("error", "未知错误");
                        appendLogLine("电脑发送文件失败：" + err);
                        broadcastTransfer(-1, "文件", "in", "batch-failed", 0, 0, "", err, "");
                        main.postDelayed(this::finishFileReceive, 500);
                    }
                    break;
                }
                case "control": {
                    final boolean ready = o.optBoolean("ready", false);
                    final String hint = o.optString("hint", "");
                    main.post(() -> {
                        Intent i = new Intent(ACTION_CONTROL);
                        i.setPackage(getPackageName());
                        i.putExtra(EXTRA_CONTROL_READY, ready);
                        i.putExtra(EXTRA_CONTROL_HINT, hint);
                        sendBroadcast(i);
                    });
                    break;
                }
                case "file-result": {
                    final int fid = o.optInt("id", 0);
                    final boolean ok = o.optBoolean("ok", false);
                    final String err = o.optString("error", "");
                    String savedPath = o.optString("path", "");
                    String fname;
                    long fsize;
                    synchronized (outFiles) {
                        fname = outFiles.remove(fid);
                        Long totalVal = outFileTotals.remove(fid);
                        fsize = totalVal == null ? 0 : totalVal;
                    }
                    if (fname != null) {
                        final String nm = fname;
                        broadcastTransfer(fid, nm, "out", ok ? "done" : "failed", fsize, fsize, savedPath, err);
                        if (ok) {
                            updateStatus("文件已发送到电脑：" + nm);
                            notifyTransferDone(nm, "out", true, "电脑已保存");
                            appendLogLine("文件已发送到电脑：" + nm);
                        } else {
                            notifyTransferDone(nm, "out", false, err.isEmpty() ? "电脑端保存失败" : err);
                            appendLogLine("文件发送失败：" + nm + "（" + (err.isEmpty() ? "电脑端保存失败" : err) + "）");
                        }
                    }
                    break;
                }
                case "reject": {
                    String reason = o.optString("reason", "被电脑拒绝");
                    userStop = true;
                    main.post(() -> stopCollab("电脑拒绝连接：" + reason, true));
                    break;
                }
                case "touch": {
                    final String act = o.optString("act", "move");
                    final float x = (float) o.optDouble("x", 0);
                    final float y = (float) o.optDouble("y", 0);
                    final int w = o.optInt("w", 720);
                    final int h = o.optInt("h", 1280);
                    if (!ControlAccessibilityService.isEnabled()) notifyControlMissing();
                    main.post(() -> {
                        ControlAccessibilityService a = ControlAccessibilityService.get();
                        if (a != null) a.handleTouch(act, x, y, w, h);
                    });
                    break;
                }
                case "scroll": {
                    final float x = (float) o.optDouble("x", 0);
                    final float y = (float) o.optDouble("y", 0);
                    final int w = o.optInt("w", 720);
                    final int h = o.optInt("h", 1280);
                    final float hs = (float) o.optDouble("hs", 0);
                    final float vs = (float) o.optDouble("vs", 0);
                    if (!ControlAccessibilityService.isEnabled()) notifyControlMissing();
                    main.post(() -> {
                        ControlAccessibilityService a = ControlAccessibilityService.get();
                        if (a != null) a.handleScroll(x, y, w, h, hs, vs);
                    });
                    break;
                }
                case "key": {
                    final String key = o.optString("key", "");
                    final int kc = o.optInt("keycode", 0);
                    if (!ControlAccessibilityService.isEnabled()) notifyControlMissing();
                    main.post(() -> {
                        ControlAccessibilityService a = ControlAccessibilityService.get();
                        if (a != null) a.handleKey(key, kc);
                    });
                    break;
                }
                case "text": {
                    final String content = o.optString("text", "");
                    if (!ControlAccessibilityService.isEnabled()) notifyControlMissing();
                    if (!content.isEmpty()) {
                        main.post(() -> {
                            ControlAccessibilityService a = ControlAccessibilityService.get();
                            if (a != null) a.setFocusedText(content);
                        });
                    }
                    break;
                }
                case "clipboard": {
                    final String content = o.optString("text", "");
                    final boolean paste = o.optBoolean("paste", false);
                    main.post(() -> applyPcClipboard(content, paste));
                    break;
                }
                case "power": {
                    final boolean on = o.optBoolean("on", true);
                    main.post(() -> handlePower(on));
                    break;
                }
                case "resetvideo": {
                    ScreenEncoder e = encoder;
                    if (e != null) {
                        // 电脑端页面刷新/重新进入协同：先重发 SPS/PPS 配置帧，再请求关键帧。
                        e.resendConfig();
                        e.requestKeyFrame();
                    }
                    break;
                }
                case "getclipboard": {
                    main.post(() -> pullClipboard(true));
                    break;
                }
                case "link": {
                    final String url = o.optString("url", "");
                    final String title = o.optString("title", "");
                    final String from = o.optString("from", "电脑");
                    if (!url.isEmpty()) {
                        main.post(() -> broadcastLink(url, title, from, "in"));
                    }
                    break;
                }
                case "link-result": {
                    if (!o.optBoolean("ok", true)) {
                        final String err = o.optString("error", "发送失败");
                        main.post(() -> appendLogLine("链接发送失败：" + err));
                    }
                    break;
                }
                case "file-begin": {
                    int id = o.optInt("id", 0);
                    String name = o.optString("name", "lumferry_file");
                    long size = o.optLong("size", 0);
                    receivingAnyFile = true;
                    main.removeCallbacks(fileReceiveTimeoutRunnable);
                    fileReceiver.begin(id, name, size);
                    updateStatus("正在接收文件：" + name);
                    break;
                }
                case "file-end": {
                    int id = o.optInt("id", 0);
                    FileReceiver.Saved saved = fileReceiver.end(id);
                    if (saved != null) {
                        updateStatus("已保存 " + saved.name + " → " + saved.location);
                    }
                    break;
                }
                default:
                    break;
            }
        } catch (Exception e) {
            Log.w(TAG, "bad text message: " + e.getMessage());
        }
    }

    private void handleBinary(byte[] data, int offset, int length) {
        E2ee.Session s = e2ee;
        if (!e2eeReady || s == null) return;
        try {
            byte[] env = (offset == 0 && length == data.length)
                    ? data : Arrays.copyOfRange(data, offset, offset + length);
            E2ee.Opened opened = s.open(env);
            if (opened.kind == E2ee.KIND_TEXT) {
                handleText(new String(opened.data, StandardCharsets.UTF_8));
            } else if (opened.kind == E2ee.KIND_BINARY) {
                handleFileChunk(opened.data, 0, opened.data.length);
            }
        } catch (Exception e) {
            Log.w(TAG, "decrypt failed: " + e.getMessage());
            userStop = true;
            main.post(() -> stopCollab("端到端加密校验失败，已断开连接", true));
        }
    }

    /** 处理已解密的文件分块（0x40 开头）。 */
    private void handleFileChunk(byte[] data, int offset, int length) {
        if (length < 5) return;
        if ((data[offset] & 0xFF) != 0x40) return;
        int id = ((data[offset + 1] & 0xFF) << 24) | ((data[offset + 2] & 0xFF) << 16)
                | ((data[offset + 3] & 0xFF) << 8) | (data[offset + 4] & 0xFF);
        fileReceiver.chunk(id, data, offset + 5, length - 5);
    }

    private void applyPcClipboard(String text, boolean paste) {
        if (clipboardManager == null || text == null) return;
        lastPcClip = text;
        lastPhoneClip = text;
        try {
            clipboardManager.setPrimaryClip(ClipData.newPlainText("Lumferry", text));
        } catch (Exception e) {
            Log.w(TAG, "set clipboard failed: " + e.getMessage());
        }
        if (paste) {
            main.postDelayed(() -> {
                ControlAccessibilityService a = ControlAccessibilityService.get();
                if (a != null) a.pasteFocused();
            }, 180);
        }
    }

    private void pullClipboard(boolean force) {
        if ((!connected || !authed) && !force) return;
        if (clipboardManager == null) return;
        try {
            if (!clipboardManager.hasPrimaryClip()) return;
            ClipData clip = clipboardManager.getPrimaryClip();
            if (clip == null || clip.getItemCount() == 0) return;
            CharSequence cs = clip.getItemAt(0).coerceToText(this);
            if (cs == null) return;
            String text = cs.toString();
            if (text.isEmpty()) return;
            if (text.equals(lastPhoneClip) || text.equals(lastPcClip)) return;
            lastPhoneClip = text;
            JSONObject o = new JSONObject();
            o.put("t", "clipboard");
            o.put("text", text);
            sendJson(o);
        } catch (Exception e) {
            Log.d(TAG, "pull clipboard unavailable: " + e.getMessage());
        }
    }

    private void handlePower(boolean on) {
        if (on) {
            try {
                PowerManager pm = (PowerManager) getSystemService(Context.POWER_SERVICE);
                if (pm != null) {
                    @SuppressWarnings("deprecation")
                    PowerManager.WakeLock wl = pm.newWakeLock(
                            PowerManager.SCREEN_BRIGHT_WAKE_LOCK | PowerManager.ACQUIRE_CAUSES_WAKEUP, "Lumferry:wake");
                    wl.acquire(2500);
                }
            } catch (Exception ignored) {
            }
        } else {
            ControlAccessibilityService a = ControlAccessibilityService.get();
            if (a != null) a.handleKey("power", 26);
        }
    }

    private void stopEncoderAndProjection() {
        ScreenEncoder e = encoder;
        encoder = null;
        if (e != null) {
            try {
                e.stop();
            } catch (Exception ignored) {
            }
        }
        MediaProjection p = projection;
        projection = null;
        if (p != null) {
            try {
                p.stop();
            } catch (Exception ignored) {
            }
        }
    }

    /** 文件直传模式收尾：不触发协同状态广播、不碰投屏采集。 */
    private void finishFileReceive() {
        if (!fileOnly) return;
        main.removeCallbacks(fileReceiveTimeoutRunnable);
        userStop = true;
        active = false;
        connected = false;
        authed = false;
        e2eeReady = false;
        e2ee = null;
        e2eeHandshake = null;
        fileOnly = false;
        MiniWs w = ws;
        ws = null;
        if (w != null) {
            // close() 会发送关闭帧，不能在主线程做网络写入。
            new Thread(() -> {
                try {
                    w.close();
                } catch (Exception ignored) {
                }
            }, "LumferryFileRxClose").start();
        }
        stopSelf();
    }

    private void stopCollab(String status, boolean stopSelf) {
        userStop = true;
        active = false;
        fileOnly = false;
        pairOnly = false;
        main.removeCallbacks(reconnectRunnable);
        main.removeCallbacks(fileReceiveTimeoutRunnable);
        MiniWs w = ws;
        ws = null;
        if (w != null) {
            final MiniWs closeWs = w;
            final E2ee.Session s = e2ee;
            final boolean sendBye = connected && e2eeReady && s != null;
            // close() 会写关闭帧，不能在主线程做网络写入；配对成功收尾、电脑断开等都在主线程调用本方法，必须异步关闭。
            new Thread(() -> {
                if (sendBye) {
                    try {
                        JSONObject bye = new JSONObject();
                        bye.put("t", "bye");
                        synchronized (txLock) {
                            closeWs.sendBinary(s.sealText(bye.toString()));
                        }
                    } catch (Exception ignored) {
                    }
                }
                try {
                    closeWs.close();
                } catch (Exception ignored) {
                }
            }, "LumferryWsClose").start();
        }
        connected = false;
        authed = false;
        e2eeReady = false;
        e2ee = null;
        e2eeHandshake = null;
        pairRid = "";
        broadcastPairCancel();
        Presence.release("collab");
        stopEncoderAndProjection();
        updateStatus(status);
        try {
            stopForeground(STOP_FOREGROUND_REMOVE);
        } catch (Exception ignored) {
        }
        if (stopSelf) stopSelf();
    }

    @Override
    public void onDestroy() {
        if (INSTANCE == this) INSTANCE = null;
        userStop = true;
        main.removeCallbacks(fileReceiveTimeoutRunnable);
        active = false;
        main.removeCallbacksAndMessages(null);
        if (clipboardManager != null) {
            try {
                clipboardManager.removePrimaryClipChangedListener(clipListener);
            } catch (Exception ignored) {
            }
        }
        if (controlChangedReceiver != null) {
            try {
                unregisterReceiver(controlChangedReceiver);
            } catch (Exception ignored) {
            }
            controlChangedReceiver = null;
        }
        Presence.release("collab");
        try {
            txExecutor.shutdownNow();
        } catch (Exception ignored) {
        }
        MiniWs w = ws;
        ws = null;
        if (w != null) closeWsQuietlyAsync(w);
        e2eeReady = false;
        e2ee = null;
        e2eeHandshake = null;
        stopEncoderAndProjection();
        super.onDestroy();
    }

    private void closeWsQuietlyAsync(MiniWs w) {
        if (w == null) return;
        new Thread(() -> {
            try {
                w.close();
            } catch (Exception ignored) {
            }
        }, "LumferryWsClose").start();
    }
}