package com.lumferry.app;

import android.content.ContentResolver;
import android.content.Context;
import android.database.Cursor;
import android.net.Uri;
import android.provider.OpenableColumns;
import android.util.Log;

import org.json.JSONObject;

import java.io.File;
import java.io.InputStream;
import java.nio.charset.StandardCharsets;
import java.util.List;
import java.util.concurrent.BlockingQueue;
import java.util.concurrent.LinkedBlockingQueue;
import java.util.concurrent.TimeUnit;

/**
 * 安卓版「分享详情页」专用发送器（对齐鸿蒙 ShareSender.ets）：
 * 连接电脑 /ws/transfer，复用 E2EE v3 握手与已配对设备令牌，只发送文件 / 链接 / 文字，
 * 不建立投屏会话、不占用当前协同、不要求录屏授权。
 */
public final class TransferSender {
    private static final String TAG = "LumferryTransfer";
    private static final int CHUNK = 32 * 1024;
    private static final int PROTO = 3;

    public interface Progress {
        void onProgress(int pct, String msg);
    }

    public static final class Item {
        public final String kind; // file | link | text
        public final Uri uri;
        public final String name;
        public final String content;
        public final String mime;

        public Item(String kind, Uri uri, String name, String content, String mime) {
            this.kind = kind;
            this.uri = uri;
            this.name = name == null ? "" : name;
            this.content = content == null ? "" : content;
            this.mime = mime == null ? "" : mime;
        }
    }

    private final Context context;
    private final String host;
    private final int port;
    private final String pcName;
    private final String token;
    private final BlockingQueue<JSONObject> inbox = new LinkedBlockingQueue<>();

    private volatile MiniWs ws;
    private volatile E2ee.Session session;
    private E2ee.Handshake handshake;
    private volatile boolean cancelled;
    private int fileSeq;

    public TransferSender(Context context, String host, int port, String pcName, String token) {
        this.context = context.getApplicationContext();
        this.host = host;
        this.port = port;
        this.pcName = pcName == null ? "电脑" : pcName;
        this.token = token == null ? "" : token;
    }

    public void sendAll(List<Item> items, Progress progress) throws Exception {
        if (items == null || items.isEmpty()) return;
        try {
            connectAndAuth();
            int total = items.size();
            for (int i = 0; i < total; i++) {
                Item it = items.get(i);
                double base = i * 100.0 / total;
                double span = 100.0 / total;
                if ("file".equals(it.kind)) {
                    progress.onProgress((int) Math.round(base), "正在发送「" + it.name + "」…");
                    final double b = base, sp = span;
                    sendFile(it, new Progress() {
                        @Override
                        public void onProgress(int pct, String msg) {
                            progress.onProgress((int) Math.round(b + sp * pct / 100.0),
                                    "正在发送「" + it.name + "」 " + pct + "%");
                        }
                    });
                } else if ("link".equals(it.kind)) {
                    progress.onProgress((int) Math.round(base), "正在发送链接…");
                    sendLink(it);
                } else {
                    progress.onProgress((int) Math.round(base), "正在发送文字…");
                    JSONObject o = new JSONObject();
                    o.put("t", "clipboard");
                    o.put("text", it.content);
                    sendJson(o);
                    Thread.sleep(220);
                }
            }
            progress.onProgress(100, "已发送到 " + pcName);
            try {
                JSONObject bye = new JSONObject();
                bye.put("t", "bye");
                sendJson(bye);
            } catch (Exception ignored) {
            }
        } finally {
            close();
        }
    }

    private void connectAndAuth() throws Exception {
        handshake = E2ee.newHandshake();
        MiniWs.Listener listener = new MiniWs.Listener() {
            @Override
            public void onOpen() {
                try {
                    E2ee.Handshake hs = handshake;
                    if (hs == null) return;
                    JSONObject o = new JSONObject();
                    o.put("t", "hello");
                    o.put("v", PROTO);
                    o.put("name", DeviceProfile.displayName(context));
                    o.put("model", android.os.Build.MODEL == null ? "" : android.os.Build.MODEL);
                    o.put("platform", "android");
                    o.put("kind", DeviceProfile.kind(context));
                    o.put("w", 720);
                    o.put("h", 1280);
                    o.put("fps", 30);
                    o.put("codec", "avc1.42E01E");
                    o.put("pub", hs.pubB64);
                    MiniWs w = ws;
                    if (w != null) w.sendText(o.toString());
                } catch (Exception e) {
                    pushClosed("发送加密握手失败");
                }
            }

            @Override
            public void onText(String text) {
                if (session != null) return;
                try {
                    inbox.put(new JSONObject(text));
                } catch (Exception ignored) {
                }
            }

            @Override
            public void onBinary(byte[] data, int offset, int length) {
                E2ee.Session s = session;
                if (s == null) return;
                try {
                    byte[] env = new byte[length];
                    System.arraycopy(data, offset, env, 0, length);
                    E2ee.Opened opened = s.open(env);
                    if (opened.kind == E2ee.KIND_TEXT) {
                        inbox.put(new JSONObject(new String(opened.data, StandardCharsets.UTF_8)));
                    }
                } catch (Exception e) {
                    Log.w(TAG, "open encrypted message failed: " + e.getMessage());
                }
            }

            @Override
            public void onClosed(String reason) {
                pushClosed(reason);
            }
        };
        MiniWs w = new MiniWs(host, port, "/ws/transfer", listener);
        ws = w;
        w.connect();
        if (cancelled) throw new java.io.IOException("发送已取消");

        JSONObject e2ee = waitFor("e2ee", 9000);
        if (e2ee.optInt("v", 0) != E2ee.VERSION || !E2ee.ALG.equals(e2ee.optString("alg", ""))) {
            throw new java.io.IOException("电脑端版本过旧，请更新电脑端光埠快传");
        }
        E2ee.Session s = E2ee.finishHandshake(handshake, e2ee.optString("pub", ""));
        String pcSas = e2ee.optString("sas", "");
        if (!pcSas.isEmpty() && !pcSas.equals(s.sas)) {
            throw new java.io.IOException("安全校验码不一致");
        }
        session = s;
        JSONObject auth = new JSONObject();
        auth.put("t", "auth");
        auth.put("token", token);
        sendJson(auth);
        JSONObject welcome = waitForAny(new String[]{"welcome", "reject"}, 9000);
        if ("reject".equals(welcome.optString("t"))) {
            throw new java.io.IOException(welcome.optString("reason", "电脑拒绝接收"));
        }
    }

    private void pushClosed(String reason) {
        JSONObject o = new JSONObject();
        try {
            o.put("t", "_closed");
            o.put("reason", reason == null || reason.isEmpty() ? "连接已断开" : reason);
        } catch (Exception ignored) {
        }
        inbox.offer(o);
    }

    private JSONObject nextMessage(long timeoutMs) throws Exception {
        long end = System.currentTimeMillis() + Math.max(1, timeoutMs);
        while (true) {
            long left = end - System.currentTimeMillis();
            if (left <= 0) return null;
            JSONObject o = inbox.poll(left, TimeUnit.MILLISECONDS);
            if (o == null) return null;
            String t = o.optString("t");
            if ("_closed".equals(t)) {
                throw new java.io.IOException(o.optString("reason", "连接已断开，请确认电脑端光埠快传已打开"));
            }
            if ("reject".equals(t)) {
                throw new java.io.IOException(o.optString("reason", "电脑拒绝接收"));
            }
            return o;
        }
    }

    private JSONObject waitFor(String want, long timeoutMs) throws Exception {
        long end = System.currentTimeMillis() + timeoutMs;
        while (true) {
            long left = end - System.currentTimeMillis();
            if (left <= 0) break;
            JSONObject o = nextMessage(left);
            if (o == null) break;
            if (want.equals(o.optString("t"))) return o;
        }
        throw new java.io.IOException("等待电脑确认超时");
    }

    private JSONObject waitForAny(String[] wants, long timeoutMs) throws Exception {
        long end = System.currentTimeMillis() + timeoutMs;
        while (true) {
            long left = end - System.currentTimeMillis();
            if (left <= 0) break;
            JSONObject o = nextMessage(left);
            if (o == null) break;
            String t = o.optString("t");
            for (String w : wants) {
                if (w.equals(t)) return o;
            }
        }
        throw new java.io.IOException("等待电脑确认超时");
    }

    private void sendJson(JSONObject o) throws Exception {
        MiniWs w = ws;
        E2ee.Session s = session;
        if (w == null || s == null) throw new java.io.IOException("连接已断开");
        byte[] env = s.sealText(o.toString());
        if (!w.sendBinary(env)) throw new java.io.IOException("连接已断开");
    }

    private void sendBinary(byte[] payload) throws Exception {
        MiniWs w = ws;
        E2ee.Session s = session;
        if (w == null || s == null) throw new java.io.IOException("连接已断开");
        byte[] env = s.sealBinary(payload);
        if (!w.sendBinary(env)) throw new java.io.IOException("连接已断开");
    }

    private void sendLink(Item it) throws Exception {
        JSONObject o = new JSONObject();
        o.put("t", "link");
        o.put("url", it.content);
        o.put("title", it.name.isEmpty() ? "分享的链接" : it.name);
        sendJson(o);
        JSONObject res = waitFor("link-result", 12000);
        if (!res.optBoolean("ok", false)) {
            throw new java.io.IOException(res.optString("error", "电脑未识别到链接"));
        }
    }

    private long querySize(Uri uri) {
        if (uri == null) return 0;
        if ("file".equals(uri.getScheme())) {
            try {
                String p = uri.getPath();
                if (p != null) return new File(p).length();
            } catch (Exception ignored) {
            }
        }
        Cursor c = null;
        try {
            ContentResolver cr = context.getContentResolver();
            c = cr.query(uri, new String[]{OpenableColumns.SIZE}, null, null, null);
            if (c != null && c.moveToFirst()) {
                int idx = c.getColumnIndex(OpenableColumns.SIZE);
                if (idx >= 0 && !c.isNull(idx)) return c.getLong(idx);
            }
        } catch (Exception ignored) {
        } finally {
            if (c != null) {
                try {
                    c.close();
                } catch (Exception ignored) {
                }
            }
        }
        return 0;
    }

    private void sendFile(Item it, Progress progress) throws Exception {
        if (it.uri == null) throw new java.io.IOException("分享文件地址为空");
        long size = querySize(it.uri);
        int id = ++fileSeq;
        String name = it.name.isEmpty() ? "分享文件" : it.name;
        ContentResolver cr = context.getContentResolver();
        InputStream in = cr.openInputStream(it.uri);
        if (in == null) throw new java.io.IOException("无法读取分享文件");
        try {
            JSONObject begin = new JSONObject();
            begin.put("t", "file-begin");
            begin.put("id", id);
            begin.put("name", name);
            begin.put("size", Math.max(0, size));
            sendJson(begin);

            byte[] buf = new byte[CHUNK];
            long sent = 0;
            int n;
            while ((n = in.read(buf)) > 0) {
                if (cancelled) throw new java.io.IOException("发送已取消");
                byte[] frame = new byte[5 + n];
                frame[0] = 0x40;
                frame[1] = (byte) ((id >>> 24) & 0xFF);
                frame[2] = (byte) ((id >>> 16) & 0xFF);
                frame[3] = (byte) ((id >>> 8) & 0xFF);
                frame[4] = (byte) (id & 0xFF);
                System.arraycopy(buf, 0, frame, 5, n);
                sendBinary(frame);
                sent += n;
                if (size > 0) {
                    progress.onProgress((int) Math.round(Math.min(99.0, sent * 100.0 / size)), "正在发送");
                }
            }
            JSONObject end = new JSONObject();
            end.put("t", "file-end");
            end.put("id", id);
            sendJson(end);
            progress.onProgress(100, "正在发送");
            waitFileResult(id, 180000);
        } finally {
            try {
                in.close();
            } catch (Exception ignored) {
            }
        }
    }

    private void waitFileResult(int id, long timeoutMs) throws Exception {
        long end = System.currentTimeMillis() + timeoutMs;
        while (true) {
            long left = end - System.currentTimeMillis();
            if (left <= 0) break;
            JSONObject o = nextMessage(left);
            if (o == null) break;
            String t = o.optString("t");
            if ("file-result".equals(t) && o.optInt("id", -1) == id) {
                if (o.optBoolean("ok", false)) return;
                throw new java.io.IOException(o.optString("error", "电脑保存文件失败"));
            }
        }
        throw new java.io.IOException("等待电脑确认超时");
    }

    public void close() {
        cancelled = true;
        MiniWs w = ws;
        ws = null;
        session = null;
        if (w != null) {
            try {
                w.close();
            } catch (Exception ignored) {
            }
        }
    }
}
