package com.lumferry.app;

import android.content.Context;
import android.content.SharedPreferences;
import android.os.Build;

import java.util.Locale;
import java.util.regex.Pattern;

/**
 * 本机名称偏好：用户可在首页「本机名称」胶囊里改名，
 * 协同 hello、局域网 Presence 广播、系统分享发送器统一使用这里的名称。
 */
public final class DeviceProfile {
    private static final String PREFS = "lumferry_device";
    private static final String KEY_NAME = "phone_name";
    public static final int MAX_NAME_LEN = 24;

    private DeviceProfile() {
    }

    /** 默认名称：厂商 + 型号（例如 HUAWEI VOG-AL10）。 */
    public static String defaultName() {
        String maker = Build.MANUFACTURER == null ? "" : Build.MANUFACTURER.trim();
        String model = Build.MODEL == null ? "" : Build.MODEL.trim();
        String s = (maker + " " + model).trim();
        if (s.isEmpty()) s = "Android 设备";
        return clamp(s);
    }

    /** 当前对外显示的本机名称。 */
    public static String displayName(Context ctx) {
        if (ctx == null) return defaultName();
        try {
            SharedPreferences sp = ctx.getApplicationContext().getSharedPreferences(PREFS, Context.MODE_PRIVATE);
            String v = sp.getString(KEY_NAME, "");
            if (v != null && !v.trim().isEmpty()) return clamp(v);
        } catch (Exception ignored) {
        }
        return defaultName();
    }

    /**
     * 依据公开的 Build.MODEL 识别主流厂商平板。部分鸿蒙机型在安卓兼容窗口里运行 APK 时
     * Configuration.smallestScreenWidthDp 仍是手机宽度，但 Build.MODEL 仍是平板型号
     * （如 GOT-W09 / WGR-W09 / DBY-W09 / GOT-AL19）；这里同时补充三星 SM-T/X/P、
     * 小米 RP 段、OPPO/一加 OPD####、vivo/iQOO PA####、realme RMP####、联想 TB-/YT-、
     * 亚马逊 Fire 平板等公开型号规则，不读取任何硬件标识。
     */
    public static boolean isTabletModel() {
        String model = Build.MODEL == null ? "" : Build.MODEL.trim().toUpperCase(Locale.ROOT);
        if (model.isEmpty()) return false;
        if (model.contains("MATEPAD") || model.contains("MEDIAPAD") || model.contains("PAD") || model.contains("TABLET")) {
            return true;
        }
        return HUAWEI_TABLET_MODEL.matcher(model).find()
                || SAMSUNG_TABLET_MODEL.matcher(model).find()
                || XIAOMI_TABLET_MODEL.matcher(model).find()
                || XIAOMI_LEGACY_TABLET_MODEL.matcher(model).find()
                || OPPO_TABLET_MODEL.matcher(model).find()
                || VIVO_TABLET_MODEL.matcher(model).find()
                || REALME_TABLET_MODEL.matcher(model).find()
                || LENOVO_TABLET_MODEL.matcher(model).find()
                || FIRE_TABLET_MODEL.matcher(model).find()
                || TAB_WORD_MODEL.matcher(model).find();
    }

    // 华为 / 荣耀平板 W09/W19/W29/AL09/AL19 后缀（GOT-W09、HEY2-W09、GOT-AL19 等）。
    private static final Pattern HUAWEI_TABLET_MODEL =
            Pattern.compile("(?:^|[-_ ])(?:W09|W19|W29|W39|W59|AL09|AL19|AL29|AL39)(?:$|[-_ ])");
    // 三星 Galaxy Tab：SM-T / SM-X / SM-P；三星手机为 SM-G/N/A/M/S/E/F，不会命中。
    private static final Pattern SAMSUNG_TABLET_MODEL =
            Pattern.compile("\\bSM-(?:T|X|P)[A-Z0-9]{2,8}\\b");
    // 小米 / Redmi 平板：23043RP34C、23073RPBFC、2405CRPFDC、2410CRP4CC 等。
    private static final Pattern XIAOMI_TABLET_MODEL =
            Pattern.compile("\\b\\d{4,5}[A-Z0-9]{0,4}RP[A-Z0-9]{2,5}\\b");
    // 小米平板 5、Redmi Pad 等较早未带 RP 段的型号。
    private static final Pattern XIAOMI_LEGACY_TABLET_MODEL =
            Pattern.compile("\\b(?:21051191|M2105K81|22081283|1806109)[A-Z0-9]{0,5}\\b");
    // OPPO Pad / 一加平板：OPD2101、OPD2203、OPD2506 等。
    private static final Pattern OPPO_TABLET_MODEL =
            Pattern.compile("\\bOPD\\d{4}\\b");
    // vivo Pad（PA2170 / PA2373）与 iQOO Pad（iPA2375 / iPA2451）。
    private static final Pattern VIVO_TABLET_MODEL =
            Pattern.compile("\\b(?:IPA|PA)\\d{4}\\b");
    // realme Pad：RMP2102、RMP2204RU、RMP2402 等。
    private static final Pattern REALME_TABLET_MODEL =
            Pattern.compile("\\bRMP\\d{4}[A-Z0-9]{0,3}\\b");
    // 联想小新 / YOGA / 拯救者平板：TB-J606F、TB320FC、TB-9707F、YT3-X90F 等。
    private static final Pattern LENOVO_TABLET_MODEL =
            Pattern.compile("\\bTB-?[A-Z0-9]{3,7}\\b|\\bYT[A-Z0-9]*-[A-Z0-9]{2,6}\\b");
    // 亚马逊 Fire HD / Fire Max 平板：KFTRWI、KFMEWI、KFONWI 等。
    private static final Pattern FIRE_TABLET_MODEL =
            Pattern.compile("\\bKF[A-Z]{2,6}WI\\b");
    // Lenovo TAB4、Galaxy Tab 等带 Tab 的名称。
    private static final Pattern TAB_WORD_MODEL =
            Pattern.compile("\\bTAB[A-Z]?\\d*\\b");

    /**
     * 设备形态：手机或平板。优先按公开型号识别平板，再以系统最小宽度
     * （sw600dp 及以上为平板）和屏幕像素宽度兜底判断；只用于界面图标、配对记录和
     * 匿名信标的 kind 字段，不读取任何硬件标识。
     */
    public static String kind(Context ctx) {
        if (isTabletModel()) return "tablet";
        if (ctx == null) return "phone";
        try {
            android.content.res.Configuration c = ctx.getApplicationContext().getResources().getConfiguration();
            if (c.smallestScreenWidthDp >= 600) return "tablet";
            android.util.DisplayMetrics dm = ctx.getApplicationContext().getResources().getDisplayMetrics();
            float density = dm.density <= 0f ? 1f : dm.density;
            if (Math.min(dm.widthPixels, dm.heightPixels) / density >= 600f) return "tablet";
        } catch (Exception ignored) {
        }
        return "phone";
    }

    public static boolean isTablet(Context ctx) {
        return "tablet".equals(kind(ctx));
    }

    /** 保存新名称（清洗后最长 24 字），返回最终生效的名称；空字符串则恢复默认名称。 */
    public static String save(Context ctx, String raw) {
        if (ctx == null) return clamp(raw);
        String name = clamp(raw);
        try {
            SharedPreferences.Editor e = ctx.getApplicationContext()
                    .getSharedPreferences(PREFS, Context.MODE_PRIVATE).edit();
            if (name.isEmpty()) e.remove(KEY_NAME); else e.putString(KEY_NAME, name);
            e.apply();
        } catch (Exception ignored) {
        }
        return name.isEmpty() ? defaultName() : name;
    }

    public static String clamp(String raw) {
        if (raw == null) return "";
        StringBuilder sb = new StringBuilder();
        for (int i = 0; i < raw.length(); i++) {
            char c = raw.charAt(i);
            if (c == '\r' || c == '\n' || c == '\t') c = ' ';
            if (c < 0x20) continue;
            sb.append(c);
        }
        String s = sb.toString().trim().replaceAll(" {2,}", " ");
        if (s.length() > MAX_NAME_LEN) s = s.substring(0, MAX_NAME_LEN).trim();
        return s;
    }
}
