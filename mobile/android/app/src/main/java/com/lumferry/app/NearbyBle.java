package com.lumferry.app;

import android.Manifest;
import android.annotation.SuppressLint;
import android.bluetooth.BluetoothAdapter;
import android.bluetooth.BluetoothManager;
import android.bluetooth.le.AdvertiseCallback;
import android.bluetooth.le.AdvertiseData;
import android.bluetooth.le.AdvertiseSettings;
import android.bluetooth.le.BluetoothLeAdvertiser;
import android.bluetooth.le.BluetoothLeScanner;
import android.bluetooth.le.ScanCallback;
import android.bluetooth.le.ScanFilter;
import android.bluetooth.le.ScanRecord;
import android.bluetooth.le.ScanResult;
import android.bluetooth.le.ScanSettings;
import android.content.Context;
import android.content.pm.PackageManager;
import android.os.Build;
import android.os.Handler;
import android.os.Looper;
import android.os.ParcelUuid;
import android.util.Log;

import java.util.ArrayList;
import java.util.Collections;
import java.util.List;
import java.util.Map;
import java.util.concurrent.ConcurrentHashMap;

/**
 * 光埠快传 Android 端「蓝牙匿名附近发现」。
 *
 * - 发布：通过 BluetoothLeAdvertiser 广播厂商数据 FFFF:4C 46 01 <8 字节轮换标签> [1 字节设备形态]，
 *   设备形态只区分手机/平板，不包含设备名、型号、MAC；标签与 Wi-Fi UDP 信标使用同一个值，每 10 分钟轮换。
 * - 搜索：按厂商数据前缀过滤扫描附近同样的光埠信标，回调标签、信号强度与设备形态给 Presence 合并。
 * - 真正的文件/协同连接仍走 Wi-Fi + /ws/app 端到端加密；蓝牙只负责匿名发现。
 */
public final class NearbyBle {
    private static final String TAG = "LumferryNearbyBle";
    public static final int COMPANY_ID = 0xFFFF;
    private static final byte[] MAGIC = new byte[]{0x4C, 0x46, 0x01};
    private static final long PEER_TTL_MS = 30000L;
    private static final int SCAN_ON_MS = 4500;
    private static final int SCAN_PERIOD_MS = 9000;

    public interface Listener {
        void onPeerTag(String tag, int rssi, String kind);
    }

    private static final Object LOCK = new Object();
    private static volatile boolean running;
    private static volatile String statusText = "仅 Wi-Fi 匿名发现";
    private static volatile Listener listener;
    private static Handler main;
    private static Context appCtx;
    private static BluetoothAdapter adapter;
    private static BluetoothLeAdvertiser advertiser;
    private static BluetoothLeScanner scanner;
    private static volatile String advertisedTag = "";
    private static volatile boolean advertising;
    private static volatile boolean scanning;
    private static volatile String lastError = "";
    private static int generation;
    private static final Map<String, Integer> peerRssi = new ConcurrentHashMap<>();
    private static final Map<String, String> peerKind = new ConcurrentHashMap<>();
    private static final Map<String, Long> peerSeen = new ConcurrentHashMap<>();

    private NearbyBle() {
    }

    public static String status() {
        return statusText;
    }

    public static void setListener(Listener l) {
        listener = l;
    }

    public static void start(Context ctx) {
        final Context app = ctx.getApplicationContext();
        synchronized (LOCK) {
            if (running) {
                Handler h = main;
                if (h != null) h.post(() -> {
                    if (running) tickLocked(app, generation);
                });
                return;
            }
            running = true;
            appCtx = app;
            main = new Handler(Looper.getMainLooper());
            final int gen = ++generation;
            main.post(() -> startLocked(app, gen));
        }
    }

    /** 权限变化或蓝牙状态变化后重新初始化。 */
    public static void restart(Context ctx) {
        final Context app = ctx.getApplicationContext();
        synchronized (LOCK) {
            running = true;
            appCtx = app;
            if (main == null) main = new Handler(Looper.getMainLooper());
            final int gen = ++generation;
            main.post(() -> {
                stopBleLocked();
                startLocked(app, gen);
            });
        }
    }

    public static void stop() {
        synchronized (LOCK) {
            running = false;
            generation++;
            if (main != null) {
                main.post(NearbyBle::stopBleLocked);
            }
            peerRssi.clear();
            peerKind.clear();
            peerSeen.clear();
        }
    }

    /** 最近 30 秒内扫描到的某个轮换标签的信号强度；没有则返回 null。 */
    public static Integer rssiForTag(String tag) {
        if (tag == null || tag.isEmpty()) return null;
        Long seen = peerSeen.get(tag);
        if (seen == null || System.currentTimeMillis() - seen > PEER_TTL_MS) return null;
        return peerRssi.get(tag);
    }

    public static boolean canScan(Context ctx) {
        if (Build.VERSION.SDK_INT >= 31) {
            return granted(ctx, Manifest.permission.BLUETOOTH_SCAN)
                    && granted(ctx, Manifest.permission.BLUETOOTH_CONNECT);
        }
        return granted(ctx, Manifest.permission.ACCESS_FINE_LOCATION);
    }

    public static boolean canAdvertise(Context ctx) {
        if (Build.VERSION.SDK_INT >= 31) {
            return granted(ctx, Manifest.permission.BLUETOOTH_ADVERTISE)
                    && granted(ctx, Manifest.permission.BLUETOOTH_CONNECT);
        }
        return true; // Android 11 及以下：BLUETOOTH / BLUETOOTH_ADMIN 是安装期权限
    }

    private static boolean granted(Context ctx, String perm) {
        try {
            return ctx.checkSelfPermission(perm) == PackageManager.PERMISSION_GRANTED;
        } catch (Exception e) {
            return false;
        }
    }

    @SuppressLint("MissingPermission")
    private static void startLocked(Context ctx, int gen) {
        if (!running || gen != generation) return;
        try {
            BluetoothManager bm = (BluetoothManager) ctx.getSystemService(Context.BLUETOOTH_SERVICE);
            adapter = bm != null ? bm.getAdapter() : null;
        } catch (Exception e) {
            adapter = null;
        }
        if (adapter == null) {
            statusText = "设备不支持蓝牙 · 仅 Wi-Fi 匿名发现";
            return;
        }
        boolean enabled = false;
        try {
            enabled = adapter.isEnabled();
        } catch (Exception ignored) {
        }
        if (!enabled) {
            statusText = "蓝牙已关闭 · 仅 Wi-Fi 匿名发现";
            return;
        }
        // 发布匿名信标
        if (canAdvertise(ctx)) {
            try {
                advertiser = adapter.getBluetoothLeAdvertiser();
            } catch (Exception e) {
                advertiser = null;
            }
            if (advertiser == null) {
                lastError = "设备不支持 BLE 广播";
            } else {
                startAdvertisingLocked(ctx);
            }
        } else {
            lastError = "未授予蓝牙广播权限";
        }
        // 周期扫描
        if (canScan(ctx)) {
            try {
                scanner = adapter.getBluetoothLeScanner();
            } catch (Exception e) {
                scanner = null;
            }
        } else {
            scanner = null;
            if (lastError.isEmpty()) lastError = "未授予蓝牙搜索权限";
        }
        updateStatusLocked();
        scheduleTickLocked(ctx, gen, 800);
    }

    @SuppressLint("MissingPermission")
    private static void startAdvertisingLocked(Context ctx) {
        if (advertiser == null) return;
        String tag = NearbyIdentity.tagHex(ctx);
        if (tag == null || tag.length() != 16) return;
        try {
            stopAdvertisingLocked();
            byte[] payload = new byte[3 + 8 + 1];
            System.arraycopy(MAGIC, 0, payload, 0, 3);
            for (int i = 0; i < 8; i++) {
                payload[3 + i] = (byte) Integer.parseInt(tag.substring(i * 2, i * 2 + 2), 16);
            }
            payload[11] = (byte) ("tablet".equals(DeviceProfile.kind(ctx)) ? 0x02 : 0x01);
            AdvertiseSettings settings = new AdvertiseSettings.Builder()
                    .setAdvertiseMode(AdvertiseSettings.ADVERTISE_MODE_LOW_LATENCY)
                    .setTxPowerLevel(AdvertiseSettings.ADVERTISE_TX_POWER_MEDIUM)
                    .setConnectable(false)
                    .setTimeout(0)
                    .build();
            AdvertiseData data = new AdvertiseData.Builder()
                    .setIncludeDeviceName(false)
                    .setIncludeTxPowerLevel(false)
                    .addManufacturerData(COMPANY_ID, payload)
                    .build();
            advertisedTag = tag;
            advertising = true;
            advertiser.startAdvertising(settings, data, advertiseCallback);
            lastError = "";
        } catch (SecurityException se) {
            advertising = false;
            lastError = "未授予蓝牙广播权限";
        } catch (Exception e) {
            advertising = false;
            lastError = "蓝牙信标启动失败";
            Log.w(TAG, "startAdvertising failed: " + e.getMessage());
        }
    }

    @SuppressLint("MissingPermission")
    private static void stopAdvertisingLocked() {
        advertising = false;
        if (advertiser != null) {
            try {
                advertiser.stopAdvertising(advertiseCallback);
            } catch (Exception ignored) {
            }
        }
    }

    @SuppressLint("MissingPermission")
    private static void stopBleLocked() {
        stopScanLocked();
        stopAdvertisingLocked();
        scanner = null;
        advertisedTag = "";
        advertising = false;
        scanning = false;
    }

    private static void scheduleTickLocked(Context ctx, int gen, long delayMs) {
        Handler h = main;
        if (h == null) return;
        h.postDelayed(() -> {
            if (gen != generation || !running) return;
            tickLocked(ctx, gen);
        }, delayMs);
    }

    @SuppressLint("MissingPermission")
    private static void tickLocked(Context ctx, int gen) {
        if (!running || ctx == null || gen != generation) return;
        // 蓝牙开关/权限可能变化：不可用时及时更新状态。
        boolean enabled = false;
        try {
            enabled = adapter != null && adapter.isEnabled();
        } catch (Exception ignored) {
        }
        if (!enabled) {
            stopScanLocked();
            stopAdvertisingLocked();
            advertisedTag = "";
            statusText = "蓝牙已关闭 · 仅 Wi-Fi 匿名发现";
            scheduleTickLocked(ctx, gen, 2500);
            return;
        }
        boolean advPerm = canAdvertise(ctx);
        boolean scanPerm = canScan(ctx);
        if (advPerm) {
            if (advertiser == null) {
                try { advertiser = adapter.getBluetoothLeAdvertiser(); } catch (Exception ignored) {}
            }
            String tag = NearbyIdentity.tagHex(ctx);
            if (advertiser != null && tag != null && !tag.equals(advertisedTag)) {
                // 所有设备按同一 10 分钟时间片轮换标签；自己的标签一换，旧的扫描缓存立即作废，
                // 避免把上一轮的旧标签当成附近新设备产生幽灵圆球。
                if (advertisedTag != null && !advertisedTag.isEmpty()) {
                    peerRssi.clear();
                    peerKind.clear();
                    peerSeen.clear();
                }
                startAdvertisingLocked(ctx);
            }
        } else {
            stopAdvertisingLocked();
            advertisedTag = "";
            lastError = "未授予蓝牙广播权限";
        }
        if (scanPerm) {
            if (scanner == null) {
                try { scanner = adapter.getBluetoothLeScanner(); } catch (Exception ignored) {}
            }
            if (scanner != null && !scanning) {
                startScanLocked();
            }
        } else {
            stopScanLocked();
            scanner = null;
            if (lastError.isEmpty()) lastError = "未授予蓝牙搜索权限";
        }
        prunePeers();
        updateStatusLocked();
        scheduleTickLocked(ctx, gen, SCAN_PERIOD_MS);
    }

    private static void updateStatusLocked() {
        boolean adv = advertising && advertisedTag != null && !advertisedTag.isEmpty();
        boolean scan = scanner != null && canScan(appCtx);
        if (adv && scan) {
            statusText = "蓝牙与 Wi-Fi 匿名发现中";
            lastError = "";
        } else if (adv) {
            statusText = "蓝牙匿名信标已开启 · 仅 Wi-Fi 搜索";
        } else if (scan) {
            statusText = "蓝牙搜索已开启 · 仅 Wi-Fi 信标";
        } else {
            statusText = "仅 Wi-Fi 匿名发现" + (lastError.isEmpty() ? "" : "（" + lastError + "）");
        }
    }

    @SuppressLint("MissingPermission")
    private static void startScanLocked() {
        if (scanner == null || scanning) return;
        try {
            ScanFilter filter = new ScanFilter.Builder()
                    .setManufacturerData(COMPANY_ID, new byte[]{0x4C, 0x46},
                            new byte[]{(byte) 0xFF, (byte) 0xFF})
                    .build();
            ScanSettings settings = new ScanSettings.Builder()
                    .setScanMode(ScanSettings.SCAN_MODE_LOW_LATENCY)
                    .setReportDelay(0)
                    .build();
            List<ScanFilter> filters = new ArrayList<>();
            filters.add(filter);
            scanner.startScan(filters, settings, scanCallback);
            scanning = true;
            Handler h = main;
            if (h != null) {
                h.postDelayed(() -> {
                    if (scanning) stopScanLocked();
                }, SCAN_ON_MS);
            }
        } catch (SecurityException se) {
            scanning = false;
            lastError = "未授予蓝牙搜索权限";
        } catch (Exception e) {
            scanning = false;
            Log.w(TAG, "startScan failed: " + e.getMessage());
        }
    }

    @SuppressLint("MissingPermission")
    private static void stopScanLocked() {
        if (scanner != null && scanning) {
            try {
                scanner.stopScan(scanCallback);
            } catch (Exception ignored) {
            }
        }
        scanning = false;
    }

    private static void prunePeers() {
        long now = System.currentTimeMillis();
        for (Map.Entry<String, Long> e : peerSeen.entrySet()) {
            if (now - e.getValue() > PEER_TTL_MS) {
                peerSeen.remove(e.getKey());
                peerRssi.remove(e.getKey());
                peerKind.remove(e.getKey());
            }
        }
    }

    private static String kindFromByte(byte b) {
        int v = b & 0xFF;
        if (v == 0x02) return "tablet";
        if (v == 0x01) return "phone";
        if (v == 0x03) return "computer";
        return "device";
    }

    private static String bytesToHex(byte[] data, int offset, int len) {
        StringBuilder sb = new StringBuilder(len * 2);
        for (int i = 0; i < len; i++) {
            int v = data[offset + i] & 0xFF;
            sb.append(Character.forDigit(v >> 4, 16));
            sb.append(Character.forDigit(v & 0xF, 16));
        }
        return sb.toString();
    }

    private static final AdvertiseCallback advertiseCallback = new AdvertiseCallback() {
        @Override
        public void onStartSuccess(AdvertiseSettings settingsInEffect) {
            Log.i(TAG, "BLE 匿名信标已开始广播");
        }

        @Override
        public void onStartFailure(int errorCode) {
            Log.w(TAG, "BLE 匿名信标启动失败 code=" + errorCode);
            advertising = false;
            advertisedTag = "";
            synchronized (LOCK) {
                if (errorCode == AdvertiseCallback.ADVERTISE_FAILED_DATA_TOO_LARGE) {
                    lastError = "蓝牙广播数据过长";
                } else if (errorCode == AdvertiseCallback.ADVERTISE_FAILED_FEATURE_UNSUPPORTED) {
                    lastError = "设备不支持 BLE 广播";
                } else if (errorCode == AdvertiseCallback.ADVERTISE_FAILED_INTERNAL_ERROR) {
                    lastError = "蓝牙广播暂时不可用";
                } else if (errorCode == AdvertiseCallback.ADVERTISE_FAILED_TOO_MANY_ADVERTISERS) {
                    lastError = "蓝牙广播实例已满";
                } else if (errorCode == AdvertiseCallback.ADVERTISE_FAILED_ALREADY_STARTED) {
                    return; // 已经在广播，保留 advertising=true 的原状态
                }
                updateStatusLocked();
            }
        }
    };

    private static final ScanCallback scanCallback = new ScanCallback() {
        @Override
        public void onScanResult(int callbackType, ScanResult result) {
            if (result == null) return;
            try {
                ScanRecord rec = result.getScanRecord();
                if (rec == null) return;
                byte[] md = rec.getManufacturerSpecificData(COMPANY_ID);
                if (md == null || md.length < 3 + 8) return;
                if ((md[0] & 0xFF) != 0x4C || (md[1] & 0xFF) != 0x46 || (md[2] & 0xFF) != 0x01) return;
                String tag = bytesToHex(md, 3, 8);
                Context ctx = appCtx;
                if (ctx != null && tag.equals(NearbyIdentity.tagHex(ctx))) return; // 忽略回环的本机信标
                long now = System.currentTimeMillis();
                Integer old = peerRssi.get(tag);
                int rssi = result.getRssi();
                if (old == null || rssi > old) peerRssi.put(tag, rssi);
                String kind = md.length >= 12 ? kindFromByte(md[11]) : "device";
                peerKind.put(tag, kind);
                peerSeen.put(tag, now);
                Listener l = listener;
                if (l != null) l.onPeerTag(tag, old == null ? rssi : Math.max(old, rssi), kind);
            } catch (Exception e) {
                Log.d(TAG, "scan result ignored: " + e.getMessage());
            }
        }

        @Override
        public void onBatchScanResults(List<ScanResult> results) {
            if (results == null) return;
            for (ScanResult r : results) onScanResult(ScanSettings.CALLBACK_TYPE_ALL_MATCHES, r);
        }

        @Override
        public void onScanFailed(int errorCode) {
            Log.w(TAG, "BLE 扫描失败 code=" + errorCode);
            scanning = false;
            Handler h = main;
            if (h != null) h.post(() -> {
                lastError = "蓝牙搜索暂时不可用";
                updateStatusLocked();
            });
        }
    };
}
