package com.lumferry.app;

import android.content.Context;
import android.net.wifi.WifiManager;
import android.os.Handler;
import android.os.Looper;
import android.util.Log;

import org.json.JSONObject;

import java.net.DatagramPacket;
import java.net.DatagramSocket;
import java.net.InetAddress;
import java.net.InetSocketAddress;
import java.net.InterfaceAddress;
import java.net.NetworkInterface;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.Enumeration;
import java.util.HashSet;
import java.util.Iterator;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.concurrent.ConcurrentHashMap;

/**
 * 光埠快传 Android 端「附近发现」服务（匿名 Wi-Fi 信标 + 蓝牙匿名信标）：
 *
 * - 只广播 LUMFERRY_NEARBY_V1:{v,t,tag,e,proto}，其中 t 只是 phone 或 tablet，
 *   tag 是 NearbyIdentity 生成的 10 分钟轮换匿名标签，不含设备名、型号、平台或硬件标识；
 * - 同一套协议同时发现电脑端和附近另一台安装了光埠快传的手机/平板：
 *   电脑用单播 JSON {"t":"lumferry-pc",...} 回应，Android 对等设备直接广播同类匿名存在包；
 * - 蓝牙扫描到的匿名标签与 Wi-Fi 结果按标签合并，Wi-Fi 广播被路由器隔离时也能用
 *   仅蓝牙方式看到附近设备；只有同一 Wi-Fi 后才会合并为可连接圆球；
 * - 附近发现总开关关闭时停止广播、停止监听、停止蓝牙信标/扫描；已配对设备的
 *   邀请与直连（UDP 53321 / /ws/app）不受影响。
 */
public final class Presence {
    private static final String TAG = "LumferryPresence";
    private static final String DISCOVER = "LUMFERRY_DISCOVER_V1";
    private static final String NEARBY = "LUMFERRY_NEARBY_V1";
    private static final String SEEK = "LUMFERRY_PC_SEEK_V1";
    private static final int DISCOVERY_PORT = Discovery.DISCOVERY_PORT;
    private static final int NEARBY_PROTO = 1;
    private static final long WIFI_TTL_MS = 16000L;
    private static final long BLE_TTL_MS = 32000L;

    public interface Listener {
        void onPcSeen(Discovery.Device device);

        /** 某台附近设备超时或被关闭发现时回调；默认空实现，兼容旧调用方。 */
        default void onDeviceGone(String key) {
        }
    }

    private static final Object LOCK = new Object();
    private static final Set<String> owners = new HashSet<>();
    private static final Map<String, Discovery.Device> devices = new ConcurrentHashMap<>();
    private static volatile boolean running;
    private static volatile DatagramSocket socket;
    private static Thread thread;
    private static volatile Listener listener;
    private static volatile Context appContext;
    private static volatile byte[] nearbyBytes;
    private static volatile long nearbyEpoch = -1;
    private static final Handler MAIN = new Handler(Looper.getMainLooper());

    private Presence() {
    }

    public static void setListener(Listener l) {
        listener = l;
    }

    /** 增加一个保活持有者（界面或协同前台服务），全部释放后停止发现。 */
    public static void acquire(Context ctx, String owner) {
        final Context appCtx = ctx.getApplicationContext();
        synchronized (LOCK) {
            appContext = appCtx;
            owners.add(owner);
            syncLocked();
        }
    }

    public static void release(String owner) {
        synchronized (LOCK) {
            owners.remove(owner);
            syncLocked();
        }
    }

    /** 用户改名后调用：新版匿名广播不再携带名称，名称只在配对/E2EE 握手后交换，因此这里无需改广播内容。 */
    public static void refreshHello() {
        // 保留方法签名，避免调用方分支；名称不再进入局域网广播。
    }

    /** 附近发现总开关：关闭后立即停止 Wi-Fi/蓝牙信标，已配对设备仍可直连。 */
    public static void setEnabled(Context ctx, boolean enabled) {
        final Context appCtx = ctx.getApplicationContext();
        synchronized (LOCK) {
            appContext = appCtx;
            NearbyIdentity.setEnabled(appCtx, enabled);
            syncLocked();
        }
    }

    public static boolean isRunning() {
        return running;
    }

    public static String bleStatus() {
        return NearbyBle.status();
    }

    private static void syncLocked() {
        Context ctx = appContext;
        boolean should = !owners.isEmpty() && ctx != null && NearbyIdentity.enabled(ctx);
        if (should && !running) {
            running = true;
            nearbyBytes = null;
            nearbyEpoch = -1;
            devices.clear();
            NearbyBle.setListener(Presence::onBlePeerTag);
            NearbyBle.start(ctx);
            thread = new Thread(() -> loop(ctx), "LumferryPresence");
            thread.setDaemon(true);
            thread.start();
        } else if (!should && running) {
            running = false;
            DatagramSocket s = socket;
            socket = null;
            if (s != null) {
                try {
                    s.close();
                } catch (Exception ignored) {
                }
            }
            NearbyBle.setListener(null);
            NearbyBle.stop();
            clearDevices();
            thread = null;
        }
    }

    private static void clearDevices() {
        List<String> keys = new ArrayList<>(devices.keySet());
        devices.clear();
        final Listener l = listener;
        if (l != null) {
            MAIN.post(() -> {
                for (String k : keys) l.onDeviceGone(k);
            });
        }
    }

    private static void remember(final Discovery.Device d) {
        if (d == null) return;
        final String newKey = d.key();
        List<String> replaced = new ArrayList<>();
        for (Map.Entry<String, Discovery.Device> e : devices.entrySet()) {
            String ok = e.getKey();
            if (ok.equals(newKey)) continue;
            Discovery.Device old = e.getValue();
            if (old == null) continue;
            // 同一台电脑换了轮换标签：按 IP+端口 合并，避免出现两个电脑圆球。
            boolean samePc = d.isPc() && old.isPc() && !d.ip.isEmpty() && d.ip.equals(old.ip) && d.port == old.port;
            // 仅蓝牙匿名设备刚收到同一标签的 Wi-Fi 包：把旧的无 IP 条目替换为可连接/带 IP 的新条目。
            boolean upgradedFromBle = !old.isPc() && !d.ip.isEmpty() && !old.ip.isEmpty() && d.ip.equals(old.ip);
            boolean sameTagToWifi = d.tag.length() == 16 && d.tag.equalsIgnoreCase(old.tag) && !d.ip.isEmpty();
            // 蓝牙只扫到标签、还没收到 Wi-Fi 包时，同一标签已有 LAN 条目就只更新该条目（key 相同）；
            // 这里只清理「旧条目无 IP 或与当前同 IP」的重复项。
            if (samePc || upgradedFromBle || sameTagToWifi) replaced.add(ok);
        }
        devices.put(newKey, d);
        final Listener l = listener;
        if (l != null) {
            for (final String k : replaced) {
                devices.remove(k);
                MAIN.post(() -> l.onDeviceGone(k));
            }
            MAIN.post(() -> l.onPcSeen(d));
        } else {
            for (String k : replaced) devices.remove(k);
        }
    }

    private static void pruneStale(long now) {
        Iterator<Map.Entry<String, Discovery.Device>> it = devices.entrySet().iterator();
        while (it.hasNext()) {
            Map.Entry<String, Discovery.Device> e = it.next();
            Discovery.Device d = e.getValue();
            if (d == null) {
                it.remove();
                continue;
            }
            long ttl = "ble".equals(d.via) ? BLE_TTL_MS : WIFI_TTL_MS;
            if (now - d.seenAt > ttl) {
                it.remove();
                final Listener l = listener;
                final String key = e.getKey();
                if (l != null) MAIN.post(() -> l.onDeviceGone(key));
            }
        }
    }

    private static void onBlePeerTag(String tag, int rssi, String bleKind) {
        if (tag == null || !isValidTag(tag)) return;
        final Context ctx = appContext;
        String ownTag = ctx == null ? "" : NearbyIdentity.tagHex(ctx);
        if (tag.equalsIgnoreCase(ownTag)) return; // 忽略自己
        long now = System.currentTimeMillis();
        String kind = normalizeBleKind(bleKind);
        Discovery.Device existing = null;
        for (Discovery.Device d : devices.values()) {
            if (d != null && tag.equalsIgnoreCase(d.tag)) {
                existing = d;
                break;
            }
        }
        if (existing != null) {
            String nextVia = existing.pc ? "wifi+ble" : (existing.via.contains("wifi") ? "wifi+ble" : "ble");
            String nextKind = existing.pc ? "pc" : (("phone".equals(kind) || "tablet".equals(kind)) ? kind : existing.kind);
            String name = existing.name;
            if (!existing.pc && ("phone".equals(nextKind) || "tablet".equals(nextKind))) {
                name = nearbyName(nextKind, tag);
            }
            int nextRssi = existing.rssi == 0 ? rssi : Math.max(existing.rssi, rssi);
            Discovery.Device updated = new Discovery.Device(
                    name, existing.ip, existing.port, tag, nextVia, nextRssi,
                    nextKind, existing.pc, now);
            remember(updated);
            return;
        }
        Discovery.Device d = new Discovery.Device(
                nearbyName(kind, tag), "", 0, tag, "ble", rssi, kind, false, now);
        remember(d);
    }

    private static String normalizeBleKind(String raw) {
        String k = raw == null ? "" : raw.trim().toLowerCase();
        if ("tablet".equals(k) || "phone".equals(k)) return k;
        return "device";
    }

    private static String nearbyName(String kind, String tag) {
        String label;
        if ("tablet".equals(kind)) label = "平板";
        else if ("phone".equals(kind)) label = "手机";
        else label = "设备";
        return "光埠快传" + label + " · " + NearbyIdentity.tagShort(tag);
    }

    private static boolean isValidTag(String tag) {
        if (tag == null || tag.length() != 16) return false;
        for (int i = 0; i < 16; i++) {
            char c = tag.charAt(i);
            boolean ok = (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F');
            if (!ok) return false;
        }
        return true;
    }

    private static byte[] nearbyPacket(Context ctx, long now) {
        long epoch = now / 1000L / NearbyIdentity.EPOCH_SECONDS;
        byte[] cached = nearbyBytes;
        if (cached != null && nearbyEpoch == epoch) return cached;
        try {
            String tag = NearbyIdentity.tagAt(ctx, now);
            if (tag == null || tag.length() != 16) return null;
            JSONObject o = new JSONObject();
            o.put("v", NEARBY_PROTO);
            o.put("t", DeviceProfile.kind(ctx)); // phone / tablet，仅粗粒度形态，不含型号或名称
            o.put("tag", tag);
            o.put("e", epoch);
            o.put("proto", 3);
            byte[] data = (NEARBY + ":" + o).getBytes(StandardCharsets.UTF_8);
            nearbyBytes = data;
            nearbyEpoch = epoch;
            return data;
        } catch (Exception e) {
            return null;
        }
    }

    private static void handleText(Context ctx, String text, String src, long now) throws Exception {
        String ownTag = NearbyIdentity.tagHex(ctx);
        if (text.startsWith(NEARBY + ":")) {
            // 附近另一台安装了光埠快传的 Android 设备（手机或平板）广播的匿名存在包。
            String rest = text.substring((NEARBY + ":").length()).trim();
            if (!rest.startsWith("{")) return;
            JSONObject o = new JSONObject(rest);
            String tag = o.optString("tag", "").trim().toLowerCase();
            if (!isValidTag(tag) || tag.equalsIgnoreCase(ownTag)) return;
            String t = o.optString("t", "phone").trim().toLowerCase();
            if ("lumferry-pc".equals(t)) return;
            String kind = "tablet".equals(t) ? "tablet" : "phone";
            Integer bleRssi = NearbyBle.rssiForTag(tag);
            boolean viaBle = bleRssi != null;
            String via = viaBle ? "wifi+ble" : "wifi";
            int rssi = viaBle ? bleRssi : 0;
            // 两台 Android 设备之间没有电脑端的 53319 服务端口，port=0 表示对等附近设备。
            Discovery.Device d = new Discovery.Device(
                    nearbyName(kind, tag), src, 0, tag, via, rssi, kind, false, now);
            remember(d);
            return;
        }
        if (!text.startsWith("{")) return;
        JSONObject o = new JSONObject(text);
        if (!"lumferry-pc".equals(o.optString("t"))) return;
        int port = o.optInt("port", Discovery.DEFAULT_PORT);
        if (port <= 0) port = Discovery.DEFAULT_PORT;
        String tag = o.optString("tag", "").trim().toLowerCase();
        String name = o.optString("name", "").trim();
        if (name.isEmpty()) {
            name = tag.isEmpty() ? "光埠快传电脑" : "光埠快传电脑 · " + NearbyIdentity.tagShort(tag);
        }
        Integer bleRssi = NearbyBle.rssiForTag(tag);
        boolean viaBle = bleRssi != null;
        String via = viaBle ? "wifi+ble" : "wifi";
        int rssi = viaBle ? bleRssi : 0;
        Discovery.Device d = new Discovery.Device(
                name, src, port, tag, via, rssi, "pc", true, now);
        remember(d);
    }

    private static void loop(Context ctx) {
        DatagramSocket s = null;
        WifiManager.MulticastLock multiLock = null;
        try {
            WifiManager wm = (WifiManager) ctx.getSystemService(Context.WIFI_SERVICE);
            if (wm != null) {
                multiLock = wm.createMulticastLock("lumferry-presence");
                multiLock.setReferenceCounted(false);
                multiLock.acquire();
            }
            s = new DatagramSocket(null);
            s.setReuseAddress(true);
            s.setBroadcast(true);
            s.bind(new InetSocketAddress(DISCOVERY_PORT));
            socket = s;
            s.setSoTimeout(400);
            long nextSend = 0;
            long nextPrune = 0;
            String lastOwnTag = "";
            String lastReplyKey = "";
            long lastReplyAt = 0;
            byte[] legacyBare = DISCOVER.getBytes(StandardCharsets.UTF_8);
            byte[] buf = new byte[4096];
            while (running) {
                long now = System.currentTimeMillis();
                byte[] nearby = nearbyPacket(ctx, now);
                if (now >= nextSend) {
                    sendBroadcast(s, legacyBare, DISCOVERY_PORT);
                    if (nearby != null) sendBroadcast(s, nearby, DISCOVERY_PORT);
                    nextSend = now + 2000;
                }
                if (now >= nextPrune) {
                    pruneStale(now);
                    // 本机匿名标签轮换后，上一轮仅蓝牙发现的匿名设备立即过期，避免残留幽灵圆球；
                    // 带 IP 的局域网设备会随新标签的 Wi-Fi 广播自然刷新。
                    String ownTagNow = NearbyIdentity.tagHex(ctx);
                    if (!lastOwnTag.isEmpty() && !lastOwnTag.equals(ownTagNow)) {
                        Iterator<Map.Entry<String, Discovery.Device>> oit = devices.entrySet().iterator();
                        while (oit.hasNext()) {
                            Map.Entry<String, Discovery.Device> e = oit.next();
                            Discovery.Device d = e.getValue();
                            if (d != null && (d.ip == null || d.ip.isEmpty())) {
                                oit.remove();
                                final Listener l = listener;
                                final String key = e.getKey();
                                if (l != null) MAIN.post(() -> l.onDeviceGone(key));
                            }
                        }
                    }
                    lastOwnTag = ownTagNow;
                    nextPrune = now + 1000;
                }
                DatagramPacket pkt = new DatagramPacket(buf, buf.length);
                try {
                    s.receive(pkt);
                } catch (java.net.SocketTimeoutException e) {
                    continue;
                } catch (Exception e) {
                    if (!running) break;
                    continue;
                }
                try {
                    String text = new String(pkt.getData(), pkt.getOffset(), pkt.getLength(), StandardCharsets.UTF_8).trim();
                    String src = pkt.getAddress().getHostAddress();
                    if (text.startsWith(SEEK)) {
                        // 电脑主动搜索：单播回匿名存在包（同一来源 1 秒内最多回一次，避免风暴）。
                        String key = src + ":" + pkt.getPort();
                        if (nearby != null && (!key.equals(lastReplyKey) || now - lastReplyAt > 1000)) {
                            lastReplyKey = key;
                            lastReplyAt = now;
                            DatagramPacket reply = new DatagramPacket(nearby, nearby.length, pkt.getAddress(), pkt.getPort());
                            s.send(reply);
                        }
                        continue;
                    }
                    handleText(ctx, text, src, System.currentTimeMillis());
                } catch (Exception e) {
                    Log.d(TAG, "presence packet ignored: " + e.getMessage());
                }
            }
        } catch (Exception e) {
            Log.w(TAG, "presence loop stopped: " + e.getMessage());
        } finally {
            try {
                if (s != null) s.close();
            } catch (Exception ignored) {
            }
            if (socket == s) socket = null;
            if (multiLock != null) {
                try {
                    multiLock.release();
                } catch (Exception ignored) {
                }
            }
        }
    }

    private static void sendBroadcast(DatagramSocket s, byte[] data, int port) {
        List<InetAddress> targets = new ArrayList<>();
        try {
            InetAddress all = InetAddress.getByName("255.255.255.255");
            targets.add(all);
        } catch (Exception ignored) {
        }
        try {
            Enumeration<NetworkInterface> nis = NetworkInterface.getNetworkInterfaces();
            while (nis != null && nis.hasMoreElements()) {
                NetworkInterface ni = nis.nextElement();
                if (!ni.isUp() || ni.isLoopback()) continue;
                for (InterfaceAddress ia : ni.getInterfaceAddresses()) {
                    InetAddress b = ia.getBroadcast();
                    if (b != null && !targets.contains(b)) targets.add(b);
                }
            }
        } catch (Exception ignored) {
        }
        for (InetAddress t : targets) {
            try {
                s.send(new DatagramPacket(data, data.length, t, port));
            } catch (Exception e) {
                Log.d(TAG, "presence send to " + t + " failed: " + e.getMessage());
            }
        }
    }
}
