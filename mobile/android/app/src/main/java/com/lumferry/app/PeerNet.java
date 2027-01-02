package com.lumferry.app;

import android.content.Context;
import android.net.Uri;
import android.os.Handler;
import android.os.Looper;
import android.util.Log;

import org.json.JSONArray;
import org.json.JSONObject;

import java.io.BufferedInputStream;
import java.io.BufferedOutputStream;
import java.io.DataInputStream;
import java.io.DataOutputStream;
import java.io.File;
import java.io.IOException;
import java.io.InputStream;
import java.net.InetSocketAddress;
import java.net.ServerSocket;
import java.net.Socket;
import java.net.SocketTimeoutException;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;

/**
 * 光埠快传 · 手机 / 平板直连互传（Lumferry Peer Transfer v1）。
 *
 * 发现复用 LUMFERRY_NEARBY_V1（Wi-Fi UDP 广播 + BLE 匿名信标）；建立联系后通过 TCP 53326 直连。
 * 握手与电脑端 /ws/transfer 一样使用 E2EE v3：临时 ECDH P-256 + HKDF-SHA256 + AES-256-GCM，
 * 发起方发送、接收方发送使用方向相反的会话密钥；握手完成后所有 JSON / 文件块都在加密信封里。
 * 帧格式：1 字节类型（0=握手明文 JSON，1=加密文本，2=加密二进制）+ 4 字节大端长度 + 数据。
 */
public final class PeerNet {
    private static final String TAG = "LumferryPeer";
    public static final int PORT = 53326;
    private static final int MAX_FRAME = 4 * 1024 * 1024;
    private static final int CHUNK = 32 * 1024;
    private static final int PROTO = 1;
    private static final int F_PLAIN = 0;
    private static final int F_TEXT = 1;
    private static final int F_BINARY = 2;

    private PeerNet() {
    }

    public static final class SendItem {
        public final String kind;
        public final String uri;
        public final String name;
        public final String content;
        public final long size;

        public SendItem(String kind, String uri, String name, String content, long size) {
            this.kind = kind == null ? "file" : kind;
            this.uri = uri == null ? "" : uri;
            this.name = name == null ? "" : name;
            this.content = content == null ? "" : content;
            this.size = size;
        }
    }

    public interface Progress {
        void onProgress(int pct, String msg);
    }

    public static final class OfferItem {
        public int id;
        public String kind;
        public String name;
        public long size;
        public String content;
    }

    public static final class PeerOffer {
        public String senderName;
        public String senderKind;
        public String sas;
        public String ip;
        public final List<OfferItem> items = new ArrayList<>();

        public int fileCount() {
            int n = 0;
            for (OfferItem it : items) if ("file".equals(it.kind)) n++;
            return n;
        }

        public long totalBytes() {
            long total = 0;
            for (OfferItem it : items) total += Math.max(0, it.size);
            return total;
        }

        public String summary() {
            if (items.isEmpty()) return "空内容";
            StringBuilder sb = new StringBuilder();
            int files = fileCount();
            if (files > 0) sb.append("文件 ").append(files).append(" 个");
            int other = items.size() - files;
            if (other > 0) {
                if (sb.length() > 0) sb.append("、");
                sb.append("文字/链接 ").append(other).append(" 项");
            }
            long total = totalBytes();
            if (total > 0) sb.append("\n总大小 ").append(fmtBytes(total));
            sb.append("\n");
            int shown = Math.min(3, items.size());
            for (int i = 0; i < shown; i++) {
                OfferItem it = items.get(i);
                String nm = "file".equals(it.kind) ? it.name : ("link".equals(it.kind) ? (it.name.isEmpty() ? "链接" : it.name) : "文字消息");
                sb.append(i > 0 ? "、" : "").append(nm);
            }
            if (items.size() > shown) sb.append(" 等 ").append(items.size()).append(" 项");
            return sb.toString();
        }
    }

    /** 接收方确认器：确认卡片点「接收 / 忽略」时调用，后台连接线程阻塞等待结果。 */
    public static final class PeerDecision {
        private boolean decided;
        private boolean accepted;

        public synchronized void accept() {
            if (!decided) {
                decided = true;
                accepted = true;
                notifyAll();
            }
        }

        public synchronized void decline() {
            if (!decided) {
                decided = true;
                accepted = false;
                notifyAll();
            }
        }

        synchronized boolean await(long ms) {
            long end = System.currentTimeMillis() + Math.max(1, ms);
            while (!decided) {
                long left = end - System.currentTimeMillis();
                if (left <= 0) break;
                try {
                    wait(left);
                } catch (InterruptedException e) {
                    Thread.currentThread().interrupt();
                    break;
                }
            }
            return decided && accepted;
        }
    }

    public interface Listener {
        void onPeerSeen(String ip, String name, String kind);

        void onPeerOffer(PeerOffer offer, PeerDecision decision);

        void onPeerReceiveStart(String sender, int count, long bytes);

        void onPeerReceiveProgress(int id, String name, long done, long total);

        void onPeerReceiveDone(int id, String name, long size, String location, String uri);

        void onPeerReceiveFailed(int id, String name, String error);

        void onPeerBatchDone(String sender, int count, long bytes);

        void onPeerBatchFailed(String sender, String error);

        void onPeerText(String sender, String text);

        void onPeerLink(String sender, String url, String title);
    }

    private static final Handler MAIN = new Handler(Looper.getMainLooper());
    private static volatile Listener listener;
    private static volatile ServerSocket server;
    private static volatile boolean running;
    private static Thread acceptThread;

    public static void start(Context ctx, Listener l) {
        listener = l;
        if (running) return;
        final Context app = ctx.getApplicationContext();
        running = true;
        acceptThread = new Thread(() -> {
            ServerSocket ss = null;
            try {
                ss = new ServerSocket();
                ss.setReuseAddress(true);
                ss.bind(new InetSocketAddress(PORT));
                server = ss;
                Log.i(TAG, "peer server listening on " + PORT);
                while (running) {
                    Socket s;
                    try {
                        s = ss.accept();
                    } catch (IOException e) {
                        if (!running) break;
                        Log.w(TAG, "accept failed: " + e.getMessage());
                        continue;
                    }
                    Thread t = new Thread(() -> handleConnection(app, s), "LumferryPeerConn");
                    t.setDaemon(true);
                    t.start();
                }
            } catch (Exception e) {
                Log.w(TAG, "peer server start failed: " + e.getMessage());
            } finally {
                if (ss != null) {
                    try {
                        ss.close();
                    } catch (Exception ignored) {
                    }
                }
                server = null;
            }
        }, "LumferryPeerAccept");
        acceptThread.setDaemon(true);
        acceptThread.start();
    }

    public static void stop() {
        running = false;
        listener = null;
        ServerSocket ss = server;
        server = null;
        if (ss != null) {
            try {
                ss.close();
            } catch (Exception ignored) {
            }
        }
    }

    private static void post(Runnable r) {
        MAIN.post(r);
    }

    /* ==================== 接收方 ==================== */

    private static void handleConnection(Context ctx, Socket s) {
        Listener l = listener;
        if (l == null) {
            closeQuietly(s);
            return;
        }
        DataInputStream in = null;
        DataOutputStream out = null;
        String senderName = "";
        try {
            s.setSoTimeout(15000);
            in = new DataInputStream(new BufferedInputStream(s.getInputStream()));
            out = new DataOutputStream(new BufferedOutputStream(s.getOutputStream()));
            String ip = s.getInetAddress() == null ? "" : s.getInetAddress().getHostAddress();

            JSONObject hello = readPlainJson(in);
            if (hello == null || !"p2p-hello".equals(hello.optString("t")) || hello.optInt("v", 0) != PROTO) {
                throw new IOException("握手版本不匹配");
            }
            String peerPub = hello.optString("pub", "");
            if (peerPub.isEmpty()) throw new IOException("缺少公钥");
            senderName = cleanName(hello.optString("name", ""), "附近设备");
            String senderKind = hello.optString("kind", "phone");
            final String sn = senderName;

            E2ee.Handshake ours = E2ee.newHandshake();
            JSONObject hi = new JSONObject();
            hi.put("t", "p2p-hello");
            hi.put("v", PROTO);
            hi.put("role", "acceptor");
            hi.put("name", DeviceProfile.displayName(ctx));
            hi.put("kind", DeviceProfile.kind(ctx));
            hi.put("pub", ours.pubB64);
            writePlain(out, hi.toString());

            E2ee.Session sec = E2ee.finishHandshakeAsAcceptor(ours, peerPub);
            s.setSoTimeout(120000);
            JSONObject offerJson = readTextJson(in, sec, 120000);
            if (offerJson == null || !"offer".equals(offerJson.optString("t"))) {
                throw new IOException("没有收到发送请求");
            }
            PeerOffer offer = parseOffer(offerJson, ip);
            if (offer.senderName.isEmpty()) offer.senderName = senderName;
            if (offer.senderKind.isEmpty()) offer.senderKind = senderKind;
            if (offer.items.isEmpty()) throw new IOException("发送内容为空");
            final String finalSender = senderName;
            final String finalKind = senderKind;
            post(() -> {
                Listener cur = listener;
                if (cur != null) cur.onPeerSeen(ip, finalSender, finalKind);
            });

            PeerDecision decision = new PeerDecision();
            post(() -> {
                Listener cur = listener;
                if (cur != null) {
                    cur.onPeerOffer(offer, decision);
                } else {
                    decision.decline();
                }
            });
            boolean accepted = decision.await(120000);
            if (!accepted) {
                sendText(out, sec, new JSONObject().put("t", "reject").put("reason", "对方已忽略或等待超时"));
                return;
            }
            sendText(out, sec, new JSONObject().put("t", "accept").put("sas", sec.sas));
            s.setSoTimeout(60000);

            int expectedCount = offer.items.size();
            long expectedBytes = offer.totalBytes();
            post(() -> {
                Listener cur = listener;
                if (cur != null) cur.onPeerReceiveStart(sn, expectedCount, expectedBytes);
            });

            FileReceiver fr = new FileReceiver(ctx);
            final Map<Integer, Long> sizes = new HashMap<>();
            final Map<Integer, String> errors = new HashMap<>();
            fr.setListener(new FileReceiver.Listener() {
                @Override
                public void onFileBegin(int id, String name, long total) {
                }

                @Override
                public void onFileProgress(int id, String name, long done, long total) {
                    post(() -> {
                        Listener cur = listener;
                        if (cur != null) cur.onPeerReceiveProgress(id, name, done, total);
                    });
                }

                @Override
                public void onFileDone(int id, String name, boolean ok, String location, String error, String uri) {
                    if (!ok) errors.put(id, error == null || error.isEmpty() ? "保存文件失败" : error);
                }
            });

            int doneCount = 0;
            long doneBytes = 0;
            boolean batchFailed = false;
            String batchError = "";
            while (true) {
                Frame f = readFrame(in);
                if (f.type == F_BINARY) {
                    E2ee.Opened opened = sec.open(f.data);
                    if (opened.kind != E2ee.KIND_BINARY) continue;
                    byte[] d = opened.data;
                    if (d.length < 6 || (d[0] & 0xFF) != 0x40) continue;
                    int id = ((d[1] & 0xFF) << 24) | ((d[2] & 0xFF) << 16) | ((d[3] & 0xFF) << 8) | (d[4] & 0xFF);
                    fr.chunk(id, d, 5, d.length - 5);
                    continue;
                }
                if (f.type != F_TEXT) continue;
                E2ee.Opened opened = sec.open(f.data);
                if (opened.kind != E2ee.KIND_TEXT) continue;
                JSONObject m = new JSONObject(new String(opened.data, StandardCharsets.UTF_8));
                String t = m.optString("t");
                if ("item-begin".equals(t)) {
                    int id = m.optInt("id", 0);
                    String kind = m.optString("kind", "file");
                    String name = cleanName(m.optString("name", ""), "文件");
                    long size = m.optLong("size", 0);
                    sizes.put(id, Math.max(0, size));
                    if ("file".equals(kind)) {
                        fr.begin(id, name, Math.max(0, size));
                    } else if ("text".equals(kind)) {
                        String text = m.optString("content", "");
                        post(() -> {
                            Listener cur = listener;
                            if (cur != null) cur.onPeerText(sn, text);
                        });
                        doneCount++;
                        sendText(out, sec, new JSONObject().put("t", "item-result").put("id", id).put("ok", true));
                    } else if ("link".equals(kind)) {
                        String url = m.optString("url", "");
                        String title = m.optString("title", "分享的链接");
                        post(() -> {
                            Listener cur = listener;
                            if (cur != null) cur.onPeerLink(sn, url, title);
                        });
                        doneCount++;
                        sendText(out, sec, new JSONObject().put("t", "item-result").put("id", id).put("ok", true));
                    }
                } else if ("item-end".equals(t)) {
                    int id = m.optInt("id", 0);
                    String name = cleanName(m.optString("name", ""), "文件");
                    FileReceiver.Saved saved = fr.end(id);
                    if (saved != null) {
                        long size = sizes.containsKey(id) ? sizes.get(id) : 0;
                        doneCount++;
                        doneBytes += Math.max(0, size);
                        final long fsize = Math.max(0, size);
                        post(() -> {
                            Listener cur = listener;
                            if (cur != null) cur.onPeerReceiveDone(id, saved.name, fsize, saved.location, saved.uri);
                        });
                        sendText(out, sec, new JSONObject().put("t", "item-result").put("id", id).put("ok", true));
                    } else {
                        String err = errors.containsKey(id) ? errors.get(id) : "保存文件失败";
                        batchFailed = true;
                        batchError = err;
                        post(() -> {
                            Listener cur = listener;
                            if (cur != null) cur.onPeerReceiveFailed(id, name, err);
                        });
                        sendText(out, sec, new JSONObject().put("t", "item-result").put("id", id)
                                .put("ok", false).put("error", err));
                    }
                } else if ("done".equals(t)) {
                    sendText(out, sec, new JSONObject().put("t", "done-ack"));
                    final int fc = doneCount;
                    final long fb = doneBytes;
                    final boolean ff = batchFailed;
                    final String fe = batchError;
                    post(() -> {
                        Listener cur = listener;
                        if (cur == null) return;
                        if (ff) cur.onPeerBatchFailed(sn, fe);
                        else cur.onPeerBatchDone(sn, fc, fb);
                    });
                    break;
                }
            }
        } catch (Exception e) {
            String reason = e instanceof SocketTimeoutException ? "等待对方操作超时" : (e.getMessage() == null ? "传输中断" : e.getMessage());
            Log.w(TAG, "peer receive failed: " + reason);
            if (!senderName.isEmpty()) {
                final String sn = senderName;
                post(() -> {
                    Listener cur = listener;
                    if (cur != null) cur.onPeerBatchFailed(sn, reason);
                });
            }
        } finally {
            closeQuietly(s);
        }
    }

    private static PeerOffer parseOffer(JSONObject o, String ip) {
        PeerOffer offer = new PeerOffer();
        offer.senderName = cleanName(o.optString("name", ""), "附近设备");
        offer.senderKind = o.optString("kind", "phone");
        offer.sas = o.optString("sas", "");
        offer.ip = ip;
        JSONArray arr = o.optJSONArray("items");
        if (arr != null) {
            for (int i = 0; i < arr.length(); i++) {
                JSONObject x = arr.optJSONObject(i);
                if (x == null) continue;
                OfferItem it = new OfferItem();
                it.id = x.optInt("id", i + 1);
                it.kind = x.optString("kind", "file");
                it.name = cleanName(x.optString("name", ""), "file".equals(it.kind) ? "文件" : "内容");
                it.size = Math.max(0, x.optLong("size", 0));
                it.content = x.optString("content", "");
                offer.items.add(it);
            }
        }
        return offer;
    }

    /* ==================== 发起方 ==================== */

    public static void send(Context ctx, String host, String targetName, List<SendItem> items, Progress cb) throws Exception {
        if (host == null || host.isEmpty()) throw new IOException("附近设备地址为空");
        if (items == null || items.isEmpty()) throw new IOException("没有待发送内容");
        final Context app = ctx.getApplicationContext();
        Socket s = new Socket();
        DataInputStream in = null;
        DataOutputStream out = null;
        try {
            s.connect(new InetSocketAddress(host, PORT), 8000);
            s.setSoTimeout(15000);
            in = new DataInputStream(new BufferedInputStream(s.getInputStream()));
            out = new DataOutputStream(new BufferedOutputStream(s.getOutputStream()));

            E2ee.Handshake ours = E2ee.newHandshake();
            JSONObject hi = new JSONObject();
            hi.put("t", "p2p-hello");
            hi.put("v", PROTO);
            hi.put("role", "initiator");
            hi.put("name", DeviceProfile.displayName(app));
            hi.put("kind", DeviceProfile.kind(app));
            hi.put("pub", ours.pubB64);
            writePlain(out, hi.toString());

            JSONObject peerHi = readPlainJson(in);
            if (peerHi == null || !"p2p-hello".equals(peerHi.optString("t")) || peerHi.optInt("v", 0) != PROTO) {
                throw new IOException("对方版本过旧，请两台设备都更新到最新版光埠快传");
            }
            String peerPub = peerHi.optString("pub", "");
            if (peerPub.isEmpty()) throw new IOException("对方没有返回加密公钥");
            String realName = cleanName(peerHi.optString("name", ""), targetName == null ? "附近设备" : targetName);
            E2ee.Session sec = E2ee.finishHandshake(ours, peerPub);
            if (cb != null) cb.onProgress(2, "已建立端到端加密 · 校验码 " + sec.sas + "，等待「" + realName + "」确认…");

            long totalBytes = 0;
            for (SendItem it : items) if ("file".equals(it.kind)) totalBytes += Math.max(0, it.size);

            JSONObject offer = new JSONObject();
            offer.put("t", "offer");
            offer.put("name", DeviceProfile.displayName(app));
            offer.put("kind", DeviceProfile.kind(app));
            offer.put("sas", sec.sas);
            JSONArray arr = new JSONArray();
            int seq = 0;
            for (SendItem it : items) {
                JSONObject x = new JSONObject();
                x.put("id", ++seq);
                x.put("kind", it.kind);
                x.put("name", it.name);
                x.put("size", Math.max(0, it.size));
                if ("text".equals(it.kind)) x.put("content", it.content);
                else if ("link".equals(it.kind)) {
                    x.put("url", it.content);
                    x.put("title", it.name.isEmpty() ? "分享的链接" : it.name);
                }
                arr.put(x);
            }
            offer.put("items", arr);
            sendText(out, sec, offer);

            s.setSoTimeout(125000);
            JSONObject res = waitForText(in, sec, 120000, "accept", "reject");
            if ("reject".equals(res.optString("t"))) {
                throw new IOException(res.optString("reason", "对方已忽略"));
            }
            s.setSoTimeout(40000);
            if (cb != null) cb.onProgress(4, "对方已接收，正在发送…");

            long sentBytes = 0;
            long startedAt = System.currentTimeMillis();
            long lastUiAt = 0;
            int totalCount = items.size();
            for (int i = 0; i < totalCount; i++) {
                SendItem it = items.get(i);
                int id = i + 1;
                if ("file".equals(it.kind)) {
                    if (it.uri.isEmpty()) throw new IOException("文件地址为空");
                    long size = Math.max(0, it.size);
                    JSONObject begin = new JSONObject();
                    begin.put("t", "item-begin").put("id", id).put("kind", "file")
                            .put("name", it.name.isEmpty() ? "文件" : it.name).put("size", size);
                    sendText(out, sec, begin);
                    InputStream fin = app.getContentResolver().openInputStream(Uri.parse(it.uri));
                    if (fin == null) throw new IOException("无法读取「" + it.name + "」");
                    try {
                        byte[] buf = new byte[CHUNK];
                        int n;
                        while ((n = fin.read(buf)) > 0) {
                            byte[] frame = new byte[5 + n];
                            frame[0] = 0x40;
                            frame[1] = (byte) ((id >>> 24) & 0xFF);
                            frame[2] = (byte) ((id >>> 16) & 0xFF);
                            frame[3] = (byte) ((id >>> 8) & 0xFF);
                            frame[4] = (byte) (id & 0xFF);
                            System.arraycopy(buf, 0, frame, 5, n);
                            sendBinary(out, sec, frame);
                            sentBytes += n;
                            long now = System.currentTimeMillis();
                            if (cb != null && (now - lastUiAt >= 120 || sentBytes >= totalBytes)) {
                                lastUiAt = now;
                                int pct = totalBytes > 0 ? (int) Math.min(99, sentBytes * 100 / totalBytes) : 50;
                                double secs = Math.max(0.05, (now - startedAt) / 1000.0);
                                double bps = sentBytes / secs;
                                String extra = "";
                                if (bps > 1) {
                                    extra = " · " + fmtRate(bps);
                                    if (totalBytes > sentBytes && bps > 1) {
                                        extra += " · 剩余 " + fmtEta(Math.ceil((totalBytes - sentBytes) / bps));
                                    }
                                }
                                cb.onProgress(pct, "正在发送「" + it.name + "」 " + (totalBytes > 0 ? Math.min(100, sentBytes * 100 / totalBytes) : 0) + "%" + extra);
                            }
                        }
                    } finally {
                        try {
                            fin.close();
                        } catch (Exception ignored) {
                        }
                    }
                    sendText(out, sec, new JSONObject().put("t", "item-end").put("id", id).put("name", it.name));
                    JSONObject r = waitForText(in, sec, 180000, "item-result");
                    if (!r.optBoolean("ok", false)) {
                        throw new IOException(r.optString("error", "对方保存文件失败"));
                    }
                } else if ("link".equals(it.kind)) {
                    JSONObject begin = new JSONObject();
                    begin.put("t", "item-begin").put("id", id).put("kind", "link")
                            .put("title", it.name.isEmpty() ? "分享的链接" : it.name).put("url", it.content);
                    sendText(out, sec, begin);
                    JSONObject r = waitForText(in, sec, 20000, "item-result");
                    if (!r.optBoolean("ok", false)) throw new IOException(r.optString("error", "对方未收到链接"));
                } else {
                    JSONObject begin = new JSONObject();
                    begin.put("t", "item-begin").put("id", id).put("kind", "text").put("content", it.content);
                    sendText(out, sec, begin);
                    JSONObject r = waitForText(in, sec, 20000, "item-result");
                    if (!r.optBoolean("ok", false)) throw new IOException(r.optString("error", "对方未收到文字"));
                }
            }
            sendText(out, sec, new JSONObject().put("t", "done"));
            try {
                waitForText(in, sec, 15000, "done-ack");
            } catch (Exception ignored) {
            }
            if (cb != null) cb.onProgress(100, "已发送到「" + realName + "」· 端到端加密");
        } finally {
            closeQuietly(s);
        }
    }

    /* ==================== 帧与工具 ==================== */

    private static final class Frame {
        int type;
        byte[] data;
    }

    private static Frame readFrame(DataInputStream in) throws IOException {
        int type = in.readUnsignedByte();
        int len = in.readInt();
        if (len < 0 || len > MAX_FRAME) throw new IOException("无效的数据帧长度");
        byte[] data = new byte[len];
        in.readFully(data);
        Frame f = new Frame();
        f.type = type;
        f.data = data;
        return f;
    }

    private static void writeFrame(DataOutputStream out, int type, byte[] data) throws IOException {
        out.writeByte(type);
        out.writeInt(data.length);
        out.write(data);
        out.flush();
    }

    private static void writePlain(DataOutputStream out, String json) throws IOException {
        writeFrame(out, F_PLAIN, json.getBytes(StandardCharsets.UTF_8));
    }

    private static JSONObject readPlainJson(DataInputStream in) throws IOException {
        Frame f = readFrame(in);
        if (f.type != F_PLAIN) throw new IOException("握手帧类型错误");
        try {
            return new JSONObject(new String(f.data, StandardCharsets.UTF_8));
        } catch (Exception e) {
            throw new IOException("握手数据损坏");
        }
    }

    private static void sendText(DataOutputStream out, E2ee.Session sec, JSONObject o) throws IOException {
        try {
            byte[] env = sec.sealText(o.toString());
            writeFrame(out, F_TEXT, env);
        } catch (IOException e) {
            throw e;
        } catch (Exception e) {
            throw new IOException("加密发送失败");
        }
    }

    private static void sendBinary(DataOutputStream out, E2ee.Session sec, byte[] payload) throws IOException {
        try {
            byte[] env = sec.sealBinary(payload);
            writeFrame(out, F_BINARY, env);
        } catch (IOException e) {
            throw e;
        } catch (Exception e) {
            throw new IOException("加密发送文件失败");
        }
    }

    private static JSONObject readTextJson(DataInputStream in, E2ee.Session sec, int timeoutMs) throws Exception {
        Frame f = readFrame(in);
        if (f.type != F_TEXT) throw new IOException("未收到加密请求");
        E2ee.Opened opened = sec.open(f.data);
        if (opened.kind != E2ee.KIND_TEXT) throw new IOException("消息类型错误");
        return new JSONObject(new String(opened.data, StandardCharsets.UTF_8));
    }

    private static JSONObject waitForText(DataInputStream in, E2ee.Session sec, int timeoutMs, String... wants) throws Exception {
        while (true) {
            Frame f = readFrame(in);
            if (f.type != F_TEXT) continue;
            E2ee.Opened opened = sec.open(f.data);
            if (opened.kind != E2ee.KIND_TEXT) continue;
            JSONObject o = new JSONObject(new String(opened.data, StandardCharsets.UTF_8));
            String t = o.optString("t");
            if ("reject".equals(t)) throw new IOException(o.optString("reason", "对方拒绝接收"));
            for (String w : wants) {
                if (w.equals(t)) return o;
            }
        }
    }

    private static String cleanName(String raw, String fallback) {
        String s = raw == null ? "" : raw.trim().replaceAll("[\\p{Cntrl}]", " ");
        if (s.isEmpty()) s = fallback;
        return s.length() > 48 ? s.substring(0, 48) : s;
    }

    private static void closeQuietly(Socket s) {
        if (s != null) {
            try {
                s.close();
            } catch (Exception ignored) {
            }
        }
    }

    public static String fmtBytes(long v) {
        if (v < 1024) return v + " B";
        if (v < 1024 * 1024) return String.format(Locale.US, "%.1f KB", v / 1024.0);
        if (v < 1024L * 1024 * 1024) return String.format(Locale.US, "%.1f MB", v / (1024.0 * 1024));
        return String.format(Locale.US, "%.2f GB", v / (1024.0 * 1024 * 1024));
    }

    public static String fmtRate(double bps) {
        if (bps < 1024) return String.format(Locale.US, "%.0f B/s", bps);
        if (bps < 1024 * 1024) return String.format(Locale.US, "%.1f KB/s", bps / 1024);
        return String.format(Locale.US, "%.1f MB/s", bps / (1024 * 1024));
    }

    public static String fmtEta(double sec) {
        if (sec <= 1) return "不到 1 秒";
        if (sec < 60) return Math.ceil(sec) + " 秒";
        return ((int) Math.floor(sec / 60)) + " 分 " + ((int) Math.ceil(sec % 60)) + " 秒";
    }
}
