package com.lumferry.app;

import android.content.Context;
import android.graphics.Canvas;
import android.graphics.Color;
import android.graphics.LinearGradient;
import android.graphics.Paint;
import android.graphics.Path;
import android.graphics.RadialGradient;
import android.graphics.RectF;
import android.graphics.Shader;
import android.graphics.SweepGradient;
import android.text.TextPaint;
import android.text.TextUtils;
import android.util.AttributeSet;
import android.view.Choreographer;
import android.view.HapticFeedbackConstants;
import android.view.MotionEvent;
import android.view.View;

import java.util.ArrayList;
import java.util.HashMap;
import java.util.List;
import java.util.Map;

/**
 * 手机端「协同雷达」：与电脑首页雷达同源的球体交互与动效。
 * - 本机圆球居中呼吸，外围扫描环旋转、涟漪扩散；
 * - 附近/已配对电脑以圆球出现（弹入、悬浮呼吸）；
 * - 点按电脑圆球即可发起加密协同；把电脑圆球拖到本机圆球松手同样发起协同。
 */
public class RadarView extends View implements Choreographer.FrameCallback {
    public static final class Orb {
        public final String id;
        public final String name;
        public final String sub;
        public final String host;
        public final int port;
        public final boolean paired;
        public final boolean live;
        /** 用户手动断开过的已配对电脑：仍在附近扫描结果里，但圆球变淡并提示「已断开 · 点一下重新连接」。 */
        public final boolean disconnected;
        /** pc / phone / tablet / device：用于在圆球里画对应的设备小图标。 */
        public final String kind;

        public Orb(String id, String name, String sub, String host, int port, boolean paired, boolean live) {
            this(id, name, sub, host, port, paired, live, "pc", false);
        }

        public Orb(String id, String name, String sub, String host, int port, boolean paired, boolean live, String kind) {
            this(id, name, sub, host, port, paired, live, kind, false);
        }

        public Orb(String id, String name, String sub, String host, int port, boolean paired, boolean live, String kind, boolean disconnected) {
            this.id = id;
            this.name = name == null ? "设备" : name;
            this.sub = sub == null ? "" : sub;
            this.host = host == null ? "" : host;
            this.port = port;
            this.paired = paired;
            this.live = live;
            this.disconnected = disconnected;
            this.kind = kind == null || kind.isEmpty() ? "pc" : kind;
        }
    }

    public interface Listener {
        void onOrbConnect(Orb orb);

        /** 把圆球拖入本机圆球松手时触发；默认沿用点按行为，发送页据此区分「点按发送 / 拖入协同」。 */
        default void onOrbDragConnect(Orb orb) {
            onOrbConnect(orb);
        }
    }

    private static final class Item {
        Orb orb;
        long appearAt;
        float x, y, tx, ty;
        float pulse;
        boolean returning;
        float flash;
    }

    private static final class Ripple {
        long start;
        float r0;
        int color;

        Ripple(long start, float r0, int color) {
            this.start = start;
            this.r0 = r0;
            this.color = color;
        }
    }

    private final List<Item> items = new ArrayList<>();
    private final List<Ripple> ripples = new ArrayList<>();
    private final Map<String, Item> byId = new HashMap<>();
    private Listener listener;
    private Choreographer choreo;
    private boolean running;

    private float density;
    private int W, H;
    private float CX, CY, centerR, orbR, rx, ry;
    private long lastMs;
    private float sweepDeg;
    private float centerPulse;
    private int dragIndex = -1;
    private boolean dragging;
    private float downX, downY;
    private boolean snapNear;
    private long lastIdleRipple;

    private final Paint ringPaint = new Paint(Paint.ANTI_ALIAS_FLAG);
    private final Paint dashPaint = new Paint(Paint.ANTI_ALIAS_FLAG);
    private final Paint glowPaint = new Paint(Paint.ANTI_ALIAS_FLAG);
    private final Paint orbPaint = new Paint(Paint.ANTI_ALIAS_FLAG);
    private final Paint orbStroke = new Paint(Paint.ANTI_ALIAS_FLAG);
    private final Paint textPaint = new Paint(Paint.ANTI_ALIAS_FLAG);
    private final Paint subPaint = new Paint(Paint.ANTI_ALIAS_FLAG);
    private final Paint centerText = new Paint(Paint.ANTI_ALIAS_FLAG);
    private final Paint glyphPaint = new Paint(Paint.ANTI_ALIAS_FLAG);
    private final Paint linkPaint = new Paint(Paint.ANTI_ALIAS_FLAG);
    private final Paint ripplePaint = new Paint(Paint.ANTI_ALIAS_FLAG);
    private final TextPaint ellipsizePaint = new TextPaint(Paint.ANTI_ALIAS_FLAG);
    private final TextPaint subEllipsizePaint = new TextPaint(Paint.ANTI_ALIAS_FLAG);
    private final Path sweepPath = new Path();
    private final RectF sweepRect = new RectF();
    private final RectF monitorRect = new RectF();

    public RadarView(Context c) {
        this(c, null);
    }

    public RadarView(Context c, AttributeSet a) {
        this(c, a, 0);
    }

    public RadarView(Context c, AttributeSet a, int defStyle) {
        super(c, a, defStyle);
        density = getResources().getDisplayMetrics().density;
        setLayerType(View.LAYER_TYPE_HARDWARE, null);
        setWillNotDraw(false);
        ringPaint.setStyle(Paint.Style.STROKE);
        ringPaint.setStrokeWidth(dp(1.2f));
        ringPaint.setColor(Color.argb(46, 79, 168, 255));
        dashPaint.setStyle(Paint.Style.STROKE);
        dashPaint.setStrokeWidth(dp(1.4f));
        dashPaint.setColor(Color.argb(82, 79, 168, 255));
        dashPaint.setPathEffect(new android.graphics.DashPathEffect(new float[]{dp(4), dp(6)}, 0));
        glowPaint.setStyle(Paint.Style.FILL);
        orbStroke.setStyle(Paint.Style.STROKE);
        orbStroke.setStrokeWidth(dp(2.2f));
        orbStroke.setColor(Color.argb(235, 255, 255, 255));
        textPaint.setColor(Color.parseColor("#17324F"));
        textPaint.setTextAlign(Paint.Align.CENTER);
        textPaint.setTypeface(android.graphics.Typeface.DEFAULT_BOLD);
        textPaint.setTextSize(sp(12.5f));
        subPaint.setColor(Color.parseColor("#6F8FB5"));
        subPaint.setTextAlign(Paint.Align.CENTER);
        subPaint.setTextSize(sp(10f));
        centerText.setColor(Color.WHITE);
        centerText.setTextAlign(Paint.Align.CENTER);
        centerText.setTypeface(android.graphics.Typeface.DEFAULT_BOLD);
        centerText.setTextSize(sp(12f));
        glyphPaint.setColor(Color.WHITE);
        glyphPaint.setTextAlign(Paint.Align.CENTER);
        glyphPaint.setTypeface(android.graphics.Typeface.DEFAULT_BOLD);
        glyphPaint.setTextSize(sp(11f));
        linkPaint.setStyle(Paint.Style.STROKE);
        linkPaint.setStrokeWidth(dp(1.8f));
        linkPaint.setColor(Color.argb(150, 79, 168, 255));
        ripplePaint.setStyle(Paint.Style.STROKE);
        ripplePaint.setStrokeWidth(dp(1.5f));
        ellipsizePaint.set(textPaint);
    }

    private float dp(float v) {
        return v * density;
    }

    private float sp(float v) {
        return v * getResources().getDisplayMetrics().scaledDensity;
    }

    public void setListener(Listener l) {
        listener = l;
    }

    public void setOrbs(List<Orb> next) {
        long now = android.os.SystemClock.uptimeMillis();
        Map<String, Item> old = new HashMap<>();
        for (Item it : items) old.put(it.orb.id, it);
        List<Item> out = new ArrayList<>();
        byId.clear();
        for (Orb o : next) {
            Item it = old.get(o.id);
            if (it == null) {
                it = new Item();
                it.orb = o;
                it.appearAt = now;
                it.x = CX;
                it.y = CY;
                it.pulse = 0.8f;
            } else {
                it.orb = o;
            }
            out.add(it);
            byId.put(o.id, it);
        }
        items.clear();
        items.addAll(out);
        requestFrame();
        invalidate();
    }

    /** 协同连接成功时在雷达中心放一圈庆祝涟漪。 */
    public void celebrate() {
        centerPulse = 1f;
        ripples.add(new Ripple(android.os.SystemClock.uptimeMillis(), centerR * 0.9f, Color.argb(190, 79, 168, 255)));
        invalidate();
    }

    @Override
    protected void onAttachedToWindow() {
        super.onAttachedToWindow();
        choreo = Choreographer.getInstance();
        running = true;
        lastMs = 0;
        requestFrame();
    }

    @Override
    protected void onDetachedFromWindow() {
        running = false;
        if (choreo != null) choreo.removeFrameCallback(this);
        super.onDetachedFromWindow();
    }

    private void requestFrame() {
        if (running && choreo != null) {
            choreo.removeFrameCallback(this);
            choreo.postFrameCallback(this);
        }
    }

    @Override
    public void doFrame(long frameTimeNanos) {
        if (!running) return;
        long now = frameTimeNanos / 1_000_000L;
        float dt = lastMs == 0 ? 0.016f : Math.min(0.05f, (now - lastMs) / 1000f);
        lastMs = now;
        sweepDeg = (sweepDeg + dt * 62f) % 360f;
        centerPulse = Math.max(0, centerPulse - dt * 1.8f);
        if (now - lastIdleRipple > 2100 && dragIndex < 0) {
            lastIdleRipple = now;
            ripples.add(new Ripple(now, centerR * 0.9f, Color.argb(95, 79, 168, 255)));
        }
        for (int i = ripples.size() - 1; i >= 0; i--) {
            Ripple r = ripples.get(i);
            if (now - r.start > 1500) ripples.remove(i);
        }
        for (int i = 0; i < items.size(); i++) {
            Item it = items.get(i);
            it.pulse = Math.max(0, it.pulse - dt * 1.4f);
            it.flash = Math.max(0, it.flash - dt * 1.2f);
            if (i != dragIndex) {
                float k = Math.min(1f, dt * 9f);
                it.x += (it.tx - it.x) * k;
                it.y += (it.ty - it.y) * k;
            }
        }
        invalidate();
        choreo.postFrameCallback(this);
    }

    @Override
    protected void onSizeChanged(int w, int h, int oldw, int oldh) {
        super.onSizeChanged(w, h, oldw, oldh);
        W = w;
        H = h;
        CX = W * 0.5f;
        CY = H * 0.53f;
        centerR = dp(35);
        orbR = dp(24);
        rx = Math.min(W * 0.32f, dp(140));
        ry = Math.min(H * 0.26f, dp(70));
    }

    private void layoutTargets() {
        int n = items.size();
        for (int i = 0; i < n; i++) {
            Item it = items.get(i);
            float ang;
            if (n == 1) {
                ang = (float) (-Math.PI * 0.34);
            } else {
                ang = (float) (-Math.PI / 2 + i * (2 * Math.PI / n) + 0.42);
            }
            float maxTx = W - dp(54);
            float minTx = dp(54);
            it.tx = Math.max(minTx, Math.min(maxTx, CX + (float) Math.cos(ang) * rx));
            it.ty = Math.max(dp(38), Math.min(H - dp(66), CY + (float) Math.sin(ang) * ry));
        }
    }

    @Override
    protected void onDraw(Canvas canvas) {
        super.onDraw(canvas);
        if (W <= 0 || H <= 0) return;
        layoutTargets();
        long now = android.os.SystemClock.uptimeMillis();

        // 背景柔光
        glowPaint.setShader(new RadialGradient(CX, CY, Math.max(W, H) * 0.62f,
                new int[]{Color.argb(70, 143, 212, 255), Color.argb(22, 198, 224, 255), Color.argb(0, 255, 255, 255)},
                new float[]{0f, 0.5f, 1f}, Shader.TileMode.CLAMP));
        canvas.drawCircle(CX, CY, Math.max(W, H) * 0.62f, glowPaint);
        glowPaint.setShader(null);

        // 同心环 + 旋转扫描扇
        float r1 = centerR * 1.72f, r2 = centerR * 2.5f;
        canvas.drawCircle(CX, CY, r1, ringPaint);
        canvas.drawCircle(CX, CY, r2, ringPaint);
        canvas.save();
        canvas.rotate(sweepDeg, CX, CY);
        float rr = centerR * 2.5f;
        sweepRect.set(CX - rr, CY - rr, CX + rr, CY + rr);
        sweepPath.reset();
        sweepPath.moveTo(CX, CY);
        sweepPath.arcTo(sweepRect, -30, 56, false);
        sweepPath.close();
        glowPaint.setShader(new SweepGradient(CX, CY,
                new int[]{Color.argb(0, 79, 168, 255), Color.argb(46, 79, 168, 255), Color.argb(0, 79, 168, 255)},
                new float[]{0f, 0.08f, 0.16f}));
        canvas.rotate(0, CX, CY);
        glowPaint.setAlpha(255);
        canvas.save();
        canvas.rotate(-sweepDeg, CX, CY);
        canvas.rotate(sweepDeg + 0f, CX, CY);
        canvas.restore();
        canvas.drawPath(sweepPath, glowPaint);
        glowPaint.setShader(null);
        canvas.restore();
        canvas.save();
        canvas.rotate(sweepDeg * 0.4f, CX, CY);
        canvas.drawCircle(CX, CY, r2 + dp(7), dashPaint);
        canvas.restore();

        // 涟漪
        for (Ripple r : ripples) {
            float p = clamp((now - r.start) / 1500f);
            float eased = 1f - (1f - p) * (1f - p);
            float rad = r.r0 + eased * centerR * 2.6f;
            int a = (int) (Color.alpha(r.color) * (1f - p) * (1f - p));
            ripplePaint.setColor((r.color & 0x00FFFFFF) | (a << 24));
            canvas.drawCircle(CX, CY, rad, ripplePaint);
        }

        // 拖拽连线 / 已连接连线
        for (int i = 0; i < items.size(); i++) {
            Item it = items.get(i);
            boolean iAmDragging = dragging && i == dragIndex;
            if (iAmDragging && snapNear) {
                linkPaint.setColor(Color.argb(210, 79, 168, 255));
                linkPaint.setStrokeWidth(dp(2.4f));
                canvas.drawLine(CX, CY, it.x, it.y, linkPaint);
            } else if (it.orb.live && !iAmDragging) {
                linkPaint.setColor(Color.argb(70, 52, 185, 140));
                linkPaint.setStrokeWidth(dp(1.6f));
                canvas.drawLine(CX, CY, it.x, it.y, linkPaint);
            }
        }

        // 本机圆球
        float breath = 0.5f + 0.5f * (float) Math.sin(now / 520.0);
        float snapBoost = snapNear && dragging ? 1.1f : 1f;
        float cs = (1f + 0.11f * centerPulse) * snapBoost;
        float cr = centerR * cs;
        glowPaint.setShader(new RadialGradient(CX, CY, cr * 1.85f,
                new int[]{Color.argb((int) (115 + 40 * breath), 143, 212, 255), Color.argb(42, 106, 184, 255), Color.argb(0, 106, 184, 255)},
                new float[]{0f, 0.52f, 1f}, Shader.TileMode.CLAMP));
        canvas.drawCircle(CX, CY, cr * 1.85f, glowPaint);
        glowPaint.setShader(null);
        if (snapNear && dragging) {
            ringPaint.setStrokeWidth(dp(2.2f));
            ringPaint.setColor(Color.argb(170, 79, 168, 255));
            canvas.drawCircle(CX, CY, cr + dp(9) + 2 * breath, ringPaint);
            ringPaint.setStrokeWidth(dp(1.2f));
            ringPaint.setColor(Color.argb(46, 79, 168, 255));
        }
        orbPaint.setShader(new LinearGradient(CX - cr, CY - cr, CX + cr, CY + cr,
                Color.parseColor("#8FD4FF"), Color.parseColor("#4FA8FF"), Shader.TileMode.CLAMP));
        orbPaint.setAlpha(255);
        canvas.drawCircle(CX, CY, cr, orbPaint);
        orbPaint.setShader(null);
        orbStroke.setColor(Color.argb(225, 255, 255, 255));
        canvas.drawCircle(CX, CY, cr - dp(1), orbStroke);
        // 本机手机小图标 + 本机文字（图标在上、文字在下，互不重叠）
        float gw = cr * 0.32f, gh = cr * 0.42f;
        float iconTop = CY - cr * 0.62f;
        monitorRect.set(CX - gw / 2, iconTop, CX + gw / 2, iconTop + gh);
        orbPaint.setColor(Color.argb(235, 255, 255, 255));
        orbPaint.setStyle(Paint.Style.STROKE);
        orbPaint.setStrokeWidth(dp(1.7f));
        canvas.drawRoundRect(monitorRect, dp(3f), dp(3f), orbPaint);
        orbPaint.setStyle(Paint.Style.FILL);
        canvas.drawCircle(CX, monitorRect.bottom + dp(4f), dp(1.7f), orbPaint);
        centerText.setTextSize(sp(11f));
        canvas.drawText("本机", CX, CY + cr * 0.66f, centerText);

        // 设备圆球
        for (int i = 0; i < items.size(); i++) {
            Item it = items.get(i);
            float ap = clamp((now - it.appearAt) / 420f);
            float pop = ap < 1f ? overshoot(ap) : 1f;
            boolean isDrag = i == dragIndex && dragging;
            float scale = (0.55f + 0.45f * pop) * (1f + 0.06f * it.pulse + (isDrag && snapNear ? 0.12f : 0f));
            if (isDrag && snapNear) scale = 1.12f;
            float r = orbR * Math.max(0.01f, scale) * (ap <= 0 ? 0.01f : 1f);
            int alpha = (int) (255 * Math.min(1f, ap * 1.4f));
            float x = it.x, y = it.y;

            if (!isDrag) {
                float floatY = (float) Math.sin(now / 700.0 + i * 1.7) * dp(1.8f);
                y += floatY;
            }
            // 光晕；手动断开的已配对电脑用低饱和灰蓝并明显变淡，但仍保留在扫描结果中可再次点按
            boolean off = it.orb.disconnected && !it.orb.live;
            float bodyA = off ? alpha * 0.72f : alpha;
            int liveColor = it.orb.live ? Color.rgb(52, 185, 140) : (off ? Color.rgb(132, 152, 184) : Color.rgb(79, 168, 255));
            int glowA = (int) ((it.orb.live ? 115 : (off ? 26 : 82 + 32 * breath)) * (alpha / 255f));
            glowPaint.setShader(new RadialGradient(x, y, r * 2.05f,
                    new int[]{(liveColor & 0x00FFFFFF) | (glowA << 24), (liveColor & 0x00FFFFFF) | ((glowA / 4) << 24), (liveColor & 0x00FFFFFF)},
                    new float[]{0f, 0.55f, 1f}, Shader.TileMode.CLAMP));
            canvas.drawCircle(x, y, r * 2.05f, glowPaint);
            glowPaint.setShader(null);

            int c1 = it.orb.live ? Color.parseColor("#62D2AC") : (off ? Color.parseColor("#C8D4E5") : (it.orb.paired ? Color.parseColor("#8FD4FF")
                    : ("tablet".equals(it.orb.kind) ? Color.parseColor("#B7C9FF")
                    : ("phone".equals(it.orb.kind) ? Color.parseColor("#A6E4F3") : Color.parseColor("#A9D8FF")))));
            int c2 = it.orb.live ? Color.parseColor("#2BA97E") : (off ? Color.parseColor("#8299BA") : (it.orb.paired ? Color.parseColor("#3D9BF0")
                    : ("tablet".equals(it.orb.kind) ? Color.parseColor("#6F8DF5")
                    : ("phone".equals(it.orb.kind) ? Color.parseColor("#4FB6D6") : Color.parseColor("#6AB8FF")))));
            orbPaint.setShader(new LinearGradient(x - r, y - r, x + r, y + r, c1, c2, Shader.TileMode.CLAMP));
            orbPaint.setAlpha((int) bodyA);
            canvas.drawCircle(x, y, r, orbPaint);
            orbPaint.setShader(null);
            orbPaint.setAlpha(255);
            orbStroke.setColor(Color.argb((int) (235 * bodyA / 255f), 255, 255, 255));
            canvas.drawCircle(x, y, r - dp(1), orbStroke);
            if (it.orb.live || it.flash > 0) {
                orbStroke.setColor(((int) (220 * Math.max(it.flash, it.orb.live ? 1f : 0f)) << 24) | (liveColor & 0x00FFFFFF));
                orbStroke.setStrokeWidth(dp(2));
                canvas.drawCircle(x, y, r + dp(4) + dp(3) * it.flash, orbStroke);
                orbStroke.setStrokeWidth(dp(2.2f));
            }
            glyphPaint.setAlpha((int) bodyA);
            Paint drawP = orbPaint;
            drawP.setStyle(Paint.Style.STROKE);
            drawP.setColor(Color.argb((int) (240 * bodyA / 255f), 255, 255, 255));
            drawP.setStrokeWidth(dp(1.7f));
            boolean phoneKind = "phone".equals(it.orb.kind);
            boolean tabletKind = "tablet".equals(it.orb.kind);
            if (phoneKind || tabletKind) {
                // 手机：竖长圆角矩形；平板：横宽圆角矩形，底部小圆点表示 Home 键区域。
                float w = tabletKind ? r * 1.02f : r * 0.6f;
                float h = tabletKind ? r * 0.76f : r * 1.0f;
                monitorRect.set(x - w / 2, y - h / 2, x + w / 2, y + h / 2);
                canvas.drawRoundRect(monitorRect, dp(phoneKind ? 5f : 4.5f), dp(phoneKind ? 5f : 4.5f), drawP);
                drawP.setStyle(Paint.Style.FILL);
                canvas.drawCircle(x, monitorRect.bottom - dp(phoneKind ? 5.5f : 4.5f), dp(1.25f), drawP);
            } else {
                // 电脑显示器小图标
                float mw = r * 0.86f, mh = r * 0.62f;
                monitorRect.set(x - mw / 2, y - mh / 2 - dp(2), x + mw / 2, y + mh / 2 - dp(2));
                canvas.drawRoundRect(monitorRect, dp(3), dp(3), drawP);
                drawP.setStyle(Paint.Style.FILL);
                canvas.drawRect(x - dp(3), monitorRect.bottom + dp(1), x + dp(3), monitorRect.bottom + dp(3), drawP);
            }
            drawP.setColor(Color.argb((int) (240 * alpha / 255f), 255, 255, 255));
            if (it.orb.live) {
                drawP.setColor(Color.WHITE);
                canvas.drawCircle(x + r * 0.62f, y - r * 0.62f, dp(4), drawP);
                drawP.setColor(Color.parseColor("#2BA97E"));
                canvas.drawCircle(x + r * 0.62f, y - r * 0.62f, dp(2.2f), drawP);
            }

            // 标签：在上半区时放圆球上方，其余放下方
            boolean topLabel = y < CY - dp(8);
            float nameY = topLabel ? y - r - dp(22) : y + r + dp(15);
            float subY = nameY + dp(12.5f);
            float maxW = dp(124);
            textPaint.setTextSize(sp(11.5f));
            ellipsizePaint.setTextSize(sp(11.5f));
            CharSequence nm = TextUtils.ellipsize(it.orb.name, ellipsizePaint, maxW, TextUtils.TruncateAt.END);
            textPaint.setAlpha(alpha);
            subPaint.setAlpha((int) (alpha * 0.95f));
            canvas.drawText(nm.toString(), x, nameY, textPaint);
            subEllipsizePaint.set(subPaint);
            CharSequence sb = TextUtils.ellipsize(it.orb.sub, subEllipsizePaint, maxW, TextUtils.TruncateAt.END);
            canvas.drawText(sb.toString(), x, subY, subPaint);
        }

        // 空态提示
        if (items.isEmpty()) {
            subPaint.setColor(Color.parseColor("#6F8FB5"));
            subPaint.setTextSize(sp(11.5f));
            int dots = (int) ((now / 420) % 4);
            StringBuilder wait = new StringBuilder("正在搜索同一 Wi-Fi 下的设备");
            for (int k = 0; k < dots; k++) wait.append("·");
            canvas.drawText(wait.toString(), CX, H - dp(12), subPaint);
            subPaint.setTextSize(sp(10f));
        }
    }

    private static float clamp(float v) {
        return v < 0 ? 0 : (v > 1 ? 1 : v);
    }

    private static float overshoot(float t) {
        if (t >= 1f) return 1f;
        float c1 = 1.70158f, c3 = c1 + 1f;
        return 1f + c3 * (t - 1f) * (t - 1f) * (t - 1f) + c1 * (t - 1f) * (t - 1f);
    }

    private int hitOrb(float x, float y) {
        for (int i = items.size() - 1; i >= 0; i--) {
            Item it = items.get(i);
            if (Math.hypot(x - it.x, y - it.y) <= orbR + dp(16)) return i;
        }
        return -1;
    }

    @Override
    public boolean onTouchEvent(MotionEvent e) {
        switch (e.getActionMasked()) {
            case MotionEvent.ACTION_DOWN: {
                int idx = hitOrb(e.getX(), e.getY());
                if (idx < 0) return super.onTouchEvent(e);
                dragIndex = idx;
                dragging = false;
                snapNear = false;
                downX = e.getX();
                downY = e.getY();
                Item it = items.get(idx);
                it.pulse = 1f;
                invalidate();
                return true;
            }
            case MotionEvent.ACTION_MOVE: {
                if (dragIndex < 0 || dragIndex >= items.size()) return true;
                Item it = items.get(dragIndex);
                if (!dragging && Math.hypot(e.getX() - downX, e.getY() - downY) > dp(7)) {
                    dragging = true;
                    it.returning = false;
                    getParent().requestDisallowInterceptTouchEvent(true);
                }
                if (dragging) {
                    it.x = Math.max(dp(38), Math.min(W - dp(38), e.getX()));
                    it.y = Math.max(dp(32), Math.min(H - dp(56), e.getY()));
                    boolean near = Math.hypot(it.x - CX, it.y - CY) <= centerR + orbR + dp(26);
                    if (near != snapNear) {
                        snapNear = near;
                        it.pulse = 1f;
                        performHapticFeedback(HapticFeedbackConstants.VIRTUAL_KEY);
                    }
                    invalidate();
                }
                return true;
            }
            case MotionEvent.ACTION_UP:
            case MotionEvent.ACTION_CANCEL: {
                final int idx = dragIndex;
                dragIndex = -1;
                if (idx < 0 || idx >= items.size()) return true;
                final Item it = items.get(idx);
                final Orb orb = it.orb;
                final boolean wasDrag = dragging;
                final boolean wasNear = snapNear;
                dragging = false;
                snapNear = false;
                try {
                    getParent().requestDisallowInterceptTouchEvent(false);
                } catch (Exception ignored) {
                }
                if (e.getActionMasked() == MotionEvent.ACTION_UP) {
                    if (!wasDrag || wasNear) {
                        it.flash = 1f;
                        it.pulse = 1f;
                        centerPulse = 1f;
                        ripples.add(new Ripple(android.os.SystemClock.uptimeMillis(), centerR * 0.9f,
                                wasDrag ? Color.argb(200, 79, 168, 255) : Color.argb(140, 79, 168, 255)));
                        performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP);
                        if (listener != null) {
                            if (wasDrag) listener.onOrbDragConnect(orb);
                            else listener.onOrbConnect(orb);
                        }
                    }
                }
                invalidate();
                return true;
            }
            default:
                return super.onTouchEvent(e);
        }
    }
}
