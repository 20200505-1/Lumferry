package com.lumferry.app;

import android.accessibilityservice.AccessibilityService;
import android.accessibilityservice.GestureDescription;
import android.accessibilityservice.GestureDescription.StrokeDescription;
import android.content.ClipData;
import android.content.ClipboardManager;
import android.content.Context;
import android.content.Intent;
import android.graphics.Path;
import android.graphics.Rect;
import android.os.Build;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.provider.Settings;
import android.util.DisplayMetrics;
import android.util.Log;
import android.view.WindowManager;
import android.view.accessibility.AccessibilityEvent;
import android.view.accessibility.AccessibilityNodeInfo;

import java.util.ArrayList;
import java.util.List;

/**
 * 无障碍服务：把电脑端的鼠标/键盘动作注入到手机。
 * - 点击/滑动：dispatchGesture（在 up 时一次性提交路径）
 * - 全局按键：performGlobalAction
 * - 文本：ACTION_SET_TEXT，失败则粘贴
 */
public class ControlAccessibilityService extends AccessibilityService {
    private static final String TAG = "LumferryAccessibility";
    private static volatile ControlAccessibilityService instance;

    private final Handler main = new Handler(Looper.getMainLooper());
    private final List<float[]> stroke = new ArrayList<>();
    private long strokeStartMs;
    private boolean strokeActive;

    public static boolean isEnabled() {
        return instance != null;
    }

    public static ControlAccessibilityService get() {
        return instance;
    }

    @Override
    protected void onServiceConnected() {
        super.onServiceConnected();
        instance = this;
        Log.i(TAG, "accessibility service connected");
        notifyControlChanged(true);
    }

    @Override
    public void onDestroy() {
        if (instance == this) instance = null;
        notifyControlChanged(false);
        super.onDestroy();
    }

    private void notifyControlChanged(boolean ready) {
        try {
            Intent i = new Intent(CollabService.ACTION_CONTROL_CHANGED);
            i.setPackage(getPackageName());
            i.putExtra(CollabService.EXTRA_CONTROL_READY, ready);
            sendBroadcast(i);
        } catch (Exception ignored) {
        }
    }

    @Override
    public void onInterrupt() {
    }

    @Override
    public void onAccessibilityEvent(AccessibilityEvent event) {
    }

    /** 触摸：在主线程调用。坐标会按视频宽高映射到真实屏幕像素。 */
    public void handleTouch(String act, float x, float y, int vw, int vh) {
        if (vw <= 0 || vh <= 0) return;
        int[] real = realSize();
        float sx = clamp(x, 0, vw) * real[0] / vw;
        float sy = clamp(y, 0, vh) * real[1] / vh;
        sx = clamp(sx, 0, real[0] - 1);
        sy = clamp(sy, 0, real[1] - 1);
        long now = android.os.SystemClock.uptimeMillis();
        if ("down".equals(act)) {
            stroke.clear();
            stroke.add(new float[]{sx, sy});
            strokeStartMs = now;
            strokeActive = true;
        } else if ("move".equals(act)) {
            if (!strokeActive) return;
            float[] last = stroke.get(stroke.size() - 1);
            if (Math.hypot(sx - last[0], sy - last[1]) >= 3f) {
                stroke.add(new float[]{sx, sy});
            }
        } else if ("up".equals(act)) {
            if (!strokeActive) return;
            stroke.add(new float[]{sx, sy});
            strokeActive = false;
            dispatchStroke(new ArrayList<>(stroke), now - strokeStartMs);
            stroke.clear();
        }
    }

    private void dispatchStroke(List<float[]> pts, long elapsedMs) {
        if (pts.isEmpty()) return;
        try {
            Path path = new Path();
            float[] p0 = pts.get(0);
            path.moveTo(p0[0], p0[1]);
            float dist = 0;
            for (int i = 1; i < pts.size(); i++) {
                float[] p = pts.get(i);
                float[] prev = pts.get(i - 1);
                dist += Math.hypot(p[0] - prev[0], p[1] - prev[1]);
                path.lineTo(p[0], p[1]);
            }
            long duration;
            if (dist < 4f) {
                // 轻点/长按：使用极短线段避免零长度路径被系统忽略；长按则延长按压时长
                path.lineTo(p0[0] + 1f, p0[1] + 0.5f);
                duration = elapsedMs > 650 ? 650L : 55L;
            } else {
                duration = Math.max(70L, Math.min(900L, elapsedMs));
            }
            GestureDescription desc = new GestureDescription.Builder()
                    .addStroke(new StrokeDescription(path, 0, duration))
                    .build();
            boolean ok = dispatchGesture(desc, null, null);
            if (!ok) Log.w(TAG, "dispatchGesture returned false (tap at " + p0[0] + "," + p0[1] + ")");
        } catch (Exception e) {
            Log.w(TAG, "dispatch stroke failed: " + e.getMessage());
        }
    }

    /** 滚动：把归一化 hs/vs 变成一次滑动手势。 */
    public void handleScroll(float x, float y, int vw, int vh, float hs, float vs) {
        if (vw <= 0 || vh <= 0) return;
        int[] real = realSize();
        float cx = clamp(x, 0, vw) * real[0] / vw;
        float cy = clamp(y, 0, vh) * real[1] / vh;
        float dx = hs * real[0] * 0.28f;
        float dy = vs * real[1] * 0.28f;
        if (Math.abs(dx) < 8 && Math.abs(dy) < 8) dy = 160;
        // 正值表示内容向下/向右滚动，手指应向上/向左滑。
        float sx = clamp(cx - dx, 0, real[0] - 1);
        float sy = clamp(cy + dy, 0, real[1] - 1);
        float ex = clamp(cx + dx, 0, real[0] - 1);
        float ey = clamp(cy - dy, 0, real[1] - 1);
        Path path = new Path();
        path.moveTo(sx, sy);
        path.lineTo(ex, ey);
        GestureDescription desc = new GestureDescription.Builder()
                .addStroke(new StrokeDescription(path, 0, 260))
                .build();
        try {
            dispatchGesture(desc, null, null);
        } catch (Exception e) {
            Log.w(TAG, "scroll failed: " + e.getMessage());
        }
    }

    public void handleKey(String key, int keycode) {
        String k = key == null ? "" : key;
        switch (k) {
            case "back":
                performGlobalAction(GLOBAL_ACTION_BACK);
                return;
            case "home":
                performGlobalAction(GLOBAL_ACTION_HOME);
                return;
            case "recents":
                performGlobalAction(GLOBAL_ACTION_RECENTS);
                return;
            case "notif":
                performGlobalAction(GLOBAL_ACTION_NOTIFICATIONS);
                return;
            case "collapse":
                performGlobalAction(GLOBAL_ACTION_BACK);
                return;
            case "settings":
                try {
                    Intent i = new Intent(Settings.ACTION_SETTINGS);
                    i.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK);
                    startActivity(i);
                } catch (Exception ignored) {
                }
                return;
            case "power":
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) {
                    performGlobalAction(GLOBAL_ACTION_LOCK_SCREEN);
                }
                return;
            case "volup":
                try {
                    android.media.AudioManager am = (android.media.AudioManager) getSystemService(Context.AUDIO_SERVICE);
                    if (am != null) am.adjustStreamVolume(android.media.AudioManager.STREAM_MUSIC,
                            android.media.AudioManager.ADJUST_RAISE, android.media.AudioManager.FLAG_SHOW_UI);
                } catch (Exception ignored) {
                }
                return;
            default:
                break;
        }
        switch (keycode) {
            case 3:
                performGlobalAction(GLOBAL_ACTION_HOME);
                break;
            case 4:
                performGlobalAction(GLOBAL_ACTION_BACK);
                break;
            case 187:
                performGlobalAction(GLOBAL_ACTION_RECENTS);
                break;
            default:
                break;
        }
    }

    public void setFocusedText(String text) {
        if (text == null) return;
        AccessibilityNodeInfo node = focusedEditable();
        if (node != null) {
            try {
                Bundle args = new Bundle();
                args.putCharSequence(AccessibilityNodeInfo.ACTION_ARGUMENT_SET_TEXT_CHARSEQUENCE, text);
                if (node.performAction(AccessibilityNodeInfo.ACTION_SET_TEXT, args)) return;
            } catch (Exception ignored) {
            }
        }
        ClipboardManager cm = (ClipboardManager) getSystemService(Context.CLIPBOARD_SERVICE);
        if (cm != null) cm.setPrimaryClip(ClipData.newPlainText("Lumferry", text));
        main.postDelayed(this::pasteFocused, 160);
    }

    public void pasteFocused() {
        AccessibilityNodeInfo node = focusedEditable();
        if (node == null) return;
        try {
            node.performAction(AccessibilityNodeInfo.ACTION_FOCUS);
            node.performAction(AccessibilityNodeInfo.ACTION_PASTE);
        } catch (Exception e) {
            Log.w(TAG, "paste failed: " + e.getMessage());
        }
    }

    private AccessibilityNodeInfo focusedEditable() {
        try {
            AccessibilityNodeInfo root = getRootInActiveWindow();
            if (root == null) return null;
            AccessibilityNodeInfo node = root.findFocus(AccessibilityNodeInfo.FOCUS_INPUT);
            if (node == null) node = root.findFocus(AccessibilityNodeInfo.FOCUS_ACCESSIBILITY);
            return node;
        } catch (Exception e) {
            return null;
        }
    }

    private int[] realSize() {
        WindowManager wm = (WindowManager) getSystemService(Context.WINDOW_SERVICE);
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
            Rect r = wm.getMaximumWindowMetrics().getBounds();
            if (r.width() > 0 && r.height() > 0) return new int[]{r.width(), r.height()};
        }
        DisplayMetrics dm = new DisplayMetrics();
        wm.getDefaultDisplay().getRealMetrics(dm);
        return new int[]{dm.widthPixels, dm.heightPixels};
    }

    private static float clamp(float v, float lo, float hi) {
        return v < lo ? lo : (v > hi ? hi : v);
    }
}