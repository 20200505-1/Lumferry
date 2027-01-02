package com.lumferry.app;

import android.app.Activity;
import android.content.ClipData;
import android.content.ContentResolver;
import android.content.Context;
import android.content.Intent;
import android.content.SharedPreferences;
import android.content.res.ColorStateList;
import android.database.Cursor;
import android.graphics.Color;
import android.graphics.Typeface;
import android.graphics.drawable.GradientDrawable;
import android.net.Uri;
import android.os.Bundle;
import android.provider.OpenableColumns;
import android.text.TextUtils;
import android.util.TypedValue;
import android.view.Gravity;
import android.view.View;
import android.view.ViewGroup;
import android.view.WindowInsets;
import android.widget.FrameLayout;
import android.widget.HorizontalScrollView;
import android.widget.LinearLayout;
import android.widget.ProgressBar;
import android.widget.ScrollView;
import android.widget.TextView;
import android.widget.Toast;

import java.util.ArrayList;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

/**
 * 安卓版系统分享详情页：在任意应用点「分享 → 光埠快传」后拉起，
 * 底部卡片式选已配对电脑并走 E2EE v3 /ws/transfer 直接发送文件、链接或文字。
 */
public class ShareTargetActivity extends Activity {
    private static final String PAIR_PREFS = "lumferry_pair";
    private static final Pattern URL_PATTERN = Pattern.compile(
            "(?i)(?:https?://|www\\.)[^\\s<>\"'，。；！？、）】》」』]+");

    private static final int C_INK = 0xFF17324F;
    private static final int C_SUB = 0xFF6F8FB5;
    private static final int C_BLUE = 0xFF4FA8FF;
    private static final int C_BLUE_DEEP = 0xFF2678D6;
    private static final int C_SOFT = 0xFFF3F9FF;
    private static final int C_LINE = 0xFFD9EAFF;
    private static final int C_SEL_BG = 0xFFE8F4FF;
    private static final int C_SEL_LINE = 0xFF7FBFFF;
    private static final int C_SEL_TEXT = 0xFF1F6FC8;

    private static final class PairedPc {
        final String host;
        final int port;
        final String name;
        final String token;

        PairedPc(String host, int port, String name, String token) {
            this.host = host;
            this.port = port;
            this.name = name;
            this.token = token;
        }
    }

    private final List<TransferSender.Item> items = new ArrayList<>();
    private final List<PairedPc> pcs = new ArrayList<>();
    private PairedPc selected;
    private int selectedIndex;

    private ScrollView scroll;
    private FrameLayout root;
    private LinearLayout chipsRow;
    private LinearLayout itemsBox;
    private LinearLayout statusCard;
    private LinearLayout progressRow;
    private ProgressBar progressBar;
    private TextView statusIcon;
    private TextView statusText;
    private TextView sendBtn;
    private TextView closeBtn;

    private boolean sending;
    private boolean done;
    private TransferSender sender;

    @Override
    protected void onCreate(Bundle savedInstanceState) {
        super.onCreate(savedInstanceState);
        getWindow().setStatusBarColor(Color.TRANSPARENT);
        getWindow().setNavigationBarColor(Color.TRANSPARENT);
        parseIntent(getIntent());
        loadPcs();
        if (!pcs.isEmpty()) {
            selectedIndex = 0;
            selected = pcs.get(0);
        }
        setContentView(buildUi());
    }

    @Override
    protected void onNewIntent(Intent intent) {
        super.onNewIntent(intent);
        if (sending) return;
        setIntent(intent);
        items.clear();
        parseIntent(intent);
        rebuildItems();
        rebuildChips();
    }

    @Override
    protected void onDestroy() {
        if (sender != null) sender.close();
        super.onDestroy();
    }

    @Override
    public void onBackPressed() {
        if (sending) {
            toast("正在发送，请稍候…");
            return;
        }
        super.onBackPressed();
    }

    private int dp(float v) {
        return Math.round(TypedValue.applyDimension(TypedValue.COMPLEX_UNIT_DIP, v,
                getResources().getDisplayMetrics()));
    }

    private GradientDrawable roundBg(int fill, float radiusDp, int strokeColor, float strokeDp) {
        GradientDrawable g = new GradientDrawable();
        g.setColor(fill);
        g.setCornerRadius(dp(radiusDp));
        if (strokeColor != 0) g.setStroke(Math.max(1, dp(strokeDp)), strokeColor);
        return g;
    }

    private GradientDrawable softButtonBg(int top, int bottom, float radiusDp) {
        GradientDrawable g = new GradientDrawable(GradientDrawable.Orientation.TL_BR, new int[]{top, bottom});
        g.setCornerRadius(dp(radiusDp));
        return g;
    }

    private TextView text(String s, float sp, int color, boolean bold) {
        TextView t = new TextView(this);
        t.setText(s);
        t.setTextSize(sp);
        t.setTextColor(color);
        if (bold) t.setTypeface(Typeface.DEFAULT, Typeface.BOLD);
        t.setLineSpacing(0, 1.12f);
        return t;
    }

    private LinearLayout.LayoutParams lp(int w, int h) {
        return new LinearLayout.LayoutParams(w, h);
    }

    private LinearLayout.LayoutParams lpTop(int w, int h, int topDp) {
        LinearLayout.LayoutParams p = new LinearLayout.LayoutParams(w, h);
        p.topMargin = dp(topDp);
        return p;
    }

    private View buildUi() {
        root = new FrameLayout(this);
        root.setBackgroundColor(0x66102438);

        scroll = new ScrollView(this);
        scroll.setFillViewport(false);
        scroll.setClipToPadding(false);
        FrameLayout.LayoutParams scLp = new FrameLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT, Gravity.BOTTOM);
        scLp.setMargins(dp(10), dp(28), dp(10), dp(10));
        scroll.setLayoutParams(scLp);
        root.addView(scroll);
        scroll.setOnClickListener(v -> { });

        LinearLayout card = new LinearLayout(this);
        card.setOrientation(LinearLayout.VERTICAL);
        card.setBackground(roundBg(Color.WHITE, 26, C_LINE, 1));
        card.setPadding(dp(16), dp(14), dp(16), dp(14));
        card.setElevation(dp(14));
        card.setClickable(true);
        scroll.addView(card, new ScrollView.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT));

        // 顶部：应用徽标 + 标题 + 关闭
        LinearLayout header = new LinearLayout(this);
        header.setOrientation(LinearLayout.HORIZONTAL);
        header.setGravity(Gravity.CENTER_VERTICAL);
        TextView logo = text("光", 19, Color.WHITE, true);
        logo.setGravity(Gravity.CENTER);
        logo.setBackground(softButtonBg(0xFF8FD4FF, 0xFF55ADFF, 13));
        header.addView(logo, lp(dp(42), dp(42)));
        LinearLayout titleBox = new LinearLayout(this);
        titleBox.setOrientation(LinearLayout.VERTICAL);
        LinearLayout.LayoutParams tlp = new LinearLayout.LayoutParams(0, ViewGroup.LayoutParams.WRAP_CONTENT, 1f);
        tlp.leftMargin = dp(11);
        titleBox.addView(text("分享到电脑", 18.5f, C_INK, true));
        TextView sub = text("光埠快传 · 端到端加密", 11.5f, C_SUB, false);
        LinearLayout.LayoutParams subLp = lp(ViewGroup.LayoutParams.WRAP_CONTENT, ViewGroup.LayoutParams.WRAP_CONTENT);
        subLp.topMargin = dp(2);
        titleBox.addView(sub, subLp);
        header.addView(titleBox, tlp);
        closeBtn = text("关闭", 12, C_BLUE_DEEP, true);
        closeBtn.setGravity(Gravity.CENTER);
        closeBtn.setPadding(dp(13), dp(7), dp(13), dp(7));
        closeBtn.setBackground(roundBg(0xFFECF5FF, 999, 0, 0));
        closeBtn.setOnClickListener(v -> {
            if (sending) {
                toast("正在发送，请稍候…");
                return;
            }
            finish();
        });
        header.addView(closeBtn);
        card.addView(header);

        // 分享内容
        TextView itemsTitle = text("", 12.5f, C_SUB, true);
        itemsTitle.setTag("itemsTitle");
        card.addView(itemsTitle, lpTop(ViewGroup.LayoutParams.WRAP_CONTENT,
                ViewGroup.LayoutParams.WRAP_CONTENT, 16));
        itemsBox = new LinearLayout(this);
        itemsBox.setOrientation(LinearLayout.VERTICAL);
        card.addView(itemsBox, lpTop(ViewGroup.LayoutParams.MATCH_PARENT,
                ViewGroup.LayoutParams.WRAP_CONTENT, 8));

        // 发送目标
        card.addView(text("发送到", 12.5f, C_SUB, true), lpTop(
                ViewGroup.LayoutParams.WRAP_CONTENT, ViewGroup.LayoutParams.WRAP_CONTENT, 16));
        LinearLayout targetBox = new LinearLayout(this);
        targetBox.setOrientation(LinearLayout.VERTICAL);
        card.addView(targetBox, lpTop(ViewGroup.LayoutParams.MATCH_PARENT,
                ViewGroup.LayoutParams.WRAP_CONTENT, 8));
        if (pcs.isEmpty()) {
            buildNoPairCard(targetBox);
        } else {
            HorizontalScrollView hsv = new HorizontalScrollView(this);
            hsv.setHorizontalScrollBarEnabled(false);
            hsv.setOverScrollMode(View.OVER_SCROLL_NEVER);
            chipsRow = new LinearLayout(this);
            chipsRow.setOrientation(LinearLayout.HORIZONTAL);
            chipsRow.setPadding(0, dp(1), dp(4), dp(1));
            hsv.addView(chipsRow, new HorizontalScrollView.LayoutParams(
                    ViewGroup.LayoutParams.WRAP_CONTENT, ViewGroup.LayoutParams.WRAP_CONTENT));
            targetBox.addView(hsv);
            rebuildChips();
        }

        // 进度/结果卡片
        statusCard = new LinearLayout(this);
        statusCard.setOrientation(LinearLayout.VERTICAL);
        statusCard.setBackground(roundBg(C_SOFT, 16, 0, 0));
        statusCard.setPadding(dp(13), dp(11), dp(13), dp(11));
        statusCard.setVisibility(View.GONE);
        LinearLayout.LayoutParams stLp = new LinearLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT);
        stLp.topMargin = dp(12);
        statusCard.setLayoutParams(stLp);

        progressRow = new LinearLayout(this);
        progressRow.setOrientation(LinearLayout.HORIZONTAL);
        progressRow.setGravity(Gravity.CENTER_VERTICAL);
        progressBar = new ProgressBar(this, null, android.R.attr.progressBarStyleHorizontal);
        progressBar.setMax(100);
        progressBar.setProgress(0);
        progressBar.setProgressTintList(ColorStateList.valueOf(C_BLUE));
        progressBar.setProgressBackgroundTintList(ColorStateList.valueOf(0xFFDCECFF));
        progressRow.addView(progressBar, new LinearLayout.LayoutParams(0, dp(20), 1f));
        statusIcon = text("✓", 16, 0xFF34B98C, true);
        statusIcon.setGravity(Gravity.CENTER);
        statusIcon.setVisibility(View.GONE);
        LinearLayout.LayoutParams iconLp = lp(dp(28), dp(28));
        iconLp.leftMargin = dp(8);
        progressRow.addView(statusIcon, iconLp);
        statusCard.addView(progressRow, lp(ViewGroup.LayoutParams.MATCH_PARENT,
                ViewGroup.LayoutParams.WRAP_CONTENT));

        statusText = text("", 13, 0xFF416A96, false);
        LinearLayout.LayoutParams statusTextLp = new LinearLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT);
        statusTextLp.topMargin = dp(7);
        statusCard.addView(statusText, statusTextLp);
        card.addView(statusCard);

        // 发送按钮
        sendBtn = text("端到端加密发送", 15.5f, Color.WHITE, true);
        sendBtn.setGravity(Gravity.CENTER);
        sendBtn.setBackground(softButtonBg(0xFF6CC0FF, 0xFF3D9BF0, 16));
        sendBtn.setElevation(dp(6));
        sendBtn.setOnClickListener(v -> onSendClicked());
        LinearLayout.LayoutParams btnLp = new LinearLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, dp(50));
        btnLp.topMargin = dp(14);
        card.addView(sendBtn, btnLp);
        if (pcs.isEmpty()) sendBtn.setVisibility(View.GONE);

        // 底部说明
        TextView foot = text("不经过云端 · 仅已配对电脑可接收 · 端到端加密（E2EE v3）",
                11, 0xFF8AA6C8, false);
        foot.setGravity(Gravity.CENTER);
        LinearLayout.LayoutParams footLp = new LinearLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT);
        footLp.topMargin = dp(10);
        footLp.bottomMargin = dp(2);
        card.addView(foot, footLp);

        rebuildItems();
        updateSendButton();

        root.setOnApplyWindowInsetsListener((v, insets) -> {
            int bottom = 0;
            if (android.os.Build.VERSION.SDK_INT >= 30) {
                bottom = insets.getInsets(WindowInsets.Type.systemBars()).bottom;
            } else {
                bottom = insets.getSystemWindowInsetBottom();
            }
            FrameLayout.LayoutParams p = (FrameLayout.LayoutParams) scroll.getLayoutParams();
            int want = dp(10) + bottom;
            if (p.bottomMargin != want) {
                p.bottomMargin = want;
                scroll.setLayoutParams(p);
            }
            return insets;
        });
        return root;
    }

    private void buildNoPairCard(LinearLayout targetBox) {
        LinearLayout box = new LinearLayout(this);
        box.setOrientation(LinearLayout.VERTICAL);
        box.setBackground(roundBg(C_SOFT, 16, 0, 0));
        box.setPadding(dp(14), dp(13), dp(14), dp(13));
        box.addView(text("还没有配对电脑", 14.5f, C_INK, true));
        TextView desc = text("先在光埠快传 App 中与电脑完成一次 6 位码配对，之后这里会直接列出你的电脑，一键加密发送。",
                12, C_SUB, false);
        LinearLayout.LayoutParams dlp = new LinearLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT);
        dlp.topMargin = dp(5);
        box.addView(desc, dlp);
        TextView pairBtn = text("打开光埠快传 · 配对电脑", 13.5f, Color.WHITE, true);
        pairBtn.setGravity(Gravity.CENTER);
        pairBtn.setBackground(softButtonBg(0xFF6CC0FF, 0xFF3D9BF0, 13));
        pairBtn.setOnClickListener(v -> {
            Intent i = new Intent(this, MainActivity.class);
            i.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK | Intent.FLAG_ACTIVITY_CLEAR_TOP);
            startActivity(i);
            finish();
        });
        LinearLayout.LayoutParams plp = new LinearLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, dp(42));
        plp.topMargin = dp(11);
        box.addView(pairBtn, plp);
        targetBox.addView(box);
    }

    private void rebuildItems() {
        if (itemsBox == null) return;
        itemsBox.removeAllViews();
        TextView title = null;
        View v = ((ViewGroup) itemsBox.getParent()).findViewWithTag("itemsTitle");
        if (v instanceof TextView) title = (TextView) v;
        if (title != null) {
            title.setText(items.isEmpty() ? "分享内容" : "分享内容 · " + items.size() + " 项");
        }
        if (items.isEmpty()) {
            LinearLayout empty = new LinearLayout(this);
            empty.setOrientation(LinearLayout.VERTICAL);
            empty.setBackground(roundBg(C_SOFT, 16, 0, 0));
            empty.setPadding(dp(14), dp(14), dp(14), dp(14));
            empty.addView(text("没有可分享的内容", 14.5f, C_INK, true));
            TextView d = text("请回到应用重新选择文件、链接或文字后分享到光埠快传。", 12, C_SUB, false);
            LinearLayout.LayoutParams dlp = lp(ViewGroup.LayoutParams.MATCH_PARENT,
                    ViewGroup.LayoutParams.WRAP_CONTENT);
            dlp.topMargin = dp(4);
            empty.addView(d, dlp);
            itemsBox.addView(empty);
            return;
        }
        int show = Math.min(items.size(), 4);
        for (int i = 0; i < show; i++) {
            itemsBox.addView(buildItemRow(items.get(i), i == 0 ? 0 : 8));
        }
        if (items.size() > show) {
            TextView more = text("另有 " + (items.size() - show) + " 项，将按顺序全部发送",
                    12, C_SUB, false);
            more.setGravity(Gravity.CENTER);
            more.setPadding(dp(10), dp(8), dp(10), dp(2));
            itemsBox.addView(more);
        }
    }

    private View buildItemRow(TransferSender.Item it, int topMarginDp) {
        LinearLayout row = new LinearLayout(this);
        row.setOrientation(LinearLayout.HORIZONTAL);
        row.setGravity(Gravity.CENTER_VERTICAL);
        row.setBackground(roundBg(0xFFF8FBFF, 14, 0xFFDCEBFF, 1));
        row.setPadding(dp(10), dp(9), dp(10), dp(9));
        LinearLayout.LayoutParams rlp = new LinearLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT);
        rlp.topMargin = dp(topMarginDp);
        row.setLayoutParams(rlp);

        String icon;
        int iconBg;
        String sub;
        if ("file".equals(it.kind)) {
            String mime = it.mime == null ? "" : it.mime.toLowerCase();
            if (mime.startsWith("image/")) {
                icon = "图";
                iconBg = 0xFF59B0FF;
                sub = "图片 · 加密保存到电脑接收目录";
            } else if (mime.startsWith("video/")) {
                icon = "视";
                iconBg = 0xFF8F8CF0;
                sub = "视频 · 加密保存到电脑接收目录";
            } else if (mime.startsWith("audio/")) {
                icon = "音";
                iconBg = 0xFF3FC0C8;
                sub = "音频 · 加密保存到电脑接收目录";
            } else {
                icon = "件";
                iconBg = 0xFF7EA6D6;
                sub = "文件 · 加密保存到电脑接收目录";
            }
        } else if ("link".equals(it.kind)) {
            icon = "链";
            iconBg = 0xFF59B0FF;
            sub = it.content;
        } else {
            icon = "文";
            iconBg = 0xFF45C29B;
            sub = it.content.replace('\n', ' ');
        }
        TextView badge = text(icon, 14.5f, Color.WHITE, true);
        badge.setGravity(Gravity.CENTER);
        badge.setBackground(roundBg(iconBg, 11, 0, 0));
        row.addView(badge, lp(dp(36), dp(36)));

        LinearLayout main = new LinearLayout(this);
        main.setOrientation(LinearLayout.VERTICAL);
        LinearLayout.LayoutParams mlp = new LinearLayout.LayoutParams(
                0, ViewGroup.LayoutParams.WRAP_CONTENT, 1f);
        mlp.leftMargin = dp(10);
        String name = it.name.isEmpty() ? ("link".equals(it.kind) ? "分享的链接"
                : ("text".equals(it.kind) ? "分享的文字" : "分享文件")) : it.name;
        TextView nameTv = text(name, 14.5f, C_INK, true);
        nameTv.setSingleLine(true);
        nameTv.setEllipsize(TextUtils.TruncateAt.END);
        main.addView(nameTv);
        TextView subTv = text(sub, 11.5f, 0xFF6F8FB5, false);
        subTv.setSingleLine(true);
        subTv.setEllipsize(TextUtils.TruncateAt.END);
        LinearLayout.LayoutParams slp = lp(ViewGroup.LayoutParams.MATCH_PARENT,
                ViewGroup.LayoutParams.WRAP_CONTENT);
        slp.topMargin = dp(2);
        main.addView(subTv, slp);
        row.addView(main, mlp);
        return row;
    }

    private void rebuildChips() {
        if (chipsRow == null) return;
        chipsRow.removeAllViews();
        for (int i = 0; i < pcs.size(); i++) {
            final int idx = i;
            PairedPc p = pcs.get(i);
            boolean sel = i == selectedIndex;
            TextView chip = text((sel ? "✓ " : "") + p.name, 13, sel ? C_SEL_TEXT : 0xFF2F7DCB, sel);
            chip.setSingleLine(true);
            chip.setEllipsize(TextUtils.TruncateAt.END);
            chip.setMaxWidth(dp(190));
            chip.setBackground(roundBg(sel ? C_SEL_BG : 0xFFF8FBFF, 999, sel ? C_SEL_LINE : C_LINE, 1));
            chip.setPadding(dp(14), dp(9), dp(14), dp(9));
            LinearLayout.LayoutParams clp = new LinearLayout.LayoutParams(
                    ViewGroup.LayoutParams.WRAP_CONTENT, ViewGroup.LayoutParams.WRAP_CONTENT);
            clp.rightMargin = dp(8);
            chip.setLayoutParams(clp);
            chip.setOnClickListener(v -> {
                if (sending) return;
                selectedIndex = idx;
                selected = pcs.get(idx);
                rebuildChips();
            });
            chipsRow.addView(chip);
        }
    }

    private void updateSendButton() {
        if (sendBtn == null) return;
        if (done) {
            sendBtn.setText("完成");
            sendBtn.setBackground(softButtonBg(0xFF62D2AC, 0xFF34B98C, 16));
            sendBtn.setTextColor(Color.WHITE);
        } else if (sending) {
            sendBtn.setText("正在发送…");
            sendBtn.setBackground(softButtonBg(0xFFB9DCFF, 0xFF9BCBFA, 16));
            sendBtn.setTextColor(Color.WHITE);
        } else {
            sendBtn.setText("端到端加密发送");
            sendBtn.setBackground(softButtonBg(0xFF6CC0FF, 0xFF3D9BF0, 16));
            sendBtn.setTextColor(Color.WHITE);
        }
    }

    private void showSendingStatus(String msg, int pct) {
        statusCard.setVisibility(View.VISIBLE);
        statusCard.setBackground(roundBg(C_SOFT, 16, 0, 0));
        progressRow.setVisibility(View.VISIBLE);
        progressBar.setVisibility(View.VISIBLE);
        progressBar.setProgress(Math.max(0, Math.min(100, pct)));
        statusIcon.setVisibility(View.GONE);
        statusText.setTextColor(0xFF416A96);
        statusText.setText(msg);
        scrollToBottom();
    }

    private void showResultStatus(boolean ok, String msg) {
        statusCard.setVisibility(View.VISIBLE);
        statusCard.setBackground(roundBg(ok ? 0xFFEBFAF4 : 0xFFFEF0F2, 16, 0, 0));
        progressRow.setVisibility(View.VISIBLE);
        progressBar.setVisibility(View.GONE);
        statusIcon.setVisibility(View.VISIBLE);
        statusIcon.setText(ok ? "✓" : "!");
        statusIcon.setTextColor(ok ? 0xFF2BA97E : 0xFFE06B78);
        statusIcon.setBackground(roundBg(ok ? 0xFFD2F3E5 : 0xFFFBDFE3, 999, 0, 0));
        statusText.setTextColor(ok ? 0xFF1E8C66 : 0xFFC24C5B);
        statusText.setText(msg);
        scrollToBottom();
    }

    private void scrollToBottom() {
        if (scroll == null) return;
        scroll.post(() -> scroll.fullScroll(View.FOCUS_DOWN));
    }

    private void onSendClicked() {
        if (done) {
            finish();
            return;
        }
        if (sending) return;
        if (items.isEmpty()) {
            toast("没有可分享的内容");
            return;
        }
        if (selected == null) {
            showResultStatus(false, "还没有配对电脑，请先打开光埠快传完成配对");
            return;
        }
        final PairedPc target = selected;
        sending = true;
        updateSendButton();
        showSendingStatus("正在连接「" + target.name + "」…", 4);
        final TransferSender s = new TransferSender(this, target.host, target.port, target.name, target.token);
        sender = s;
        final List<TransferSender.Item> sendingItems = new ArrayList<>(items);
        Thread t = new Thread(() -> {
            try {
                s.sendAll(sendingItems, new TransferSender.Progress() {
                    @Override
                    public void onProgress(int pct, String msg) {
                        runOnUiThread(() -> {
                            if (isFinishing() || isDestroyed() || done) return;
                            showSendingStatus(msg, pct);
                        });
                    }
                });
                runOnUiThread(() -> {
                    if (isFinishing() || isDestroyed()) return;
                    sending = false;
                    done = true;
                    updateSendButton();
                    showResultStatus(true, "已发送到「" + target.name + "」\n内容已端到端加密送达电脑");
                    root.postDelayed(() -> {
                        if (!isFinishing() && !isDestroyed()) finish();
                    }, 1600);
                });
            } catch (Exception e) {
                final String msg = friendlyError(e, target.name);
                runOnUiThread(() -> {
                    if (isFinishing() || isDestroyed()) return;
                    sending = false;
                    done = false;
                    updateSendButton();
                    showResultStatus(false, msg);
                });
            }
        }, "lumferry-share-send");
        t.start();
    }

    private String friendlyError(Exception e, String pcName) {
        String m = e.getMessage() == null ? "" : e.getMessage();
        String low = m.toLowerCase();
        if (low.contains("failed to connect") || low.contains("connection refused")
                || low.contains("econnrefused") || low.contains("unreachable")) {
            return "连接不到电脑「" + pcName + "」\n请确认电脑端光埠快传已打开，且手机和电脑在同一网络";
        }
        if (m.contains("超时") || low.contains("timeout") || low.contains("timed out")) {
            return "电脑没有响应，请确认电脑端光埠快传已打开后重试";
        }
        if (m.isEmpty()) return "发送失败，请稍后重试";
        return "发送失败：" + m;
    }

    private void toast(String s) {
        Toast.makeText(this, s, Toast.LENGTH_SHORT).show();
    }

    @SuppressWarnings("deprecation")
    private void parseIntent(Intent it) {
        if (it == null) return;
        String action = it.getAction();
        if (!Intent.ACTION_SEND.equals(action) && !Intent.ACTION_SEND_MULTIPLE.equals(action)) return;
        String type = it.getType() == null ? "" : it.getType();

        LinkedHashSet<Uri> uriSet = new LinkedHashSet<>();
        try {
            Bundle extras = it.getExtras();
            Object stream = extras != null ? extras.get(Intent.EXTRA_STREAM) : null;
            if (stream instanceof Uri) {
                uriSet.add((Uri) stream);
            } else if (stream instanceof String) {
                Uri u = Uri.parse(((String) stream).trim());
                if (u != null) uriSet.add(u);
            } else if (stream instanceof java.util.ArrayList) {
                for (Object o : (java.util.ArrayList<?>) stream) {
                    if (o instanceof Uri) uriSet.add((Uri) o);
                    else if (o instanceof String) {
                        Uri u = Uri.parse(((String) o).trim());
                        if (u != null) uriSet.add(u);
                    }
                }
            }
        } catch (Exception ignored) {
        }
        ClipData clip = it.getClipData();
        if (clip != null) {
            for (int i = 0; i < clip.getItemCount(); i++) {
                Uri u = clip.getItemAt(i).getUri();
                if (u != null) uriSet.add(u);
            }
        }

        boolean textType = type.startsWith("text/");
        if (!uriSet.isEmpty() && (!textType || Intent.ACTION_SEND_MULTIPLE.equals(action))) {
            for (Uri u : uriSet) addFileItem(u, type);
            return;
        }

        String text = it.getStringExtra(Intent.EXTRA_TEXT);
        if (TextUtils.isEmpty(text) && clip != null && clip.getItemCount() > 0) {
            CharSequence cs = clip.getItemAt(0).coerceToText(this);
            if (cs != null) text = cs.toString();
        }
        text = text == null ? "" : text.trim();
        if (!text.isEmpty()) {
            String url = extractFirstUrl(text);
            if (url != null) {
                String title = it.getStringExtra(Intent.EXTRA_SUBJECT);
                if (TextUtils.isEmpty(title)) title = "分享的链接";
                items.add(new TransferSender.Item("link", null, title.trim(), url, "text/uri-list"));
            } else {
                items.add(new TransferSender.Item("text", null, "分享的文字", text, "text/plain"));
            }
            return;
        }
        if (!uriSet.isEmpty()) {
            for (Uri u : uriSet) addFileItem(u, type);
        }
    }

    private void addFileItem(Uri u, String intentType) {
        String mime = "";
        try {
            mime = getContentResolver().getType(u);
        } catch (Exception ignored) {
        }
        if (TextUtils.isEmpty(mime)) mime = intentType == null ? "" : intentType;
        String name = displayName(u);
        items.add(new TransferSender.Item("file", u, name, "", mime));
    }

    private String displayName(Uri uri) {
        ContentResolver cr = getContentResolver();
        Cursor c = null;
        try {
            c = cr.query(uri, new String[]{OpenableColumns.DISPLAY_NAME}, null, null, null);
            if (c != null && c.moveToFirst()) {
                int idx = c.getColumnIndex(OpenableColumns.DISPLAY_NAME);
                if (idx >= 0 && !c.isNull(idx)) {
                    String n = c.getString(idx);
                    if (!TextUtils.isEmpty(n)) return n;
                }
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
        String last = uri.getLastPathSegment();
        if (TextUtils.isEmpty(last)) return "分享文件";
        int slash = last.lastIndexOf('/');
        return slash >= 0 ? last.substring(slash + 1) : last;
    }

    private String extractFirstUrl(String text) {
        Matcher m = URL_PATTERN.matcher(text);
        if (!m.find()) return null;
        String u = m.group();
        while (u.length() > 0 && ".,;:!?)]}，。；：！？）】」』".indexOf(u.charAt(u.length() - 1)) >= 0) {
            u = u.substring(0, u.length() - 1);
        }
        if (u.toLowerCase().startsWith("www.")) u = "https://" + u;
        return u.isEmpty() ? null : u;
    }

    private void loadPcs() {
        SharedPreferences sp = getSharedPreferences(PAIR_PREFS, MODE_PRIVATE);
        Map<String, ?> all = sp.getAll();
        for (Map.Entry<String, ?> e : all.entrySet()) {
            String k = e.getKey();
            if (k == null || !k.startsWith("token_")) continue;
            Object v = e.getValue();
            if (!(v instanceof String)) continue;
            String tok = ((String) v).trim();
            if (tok.isEmpty()) continue;
            String addr = k.substring("token_".length());
            int idx = addr.lastIndexOf(':');
            if (idx <= 0 || idx >= addr.length() - 1) continue;
            String h = addr.substring(0, idx);
            int p;
            try {
                p = Integer.parseInt(addr.substring(idx + 1));
            } catch (Exception ex) {
                continue;
            }
            String name = sp.getString("name_" + addr, "");
            if (TextUtils.isEmpty(name)) name = sp.getString("name_" + h + ":" + p, "");
            if (TextUtils.isEmpty(name)) name = h;
            boolean dup = false;
            for (PairedPc old : pcs) {
                if (old.host.equals(h) && old.port == p) {
                    dup = true;
                    break;
                }
            }
            if (!dup) pcs.add(new PairedPc(h, p, name.trim(), tok));
        }
    }
}
