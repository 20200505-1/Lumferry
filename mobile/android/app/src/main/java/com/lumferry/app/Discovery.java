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
import java.net.InterfaceAddress;
import java.net.NetworkInterface;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.Enumeration;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

/** 通过 UDP 广播发现同一局域网中的光埠快传电脑端。 */
public final class Discovery {
    private static final String TAG = "LumferryDiscovery";
    public static final int DISCOVERY_PORT = 53320;
    public static final int DEFAULT_PORT = 53319;
    private static final String MSG = "LUMFERRY_DISCOVER_V1";

    public static final class Device {
        public final String name;
        public final String ip;
        public final int port;
        /** 电脑端当前时间片的匿名标签（16 位十六进制，可能为空：旧版电脑端不返回）。 */
        public final String tag;
        /** 发现通道：wifi / wifi+ble / ble。 */
        public final String via;
        /** 蓝牙扫描到的信号强度（dBm），仅包含 ble 时有意义。 */
        public final int rssi;
        /** 设备形态：pc / phone / tablet / device。 */
        public final String kind;
        /** 是否为可连接的电脑端（false 表示附近另一台手机/平板，仅用于附近发现）。 */
        public final boolean pc;
        /** 最近一次看到该设备的时间（本地毫秒时间戳，仅内存，用于过期清理）。 */
        public final long seenAt;

        Device(String name, String ip, int port) {
            this(name, ip, port, "", "wifi", 0);
        }

        Device(String name, String ip, int port, String tag, String via, int rssi) {
            this(name, ip, port, tag, via, rssi, "pc", true, System.currentTimeMillis());
        }

        Device(String name, String ip, int port, String tag, String via, int rssi,
               String kind, boolean pc, long seenAt) {
            this.name = name;
            this.ip = ip == null ? "" : ip;
            this.port = port;
            this.tag = tag == null ? "" : tag;
            this.via = via == null || via.isEmpty() ? "wifi" : via;
            this.rssi = rssi;
            this.kind = kind == null || kind.isEmpty() ? (pc ? "pc" : "device") : kind;
            this.pc = pc;
            this.seenAt = seenAt;
        }

        /**
         * 附近列表去重键：
         * - 可连接电脑按 IP+端口 稳定去重（10 分钟标签轮换时不产生第二个圆球）；
         * - 局域网手机/平板按 IP 去重（标签轮换不重复，且同一 IP 的更新覆盖旧形态）；
         * - 仅蓝牙发现的匿名设备没有 IP，按标签去重，等 Wi-Fi 到达后合并成稳定设备。
         */
        public String key() {
            if (pc && "pc".equals(kind) && !ip.isEmpty()) return "pc:" + ip + ":" + port;
            if (!pc && !ip.isEmpty() && ("phone".equals(kind) || "tablet".equals(kind))) return "peer:" + ip;
            if (tag != null && tag.length() == 16) return "tag:" + tag;
            if (ip != null && !ip.isEmpty()) return "ip:" + ip + ":" + port;
            return "k:" + name;
        }

        public boolean isPc() {
            return pc && "pc".equals(kind);
        }

        public boolean isTablet() {
            return "tablet".equals(kind);
        }

        public boolean isPhone() {
            return "phone".equals(kind);
        }

        public String kindLabel() {
            if (isPc()) return "电脑";
            if (isTablet()) return "平板";
            if (isPhone()) return "手机";
            return "设备";
        }
    }

    public interface Callback {
        void onDone(List<Device> devices, String error);
    }

    public static void scan(Context ctx, Callback cb) {
        final Context appCtx = ctx.getApplicationContext();
        Handler main = new Handler(Looper.getMainLooper());
        new Thread(() -> {
            Map<String, Device> found = new LinkedHashMap<>();
            DatagramSocket socket = null;
            WifiManager.MulticastLock lock = null;
            String error = null;
            try {
                WifiManager wm = (WifiManager) appCtx.getSystemService(Context.WIFI_SERVICE);
                if (wm != null) {
                    lock = wm.createMulticastLock("lumferry-discovery");
                    lock.setReferenceCounted(false);
                    lock.acquire();
                }
                socket = new DatagramSocket();
                socket.setBroadcast(true);
                socket.setSoTimeout(250);
                byte[] req = MSG.getBytes(StandardCharsets.UTF_8);
                InetAddress all = InetAddress.getByName("255.255.255.255");
                List<InetAddress> targets = new ArrayList<>();
                targets.add(all);
                try {
                    Enumeration<NetworkInterface> nis = NetworkInterface.getNetworkInterfaces();
                    while (nis.hasMoreElements()) {
                        NetworkInterface ni = nis.nextElement();
                        if (!ni.isUp() || ni.isLoopback()) continue;
                        for (InterfaceAddress ia : ni.getInterfaceAddresses()) {
                            InetAddress b = ia.getBroadcast();
                            if (b != null && !targets.contains(b)) targets.add(b);
                        }
                    }
                } catch (Exception ignored) {
                }
                long deadline = System.currentTimeMillis() + 1900;
                long nextSend = 0;
                while (System.currentTimeMillis() < deadline) {
                    long now = System.currentTimeMillis();
                    if (now >= nextSend) {
                        for (InetAddress t : targets) {
                            try {
                                socket.send(new DatagramPacket(req, req.length, t, DISCOVERY_PORT));
                            } catch (Exception e) {
                                Log.d(TAG, "broadcast to " + t + " failed: " + e.getMessage());
                            }
                        }
                        nextSend = now + 450;
                    }
                    byte[] buf = new byte[2048];
                    DatagramPacket pkt = new DatagramPacket(buf, buf.length);
                    try {
                        socket.receive(pkt);
                    } catch (java.net.SocketTimeoutException e) {
                        continue;
                    } catch (Exception e) {
                        break;
                    }
                    try {
                        String s = new String(pkt.getData(), pkt.getOffset(), pkt.getLength(), StandardCharsets.UTF_8);
                        JSONObject o = new JSONObject(s);
                        if (!"lumferry-pc".equals(o.optString("t"))) continue;
                        String ip = pkt.getAddress().getHostAddress();
                        int port = o.optInt("port", DEFAULT_PORT);
                        if (port <= 0) port = DEFAULT_PORT;
                        String tag = o.optString("tag", "").trim().toLowerCase();
                        String name = o.optString("name", "").trim();
                        if (name.isEmpty()) name = tag.isEmpty() ? "光埠快传电脑" : "光埠快传电脑 · " + NearbyIdentity.tagShort(tag);
                        Integer bleRssi = NearbyBle.rssiForTag(tag);
                        String via = bleRssi != null ? "wifi+ble" : "wifi";
                        int rssi = bleRssi != null ? bleRssi : 0;
                        String key = ip + ":" + port;
                        found.put(key, new Device(name, ip, port, tag, via, rssi));
                    } catch (Exception e) {
                        Log.d(TAG, "bad discovery reply: " + e.getMessage());
                    }
                }
            } catch (Exception e) {
                error = e.getMessage() == null ? "扫描失败" : e.getMessage();
            } finally {
                if (socket != null) socket.close();
                if (lock != null) {
                    try {
                        lock.release();
                    } catch (Exception ignored) {
                    }
                }
            }
            List<Device> list = new ArrayList<>(found.values());
            final String finalError = error;
            main.post(() -> cb.onDone(list, finalError));
        }, "LumferryDiscovery").start();
    }
}