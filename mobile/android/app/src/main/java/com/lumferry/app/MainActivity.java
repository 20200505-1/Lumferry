package com.lumferry.app;

import android.Manifest;
import android.app.Activity;
import android.app.AlertDialog;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.content.ActivityNotFoundException;
import android.content.BroadcastReceiver;
import android.content.ClipData;
import android.content.ClipboardManager;
import android.content.ComponentName;
import android.content.Context;
import android.content.Intent;
import android.content.IntentFilter;
import android.content.SharedPreferences;
import android.content.pm.PackageManager;
import android.content.pm.ResolveInfo;
import android.database.Cursor;
import android.graphics.Color;
import android.graphics.Typeface;
import android.graphics.drawable.ColorDrawable;
import android.graphics.drawable.GradientDrawable;
import android.media.projection.MediaProjectionManager;
import android.net.Uri;
import android.os.Build;
import android.os.Bundle;
import android.os.Environment;
import android.os.Handler;
import android.os.Looper;
import android.os.ParcelFileDescriptor;
import android.provider.DocumentsContract;
import android.provider.MediaStore;
import android.provider.OpenableColumns;
import android.provider.Settings;
import android.content.res.ColorStateList;
import android.text.Editable;
import android.text.InputFilter;
import android.text.InputType;
import android.text.TextUtils;
import android.text.TextWatcher;
import android.view.Gravity;
import android.view.KeyEvent;
import android.view.MotionEvent;
import android.view.View;
import android.view.ViewGroup;
import android.view.Window;
import android.view.WindowManager;
import android.view.animation.DecelerateInterpolator;
import android.view.animation.OvershootInterpolator;
import android.widget.Button;
import android.widget.EditText;
import android.widget.FrameLayout;
import android.widget.LinearLayout;
import android.widget.ProgressBar;
import android.widget.TextView;
import android.widget.Toast;

import org.json.JSONArray;
import org.json.JSONObject;

import java.io.File;
import java.io.OutputStream;
import java.net.DatagramPacket;
import java.net.DatagramSocket;
import java.net.HttpURLConnection;
import java.net.InetSocketAddress;
import java.net.URL;
import java.text.SimpleDateFormat;
import java.util.ArrayList;
import java.util.Collections;
import java.util.Date;
import java.util.HashMap;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

/** 光埠快传 Android 客户端：极光妙传式「发送 / 接收」工作台 + 光埠快传多屏协同。 */
public class MainActivity extends Activity {
    private static final int REQ_PROJECTION = 5001;
    private static final int REQ_NOTIFICATIONS = 5002;
    private static final int REQ_PICK_FILES = 5003;
    private static final int REQ_NEARBY_PERMS = 5004;
    private static final String PAIR_PREFS = "lumferry_pair";
    private static final String FILE_PREFS = "lumferry_files";
    private static final int INVITE_PORT = 53321;
    private static final Pattern URL_PATTERN = Pattern.compile("(?i)(?:https?://|www\\.)[^\\s<>\"'，。；！？、）】》」』]+");

    private static final String TAB_SEND = "send";
    private static final String TAB_RECEIVE = "receive";
    private static final String TAB_COLLAB = "collab";

    private TextView tvStatus;
    private TextView tvDeviceName;
    private TextView tvLog;
    private TextView tvLogToggle;
    private LinearLayout llNotifyBanner;
    private TextView btnEnableNotify;
    private boolean notifyGuideShown = false;
    private TextView btnDiscover;
    private TextView btnControl;
    private TextView btnToggle;
    private TextView tabSend;
    private TextView tabReceive;
    private TextView tabCollab;
    private View tabBar;
    private View tabIndicator;
    private boolean tabInited = false;
    private View pageSend;
    private View pageReceive;
    private View pageCollab;
    private LinearLayout llPaired;
    private LinearLayout llDevices;
    private LinearLayout llLinks;
    private EditText etManual;
    private EditText etLink;
    private TextView tvLinkHint;
    private TextView tvLinkInboxSummary;

    private TextView tvPendingSummary;
    private TextView tvPendingEmpty;
    private LinearLayout llPending;
    private TextView btnAddFile;
    private TextView btnClearPending;
    private TextView btnPasteClipboard;
    private TextView btnSendLink;
    private LinearLayout llSendProgress;
    private TextView tvSendProgress;
    private ProgressBar progressSend;
    private RadarView radarSend;
    private LinearLayout llReceiveDevices;
    private TextView tvNearbyCount;
    private TextView tvNearbyPrivacy;
    private Handler nearbyUiHandler;
    private Runnable nearbyUiTicker;
    private TextView tvReceiveDevicesCount;
    private TextView tvTransferHint;
    private TextView tvReceivedSummary;
    private TextView tvReceivedEmpty;
    private TextView btnClearReceived;
    private LinearLayout llReceived;

    private boolean logExpanded = false;
    private String activeTab = TAB_SEND;

    private String host;
    private int port = Discovery.DEFAULT_PORT;
    private boolean connected;
    private boolean authed;
    private boolean serviceActive;
    /** 用户手动断开过的已配对电脑（host:port）；仍保留在附近扫描中，但圆球变淡并显示「已断开 · 点一下重新连接」，再次发起连接时清除。 */
    private final java.util.Set<String> disconnectedAddrs = new java.util.HashSet<>();

    private static String addrKey(String h, int p) {
        return (h == null ? "" : h.trim()) + ":" + p;
    }

    private boolean isDisconnectedAddr(String h, int p) {
        return h != null && !h.isEmpty() && disconnectedAddrs.contains(addrKey(h, p));
    }
    private AlertDialog pairDialog;
    // 电脑直发文件：先弹「接收 / 忽略」确认框，点接收后再显示进度、速度、剩余时间的进度弹窗
    private AlertDialog fileAskDialog;
    private AlertDialog fileRecvDialog;
    private AlertDialog peerAskDialog;
    private final Map<String, String> peerNames = new HashMap<>();
    private final java.util.Set<Integer> peerRecvStartedIds = new java.util.HashSet<>();
    private PeerNet.Listener peerListener;
    private TextView fileRecvTitle;
    private TextView fileRecvSub;
    private TextView fileRecvStats;
    private ProgressBar fileRecvBar;
    private TextView fileRecvAction;
    private boolean recvBatchActive;
    private boolean recvBatchEnded;
    private int recvBatchExpectedCount;
    private long recvBatchTotalBytes;
    private int recvBatchDoneCount;
    private long recvBatchDoneBytes;
    private int recvActiveFileId = -1;
    private String recvActiveName = "";
    private long recvActiveDone;
    private long recvStartedAt;
    private long recvLastAt;
    private long recvLastBytes;
    private double recvBps;
    private final StringBuilder logBuf = new StringBuilder();
    private DatagramSocket inviteSocket;
    private volatile boolean inviteRunning;
    private String lastInviteKey = "";
    private long lastInviteAt = 0;
    private boolean uiResumed = false;
    private String pendingOfferIntentJson = null;
    private boolean pendingOfferAcceptNow = false;

    private BroadcastReceiver stateReceiver;
    private BroadcastReceiver linkReceiver;
    private BroadcastReceiver pairReceiver;
    private BroadcastReceiver transferReceiver;
    private BroadcastReceiver controlReceiver;

    private RadarView radar;
    private LinearLayout llTransfers;
    private final Map<String, Discovery.Device> nearDevices = new LinkedHashMap<>();
    private final Map<String, Discovery.Device> scannedDevices = new LinkedHashMap<>();
    private final Map<Integer, TransferCard> transferCards = new HashMap<>();
    private final Map<Integer, Long> transferTotals = new HashMap<>();
    private long lastControlToastAt;
    private long lastAutoScanAt;

    private final List<PendingItem> pendingItems = new ArrayList<>();
    private final List<ReceivedFile> receivedFiles = new ArrayList<>();
    private boolean sendingPending = false;
    private boolean autoSendAfterPair = false;

    private static final class PendingItem {
        String kind; // file | link | text
        String uri;
        String name;
        String content;
        long size;

        PendingItem(String kind, String uri, String name, String content, long size) {
            this.kind = kind;
            this.uri = uri == null ? "" : uri;
            this.name = name == null ? "" : name;
            this.content = content == null ? "" : content;
            this.size = size;
        }
    }

    private static final class ReceivedFile {
        String name;
        String location;
        String uri;
        long size;
        long time;

        ReceivedFile(String name, String location, String uri, long size, long time) {
            this.name = name == null ? "文件" : name;
            this.location = location == null ? "" : location;
            this.uri = uri == null ? "" : uri;
            this.size = size;
            this.time = time;
        }
    }

    private static final class DeviceTile {
        String id;
        String name;
        String sub;
        String host;
        int port;
        boolean paired;
        boolean live;
        boolean disconnected;
        String via;
        String kind = "pc";   // pc / phone / tablet / device
        boolean peer;         // true: 附近另一台手机/平板，仅做匿名发现展示
        String tag = "";
    }

    private static final class TransferCard {
        LinearLayout card;
        TextView title;
        TextView sub;
        ProgressBar bar;
        long lastAt;
        long lastDone;
        double bps;
    }

    @Override
    protected void onCreate(Bundle savedInstanceState) {
        super.onCreate(savedInstanceState);
        setContentView(R.layout.activity_main);
        nearbyUiHandler = new Handler(Looper.getMainLooper());

        bindViews();
        loadReceivedFiles();

        tabSend.setOnClickListener(v -> switchTab(TAB_SEND));
        tabReceive.setOnClickListener(v -> switchTab(TAB_RECEIVE));
        tabCollab.setOnClickListener(v -> switchTab(TAB_COLLAB));
        View.OnTouchListener tabPress = (v, ev) -> {
            int action = ev.getActionMasked();
            if (action == MotionEvent.ACTION_DOWN) {
                v.animate().cancel();
                v.animate().scaleX(0.94f).scaleY(0.94f).setDuration(80).start();
            } else if (action == MotionEvent.ACTION_UP || action == MotionEvent.ACTION_CANCEL) {
                v.animate().cancel();
                v.animate().scaleX(1f).scaleY(1f).setDuration(150)
                        .setInterpolator(new DecelerateInterpolator(1.6f)).start();
            }
            return false;
        };
        tabSend.setOnTouchListener(tabPress);
        tabReceive.setOnTouchListener(tabPress);
        tabCollab.setOnTouchListener(tabPress);

        tvDeviceName.setOnClickListener(v -> showRenameDialog());
        if (tvNearbyPrivacy != null) tvNearbyPrivacy.setOnClickListener(v -> showNearbyPrivacyDialog());
        if (btnEnableNotify != null) btnEnableNotify.setOnClickListener(v -> askNotificationPermissionNow());
        refreshDeviceName();
        if (tvLogToggle != null) tvLogToggle.setOnClickListener(v -> toggleLog());
        btnAddFile.setOnClickListener(v -> pickFilesToSend());
        btnPasteClipboard.setOnClickListener(v -> pasteClipboardToPending());
        btnSendLink.setOnClickListener(v -> addLinkFromInput());
        btnClearPending.setOnClickListener(v -> clearPending());
        btnClearReceived.setOnClickListener(v -> clearReceivedFiles());

        etLink.setOnEditorActionListener((v, actionId, event) -> {
            addLinkFromInput();
            return true;
        });

        radar.setListener(new RadarView.Listener() {
            @Override
            public void onOrbConnect(RadarView.Orb orb) {
                onCollabRadarTap(orb);
            }

            @Override
            public void onOrbDragConnect(RadarView.Orb orb) {
                onCollabRadarDrag(orb);
            }
        });

        if (radarSend != null) {
            radarSend.setListener(new RadarView.Listener() {
                @Override
                public void onOrbConnect(RadarView.Orb orb) {
                    onSendRadarTap(orb);
                }

                @Override
                public void onOrbDragConnect(RadarView.Orb orb) {
                    onSendRadarDrag(orb);
                }
            });
        }

        Presence.setListener(new Presence.Listener() {
            @Override
            public void onPcSeen(Discovery.Device dev) {
                if (dev == null) return;
                runOnUiThread(() -> {
                    nearDevices.put(dev.key(), dev);
                    refreshDevices();
                    refreshNearbyPrivacyCard();
                });
            }

            @Override
            public void onDeviceGone(String key) {
                if (key == null) return;
                runOnUiThread(() -> {
                    nearDevices.remove(key);
                    refreshDevices();
                    refreshNearbyPrivacyCard();
                });
            }
        });

        btnDiscover.setOnClickListener(v -> doDiscover());
        btnControl.setOnClickListener(v -> openAccessibilitySettings());
        btnToggle.setOnClickListener(v -> onToggleClick());
        findViewById(R.id.btnManual).setOnClickListener(v -> {
            String s = etManual.getText().toString().trim();
            if (s.isEmpty()) {
                toast("请输入电脑 IP，例如 192.168.3.39:53319");
                return;
            }
            int p = Discovery.DEFAULT_PORT;
            String h = s;
            int idx = s.lastIndexOf(':');
            if (idx > 0) {
                h = s.substring(0, idx).trim();
                try {
                    p = Integer.parseInt(s.substring(idx + 1).trim());
                } catch (Exception ignored) {
                    p = Discovery.DEFAULT_PORT;
                }
            }
            selectDevice(h, p, "手动地址 " + h + ":" + p);
            switchTab(TAB_COLLAB);
        });

        registerReceivers();
        handleShareIntent(getIntent());
        handleFileOfferIntent(getIntent());
        startInviteListener();
        boolean notifRequested = requestNotificationPermission();
        if (!notifRequested) maybeRequestNearbyPermissions();

        refreshToggle();
        refreshControlButton();
        switchTab(TAB_SEND);
        renderPending();
        renderReceivedFiles();
        renderLinksSummary();
        refreshDevices();
    }

    private void bindViews() {
        tvStatus = findViewById(R.id.tvStatus);
        tvDeviceName = findViewById(R.id.tvDeviceName);
        tvLog = findViewById(R.id.tvLog);
        tvLogToggle = findViewById(R.id.tvLogToggle);
        llNotifyBanner = findViewById(R.id.llNotifyBanner);
        btnEnableNotify = findViewById(R.id.btnEnableNotify);
        btnDiscover = findViewById(R.id.btnDiscover);
        btnControl = findViewById(R.id.btnControl);
        btnToggle = findViewById(R.id.btnToggle);
        llPaired = findViewById(R.id.llPaired);
        llDevices = findViewById(R.id.llDevices);
        llLinks = findViewById(R.id.llLinks);
        etManual = findViewById(R.id.etManual);
        etLink = findViewById(R.id.etLink);
        tvLinkHint = findViewById(R.id.tvLinkHint);
        tvLinkInboxSummary = findViewById(R.id.tvLinkInboxSummary);
        radar = findViewById(R.id.radarView);
        llTransfers = findViewById(R.id.llTransfers);
        tvTransferHint = findViewById(R.id.tvTransferHint);

        tabSend = findViewById(R.id.tabSend);
        tabReceive = findViewById(R.id.tabReceive);
        tabCollab = findViewById(R.id.tabCollab);
        tabBar = findViewById(R.id.tabBar);
        tabIndicator = findViewById(R.id.tabIndicator);
        tabBar.post(this::updateTabIndicator);
        pageSend = findViewById(R.id.pageSend);
        pageReceive = findViewById(R.id.pageReceive);
        pageCollab = findViewById(R.id.pageCollab);

        tvPendingSummary = findViewById(R.id.tvPendingSummary);
        tvPendingEmpty = findViewById(R.id.tvPendingEmpty);
        llPending = findViewById(R.id.llPending);
        btnAddFile = findViewById(R.id.btnAddFile);
        btnClearPending = findViewById(R.id.btnClearPending);
        btnPasteClipboard = findViewById(R.id.btnPasteClipboard);
        btnSendLink = findViewById(R.id.btnSendLink);
        llSendProgress = findViewById(R.id.llSendProgress);
        tvSendProgress = findViewById(R.id.tvSendProgress);
        progressSend = findViewById(R.id.progressSend);
        radarSend = findViewById(R.id.radarSend);
        llReceiveDevices = findViewById(R.id.llReceiveDevices);
        tvNearbyCount = findViewById(R.id.tvNearbyCount);
        tvNearbyPrivacy = findViewById(R.id.tvNearbyPrivacy);
        tvReceiveDevicesCount = findViewById(R.id.tvReceiveDevicesCount);
        tvReceivedSummary = findViewById(R.id.tvReceivedSummary);
        tvReceivedEmpty = findViewById(R.id.tvReceivedEmpty);
        btnClearReceived = findViewById(R.id.btnClearReceived);
        llReceived = findViewById(R.id.llReceived);
    }

    private void registerReceivers() {
        stateReceiver = new BroadcastReceiver() {
            @Override
            public void onReceive(Context context, Intent intent) {
                boolean conn = intent.getBooleanExtra(CollabService.EXTRA_CONNECTED, false);
                boolean auth = intent.getBooleanExtra(CollabService.EXTRA_AUTHED, false);
                boolean act = intent.getBooleanExtra(CollabService.EXTRA_ACTIVE, false);
                String status = intent.getStringExtra(CollabService.EXTRA_STATUS);
                boolean wasAuthed = authed;
                connected = conn;
                authed = auth;
                serviceActive = act;
                if (status != null) {
                    String shown = status;
                    if (!act && !TextUtils.isEmpty(host) && disconnectedAddrs.contains(addrKey(host, port))
                            && (status.contains("停止") || status.contains("断开"))) {
                        shown = "已断开协同 · 仍可被附近扫描到，点圆球可重新连接";
                    }
                    tvStatus.setText("状态：" + shown);
                    appendLog(status);
                    if (status.contains("配对成功") || status.contains("已记住这台电脑")) {
                        renderPairedDevices();
                    }
                    refreshToggle();
                    refreshControlButton();
                    refreshDevices();
                    renderPairedDevices();
                    if (authed && !wasAuthed) {
                        renderPairedDevices();
                        if (radar != null) radar.celebrate();
                        if (!pendingItems.isEmpty() && autoSendAfterPair) {
                            autoSendAfterPair = false;
                            DeviceTile t = findTile(host, port);
                            if (t != null) sendPendingTo(t);
                        } else {
                            autoSendAfterPair = false;
                        }
                    }
                }
            }
        };
        registerLocalReceiver(stateReceiver, new IntentFilter(CollabService.ACTION_STATE));

        linkReceiver = new BroadcastReceiver() {
            @Override
            public void onReceive(Context context, Intent intent) {
                String dir = intent.getStringExtra(CollabService.EXTRA_LINK_DIR);
                String url = intent.getStringExtra(CollabService.EXTRA_LINK_URL);
                String title = intent.getStringExtra(CollabService.EXTRA_LINK_TITLE);
                String from = intent.getStringExtra(CollabService.EXTRA_LINK_FROM);
                if ("log".equals(dir)) {
                    appendLog(from);
                    return;
                }
                if (url == null || url.trim().isEmpty()) return;
                addLinkItem(url, title == null ? "" : title, from == null ? "电脑" : from, "in".equals(dir));
                if ("in".equals(dir)) {
                    appendLog("收到 " + (from == null ? "电脑" : from) + " 发来的链接");
                    toast("收到电脑发来的链接");
                } else {
                    appendLog("链接已发送到电脑");
                }
            }
        };
        registerLocalReceiver(linkReceiver, new IntentFilter(CollabService.ACTION_LINK));

        pairReceiver = new BroadcastReceiver() {
            @Override
            public void onReceive(Context context, Intent intent) {
                String action = intent.getAction();
                if (CollabService.ACTION_PAIR_REQUEST.equals(action)) {
                    showPairDialog(intent.getStringExtra(CollabService.EXTRA_PAIR_RID),
                            intent.getStringExtra(CollabService.EXTRA_PAIR_MSG),
                            intent.getStringExtra(CollabService.EXTRA_PAIR_ERROR));
                } else if (CollabService.ACTION_PAIR_CANCEL.equals(action)) {
                    dismissPairDialog();
                }
            }
        };
        IntentFilter pairFilter = new IntentFilter();
        pairFilter.addAction(CollabService.ACTION_PAIR_REQUEST);
        pairFilter.addAction(CollabService.ACTION_PAIR_CANCEL);
        registerLocalReceiver(pairReceiver, pairFilter);

        transferReceiver = new BroadcastReceiver() {
            @Override
            public void onReceive(Context context, Intent intent) {
                int id = intent.getIntExtra(CollabService.EXTRA_TRANSFER_ID, 0);
                String name = intent.getStringExtra(CollabService.EXTRA_TRANSFER_NAME);
                String dir = intent.getStringExtra(CollabService.EXTRA_TRANSFER_DIR);
                String state = intent.getStringExtra(CollabService.EXTRA_TRANSFER_STATE);
                long done = intent.getLongExtra(CollabService.EXTRA_TRANSFER_DONE, 0);
                long total = intent.getLongExtra(CollabService.EXTRA_TRANSFER_TOTAL, 0);
                String location = intent.getStringExtra(CollabService.EXTRA_TRANSFER_LOCATION);
                String error = intent.getStringExtra(CollabService.EXTRA_TRANSFER_ERROR);
                String uri = intent.getStringExtra(CollabService.EXTRA_TRANSFER_URI);
                onTransferEvent(id, name == null ? "文件" : name, dir == null ? "in" : dir,
                        state == null ? "progress" : state, done, total,
                        location == null ? "" : location, error == null ? "" : error,
                        uri == null ? "" : uri);
            }
        };
        registerLocalReceiver(transferReceiver, new IntentFilter(CollabService.ACTION_TRANSFER));

        controlReceiver = new BroadcastReceiver() {
            @Override
            public void onReceive(Context context, Intent intent) {
                boolean ready = intent.getBooleanExtra(CollabService.EXTRA_CONTROL_READY, false);
                String hint = intent.getStringExtra(CollabService.EXTRA_CONTROL_HINT);
                if (!ready && !TextUtils.isEmpty(hint)) {
                    long now = System.currentTimeMillis();
                    if (now - lastControlToastAt > 2500) {
                        lastControlToastAt = now;
                        toast(hint);
                    }
                    appendLog("电脑控制未就绪：" + hint);
                } else if (ready) {
                    appendLog("电脑远程控制已就绪");
                }
                refreshControlButton();
            }
        };
        registerLocalReceiver(controlReceiver, new IntentFilter(CollabService.ACTION_CONTROL));
    }

    private void registerLocalReceiver(BroadcastReceiver r, IntentFilter f) {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            registerReceiver(r, f, Context.RECEIVER_NOT_EXPORTED);
        } else {
            registerReceiver(r, f);
        }
    }

    /* ==================== 标签页 ==================== */

    private int tabIndex(String tab) {
        if (TAB_RECEIVE.equals(tab)) return 1;
        if (TAB_COLLAB.equals(tab)) return 2;
        return 0;
    }

    private void switchTab(String tab) {
        if (tab == null || tab.isEmpty()) tab = TAB_SEND;
        String oldTab = activeTab;
        boolean changed = tabInited && !tab.equals(oldTab);
        int oldIdx = tabIndex(oldTab);
        int newIdx = tabIndex(tab);
        activeTab = tab;
        View inPage = TAB_SEND.equals(tab) ? pageSend : (TAB_RECEIVE.equals(tab) ? pageReceive : pageCollab);
        for (View p : new View[]{pageSend, pageReceive, pageCollab}) {
            if (p == null) continue;
            p.animate().cancel();
            p.setAlpha(1f);
            p.setTranslationX(0f);
            p.setVisibility(p == inPage ? View.VISIBLE : View.GONE);
        }
        if (changed && inPage != null) {
            // 新页面按左右方向轻滑入并淡入，旧页面立即隐藏；快速连点时先取消上一个动画再重新开始。
            inPage.setAlpha(0f);
            inPage.setTranslationX((newIdx > oldIdx ? 1f : -1f) * dp(26));
            inPage.animate().alpha(1f).translationX(0f)
                    .setDuration(230)
                    .setInterpolator(new DecelerateInterpolator(1.7f))
                    .start();
        }
        styleTab(tabSend, TAB_SEND.equals(tab), changed);
        styleTab(tabReceive, TAB_RECEIVE.equals(tab), changed);
        styleTab(tabCollab, TAB_COLLAB.equals(tab), changed);
        updateTabIndicator();
        tabInited = true;
        if (TAB_SEND.equals(tab)) renderPending();
        if (TAB_RECEIVE.equals(tab)) renderReceivedFiles();
        if (TAB_COLLAB.equals(tab)) {
            refreshDevices();
            renderPairedDevices();
        }
    }

    private void styleTab(TextView tv, boolean selected, boolean animate) {
        if (tv == null) return;
        tv.setTextColor(Color.parseColor(selected ? "#FFFFFF" : "#5E7696"));
        tv.setTypeface(selected ? Typeface.DEFAULT_BOLD : Typeface.DEFAULT, selected ? Typeface.BOLD : Typeface.NORMAL);
        if (selected && animate) {
            // 选中标签轻微回弹，未选中的恢复原始大小。
            tv.animate().cancel();
            tv.setScaleX(0.92f);
            tv.setScaleY(0.92f);
            tv.animate().scaleX(1f).scaleY(1f).setDuration(240)
                    .setInterpolator(new OvershootInterpolator(1.5f)).start();
        } else if (!selected) {
            tv.animate().cancel();
            tv.setScaleX(1f);
            tv.setScaleY(1f);
        }
    }

    /** 把胶囊指示器移到当前标签下方；切换时滑动过去，首次布局直接定位。 */
    private void updateTabIndicator() {
        if (tabBar == null || tabIndicator == null) return;
        int idx = tabIndex(activeTab);
        tabBar.post(() -> {
            if (tabBar == null || tabIndicator == null) return;
            int inner = tabBar.getWidth() - tabBar.getPaddingLeft() - tabBar.getPaddingRight();
            if (inner <= 0) return;
            int w = inner / 3;
            ViewGroup.LayoutParams raw = tabIndicator.getLayoutParams();
            if (raw != null && raw.width != w) {
                raw.width = w;
                tabIndicator.setLayoutParams(raw);
            }
            float target = idx * w;
            tabIndicator.animate().cancel();
            if (tabInited) {
                tabIndicator.animate().translationX(target)
                        .setDuration(260)
                        .setInterpolator(new DecelerateInterpolator(1.8f))
                        .start();
            } else {
                tabIndicator.setTranslationX(target);
            }
        });
    }

    /* ==================== 分享入口与剪贴板 ==================== */

    private static String extractFirstUrl(String text) {
        if (text == null) return "";
        Matcher m = URL_PATTERN.matcher(text);
        if (m.find()) {
            String u = m.group();
            while (u.endsWith(".") || u.endsWith(",") || u.endsWith(")") || u.endsWith("。")
                    || u.endsWith("，") || u.endsWith("；") || u.endsWith("！") || u.endsWith("？")) {
                u = u.substring(0, u.length() - 1);
            }
            if (u.toLowerCase().startsWith("www.")) u = "https://" + u;
            return u;
        }
        return text.trim();
    }

    private static boolean looksLikeUrl(String text) {
        if (text == null) return false;
        String t = text.trim().toLowerCase();
        return t.startsWith("http://") || t.startsWith("https://") || t.startsWith("www.");
    }

    private void handleShareIntent(Intent intent) {
        if (intent == null) return;
        if (Intent.ACTION_SEND.equals(intent.getAction())) {
            String text = intent.getStringExtra(Intent.EXTRA_TEXT);
            if (!TextUtils.isEmpty(text)) {
                addPendingText(text, "分享的链接");
                switchTab(TAB_SEND);
                toast("已加入发送台，点击电脑图标即可发送");
                appendLog("已读取其他应用分享的内容");
            }
            return;
        }
        if (Intent.ACTION_SEND_MULTIPLE.equals(intent.getAction())) {
            ArrayList<Uri> uris = intent.getParcelableArrayListExtra(Intent.EXTRA_STREAM);
            if (uris != null && !uris.isEmpty()) {
                int n = 0;
                for (Uri u : uris) {
                    if (u != null && addPendingUri(u)) n++;
                }
                if (n > 0) {
                    switchTab(TAB_SEND);
                    toast("已加入 " + n + " 个文件到发送台");
                }
            }
        }
    }

    private void pasteClipboardToPending() {
        try {
            ClipboardManager cm = (ClipboardManager) getSystemService(Context.CLIPBOARD_SERVICE);
            if (cm == null || !cm.hasPrimaryClip()) {
                toast("剪贴板是空的");
                return;
            }
            ClipData clip = cm.getPrimaryClip();
            if (clip == null || clip.getItemCount() == 0) {
                toast("剪贴板是空的");
                return;
            }
            CharSequence cs = clip.getItemAt(0).coerceToText(this);
            String text = cs == null ? "" : cs.toString().trim();
            if (text.isEmpty()) {
                toast("剪贴板是空的");
                return;
            }
            addPendingText(text, looksLikeUrl(text) || URL_PATTERN.matcher(text).find() ? "剪贴板链接" : "剪贴板文字");
            switchTab(TAB_SEND);
            toast("已读取剪贴板并加入发送台");
        } catch (Exception e) {
            toast("读取剪贴板失败：" + e.getMessage());
        }
    }

    private void addLinkFromInput() {
        String text = etLink == null ? "" : etLink.getText().toString().trim();
        if (text.isEmpty()) {
            toast("请先粘贴链接或文字");
            return;
        }
        addPendingText(text, "链接 / 文字");
        etLink.setText("");
        renderPending();
        toast("已加入发送台，点击电脑图标即可发送");
    }

    private void addPendingText(String raw, String fallbackName) {
        String text = raw == null ? "" : raw.trim();
        if (text.isEmpty()) return;
        boolean link = looksLikeUrl(text) || URL_PATTERN.matcher(text).find();
        String content = link ? extractFirstUrl(text) : text;
        String name = link ? prettyUrlName(content) : (text.length() > 28 ? text.substring(0, 28) + "…" : text);
        pendingItems.add(new PendingItem(link ? "link" : "text", "", name.isEmpty() ? fallbackName : name, content, 0));
        renderPending();
    }

    private String prettyUrlName(String url) {
        try {
            Uri u = Uri.parse(url);
            String h = u.getHost();
            if (h != null && !h.isEmpty()) return h.startsWith("www.") ? h.substring(4) : h;
        } catch (Exception ignored) {
        }
        return "网页链接";
    }

    private boolean addPendingUri(Uri uri) {
        if (uri == null) return false;
        String name = "文件";
        long size = 0;
        Cursor c = null;
        try {
            c = getContentResolver().query(uri, new String[]{OpenableColumns.DISPLAY_NAME, OpenableColumns.SIZE}, null, null, null);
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
        if (TextUtils.isEmpty(name)) {
            String last = uri.getLastPathSegment();
            name = TextUtils.isEmpty(last) ? "文件" : last;
        }
        try {
            getContentResolver().takePersistableUriPermission(uri, Intent.FLAG_GRANT_READ_URI_PERMISSION);
        } catch (Exception ignored) {
        }
        pendingItems.add(new PendingItem("file", uri.toString(), name, "", size));
        return true;
    }

    /* ==================== 发送台 UI 与传输 ==================== */

    private void pickFilesToSend() {
        try {
            Intent i = new Intent(Intent.ACTION_OPEN_DOCUMENT);
            i.addCategory(Intent.CATEGORY_OPENABLE);
            i.setType("*/*");
            i.putExtra(Intent.EXTRA_ALLOW_MULTIPLE, true);
            i.addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION | Intent.FLAG_GRANT_PERSISTABLE_URI_PERMISSION);
            startActivityForResult(i, REQ_PICK_FILES);
        } catch (Exception e) {
            // 少数精简系统没有 DocumentsUI：退回旧式文件选择器；也失败时引导从其他应用分享到光埠快传。
            try {
                Intent i = new Intent(Intent.ACTION_GET_CONTENT);
                i.addCategory(Intent.CATEGORY_OPENABLE);
                i.setType("*/*");
                i.putExtra(Intent.EXTRA_ALLOW_MULTIPLE, true);
                startActivityForResult(Intent.createChooser(i, "选择要发送的文件"), REQ_PICK_FILES);
            } catch (Exception e2) {
                toast("系统没有可用的文件选择器，可在相册/文件管理里分享文件到「光埠快传」");
            }
        }
    }

    private void clearPending() {
        if (pendingItems.isEmpty()) {
            toast("发送台已经是空的");
            return;
        }
        pendingItems.clear();
        renderPending();
        toast("已清空发送台");
    }

    private void renderPending() {
        if (llPending == null) return;
        llPending.removeAllViews();
        int count = pendingItems.size();
        long total = 0;
        int fileCount = 0;
        for (PendingItem it : pendingItems) {
            if ("file".equals(it.kind)) {
                total += it.size;
                fileCount++;
            }
        }
        if (count == 0) {
            tvPendingSummary.setText("共 0 个，添加文件、链接或剪贴板内容");
        } else if (total > 0) {
            tvPendingSummary.setText("共 " + count + " 个（" + fileCount + " 个文件），总大小 " + fmtBytes(total));
        } else {
            tvPendingSummary.setText("共 " + count + " 个，点击下方电脑图标即可发送");
        }
        tvPendingEmpty.setVisibility(count == 0 ? View.VISIBLE : View.GONE);
        btnClearPending.setAlpha(count == 0 ? 0.45f : 1f);

        for (int i = 0; i < count; i++) {
            final int idx = i;
            PendingItem it = pendingItems.get(i);
            LinearLayout row = new LinearLayout(this);
            row.setOrientation(LinearLayout.HORIZONTAL);
            row.setGravity(Gravity.CENTER_VERTICAL);
            row.setPadding(dp(10), dp(10), dp(8), dp(10));
            GradientDrawable bg = new GradientDrawable();
            bg.setColor(Color.parseColor("#F4FAFF"));
            bg.setCornerRadius(dp(14));
            row.setBackground(bg);
            LinearLayout.LayoutParams lp = new LinearLayout.LayoutParams(
                    ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT);
            lp.topMargin = dp(8);
            row.setLayoutParams(lp);

            row.addView(makeBadge(badgeLabel(it), badgeColor(it), 38));

            LinearLayout info = new LinearLayout(this);
            info.setOrientation(LinearLayout.VERTICAL);
            LinearLayout.LayoutParams ilp = new LinearLayout.LayoutParams(0, ViewGroup.LayoutParams.WRAP_CONTENT, 1f);
            ilp.leftMargin = dp(10);
            info.setLayoutParams(ilp);
            TextView name = new TextView(this);
            name.setText(it.name);
            name.setTextColor(Color.parseColor("#0F2A4D"));
            name.setTextSize(13);
            name.setTypeface(Typeface.DEFAULT_BOLD);
            name.setSingleLine(true);
            name.setEllipsize(TextUtils.TruncateAt.MIDDLE);
            info.addView(name);
            TextView meta = new TextView(this);
            String sub;
            if ("file".equals(it.kind)) {
                sub = "文件" + (it.size > 0 ? " · " + fmtBytes(it.size) : "") + " · 端到端加密";
            } else if ("link".equals(it.kind)) {
                sub = "链接 · " + it.content;
            } else {
                sub = "文字 · 端到端加密发送";
            }
            meta.setText(sub);
            meta.setTextColor(Color.parseColor("#6B82A0"));
            meta.setTextSize(11);
            meta.setSingleLine(true);
            meta.setEllipsize(TextUtils.TruncateAt.MIDDLE);
            meta.setPadding(0, dp(2), 0, 0);
            info.addView(meta);
            row.addView(info);

            TextView remove = new TextView(this);
            remove.setText("×");
            remove.setTextSize(17);
            remove.setTextColor(Color.parseColor("#6B82A0"));
            remove.setGravity(Gravity.CENTER);
            remove.setBackgroundResource(R.drawable.bg_pill_soft);
            remove.setOnClickListener(v -> {
                if (idx >= 0 && idx < pendingItems.size()) {
                    pendingItems.remove(idx);
                    renderPending();
                }
            });
            row.addView(remove, new LinearLayout.LayoutParams(dp(30), dp(30)));
            llPending.addView(row);
        }
    }

    private String badgeLabel(PendingItem it) {
        if ("link".equals(it.kind)) return "链";
        if ("text".equals(it.kind)) return "文";
        String lower = it.name == null ? "" : it.name.toLowerCase(Locale.US);
        if (lower.matches(".*\\.(png|jpg|jpeg|webp|gif|bmp|heic|avif)$")) return "图";
        if (lower.matches(".*\\.(mp4|mov|mkv|avi|webm|3gp|m4v)$")) return "视";
        if (lower.matches(".*\\.(mp3|wav|flac|aac|ogg|m4a)$")) return "音";
        if (lower.matches(".*\\.(apk|zip|rar|7z|tar|gz)$")) return "包";
        return "件";
    }

    private int badgeColor(PendingItem it) {
        if ("link".equals(it.kind)) return Color.parseColor("#19B8A0");
        if ("text".equals(it.kind)) return Color.parseColor("#6B8AFD");
        String l = badgeLabel(it);
        if ("图".equals(l)) return Color.parseColor("#36B7F0");
        if ("视".equals(l)) return Color.parseColor("#7A8CF8");
        if ("音".equals(l)) return Color.parseColor("#F2A93B");
        if ("包".equals(l)) return Color.parseColor("#8B7CF6");
        return Color.parseColor("#2F7BFF");
    }

    private TextView makeBadge(String label, int color, int sizeDp) {
        TextView tv = new TextView(this);
        tv.setText(label);
        tv.setTextColor(Color.WHITE);
        tv.setTextSize(sizeDp >= 40 ? 13 : 12);
        tv.setTypeface(Typeface.DEFAULT_BOLD);
        tv.setGravity(Gravity.CENTER);
        GradientDrawable g = new GradientDrawable();
        g.setShape(GradientDrawable.OVAL);
        g.setColor(color);
        tv.setBackground(g);
        tv.setLayoutParams(new LinearLayout.LayoutParams(dp(sizeDp), dp(sizeDp)));
        return tv;
    }

    private void showSendProgress(String text, int pct, boolean error) {
        llSendProgress.setVisibility(View.VISIBLE);
        tvSendProgress.setText(text);
        if (error) tvSendProgress.setTextColor(Color.parseColor("#B42318"));
        else tvSendProgress.setTextColor(Color.parseColor("#1F5FBF"));
        progressSend.setProgress(Math.max(0, Math.min(100, pct)));
        progressSend.setProgressTintList(ColorStateList.valueOf(Color.parseColor(error ? "#E05656" : "#2F7BFF")));
    }

    private void hideSendProgressLater() {
        llSendProgress.postDelayed(() -> {
            if (!sendingPending) llSendProgress.setVisibility(View.GONE);
        }, 3200);
    }

    private void sendPendingTo(DeviceTile tile) {
        if (tile == null) return;
        if (pendingItems.isEmpty()) {
            toast("发送台是空的：先添加文件、链接或读取剪贴板");
            switchTab(TAB_SEND);
            return;
        }
        if (sendingPending) {
            toast("正在发送中，请稍候…");
            return;
        }
        SharedPreferences sp = getSharedPreferences(PAIR_PREFS, MODE_PRIVATE);
        String addr = tile.host + ":" + tile.port;
        String token = sp.getString("token_" + addr, "");
        String pcName = sp.getString("name_" + addr, "");
        if (TextUtils.isEmpty(pcName)) pcName = tile.name;
        if (TextUtils.isEmpty(token)) {
            if (serviceActive) {
                toast("正在协同中，请先停止当前协同后再配对发送");
                return;
            }
            pairThenSend(tile);
            return;
        }
        final String targetName = pcName;
        final List<PendingItem> snapshot = new ArrayList<>(pendingItems);
        final List<TransferSender.Item> items = new ArrayList<>();
        for (PendingItem it : snapshot) {
            if ("file".equals(it.kind)) {
                items.add(new TransferSender.Item("file", Uri.parse(it.uri), it.name, "", ""));
            } else if ("link".equals(it.kind)) {
                items.add(new TransferSender.Item("link", null, it.name, it.content, ""));
            } else {
                items.add(new TransferSender.Item("text", null, it.name, it.content, ""));
            }
        }
        sendingPending = true;
        showSendProgress("正在连接「" + targetName + "」…", 0, false);
        appendLog("发送台开始发送 " + items.size() + " 项到 " + targetName + "（" + addr + "）");
        new Thread(() -> {
            try {
                TransferSender sender = new TransferSender(this, tile.host, tile.port, targetName, token);
                sender.sendAll(items, (pct, msg) -> runOnUiThread(() -> {
                    if (!isFinishing()) showSendProgress(msg == null ? "正在发送…" : msg, pct, false);
                }));
                runOnUiThread(() -> onSendPendingSuccess(targetName, snapshot));
            } catch (Exception e) {
                String msg = e.getMessage() == null ? "发送失败" : e.getMessage();
                runOnUiThread(() -> onSendPendingFailed(targetName, msg));
            }
        }, "LumferryPendingSend").start();
    }

    private void onSendPendingSuccess(String targetName, List<PendingItem> sent) {
        sendingPending = false;
        for (PendingItem it : sent) pendingItems.remove(it);
        renderPending();
        showSendProgress("✓ 已发送到「" + targetName + "」· 端到端加密", 100, false);
        for (PendingItem it : sent) {
            if ("link".equals(it.kind)) addLinkItem(it.content, it.name, targetName, false);
        }
        toast("已发送到「" + targetName + "」· 端到端加密");
        appendLog("发送台已发送 " + sent.size() + " 项到 " + targetName);
        hideSendProgressLater();
    }

    private void onSendPendingFailed(String targetName, String error) {
        sendingPending = false;
        showSendProgress("发送失败：" + error, 0, true);
        toast("发送到「" + targetName + "」失败：" + error);
        appendLog("发送失败（" + targetName + "）：" + error);
    }

    /** 点一下附近的手机/平板头像：直接用端到端加密 TCP 通道发送发送台里的全部内容。 */
    private void sendPendingToPeer(DeviceTile tile) {
        if (tile == null) return;
        if (pendingItems.isEmpty()) {
            toast("发送台是空的：先添加文件、链接或读取剪贴板");
            switchTab(TAB_SEND);
            return;
        }
        if (TextUtils.isEmpty(tile.host) || "ble".equals(tile.via)) {
            toast("已通过蓝牙发现这台设备；请把两台设备连接到同一 Wi-Fi 后再直传");
            return;
        }
        if (sendingPending) {
            toast("正在发送中，请稍候…");
            return;
        }
        final String targetName = tile.name;
        final String targetHost = tile.host;
        final List<PendingItem> snapshot = new ArrayList<>(pendingItems);
        final List<PeerNet.SendItem> items = new ArrayList<>();
        for (PendingItem it : snapshot) {
            if ("file".equals(it.kind)) {
                items.add(new PeerNet.SendItem("file", it.uri, it.name, "", it.size));
            } else if ("link".equals(it.kind)) {
                items.add(new PeerNet.SendItem("link", "", it.name, it.content, 0));
            } else {
                items.add(new PeerNet.SendItem("text", "", it.name, it.content, 0));
            }
        }
        sendingPending = true;
        showSendProgress("正在连接「" + targetName + "」…", 0, false);
        appendLog("手机/平板直连发送 " + items.size() + " 项到「" + targetName + "」（" + targetHost + ":" + PeerNet.PORT + "，端到端加密）");
        new Thread(() -> {
            try {
                PeerNet.send(MainActivity.this, targetHost, targetName, items, (pct, msg) -> runOnUiThread(() -> {
                    if (!isFinishing()) showSendProgress(msg == null ? "正在发送…" : msg, pct, false);
                }));
                runOnUiThread(() -> {
                    onSendPendingSuccess(targetName, snapshot);
                    appendLog("手机/平板直连发送完成：" + targetName + " · 端到端加密");
                });
            } catch (Exception e) {
                String msg = e.getMessage() == null ? "发送失败" : e.getMessage();
                runOnUiThread(() -> onSendPendingFailed(targetName, msg));
            }
        }, "LumferryPeerSend").start();
    }

    private PeerNet.Listener ensurePeerListener() {
        if (peerListener != null) return peerListener;
        peerListener = new PeerNet.Listener() {
            @Override
            public void onPeerSeen(String ip, String name, String kind) {
                if (TextUtils.isEmpty(ip) || TextUtils.isEmpty(name)) return;
                String old = peerNames.get(ip);
                if (!name.equals(old)) {
                    peerNames.put(ip, name);
                    refreshDevices();
                }
            }

            @Override
            public void onPeerOffer(PeerNet.PeerOffer offer, PeerNet.PeerDecision decision) {
                if (offer == null || decision == null) return;
                if (isFinishing()) {
                    decision.decline();
                    return;
                }
                if (peerAskDialog != null && peerAskDialog.isShowing()) {
                    try { peerAskDialog.dismiss(); } catch (Exception ignored) {}
                }
                StringBuilder msg = new StringBuilder();
                msg.append(offer.summary());
                if (!TextUtils.isEmpty(offer.sas)) {
                    msg.append("\n端到端加密 · 校验码 ").append(offer.sas);
                }
                msg.append("\n\n接收后保存到「下载/Lumferry」");
                appendLog("附近设备「" + offer.senderName + "」请求发送 " + offer.items.size() + " 项内容（端到端加密）");
                peerAskDialog = new AlertDialog.Builder(MainActivity.this)
                        .setTitle("「" + offer.senderName + "」想发送")
                        .setMessage(msg.toString())
                        .setPositiveButton("接收", (d, w) -> decision.accept())
                        .setNegativeButton("忽略", (d, w) -> decision.decline())
                        .setOnCancelListener(d -> decision.decline())
                        .show();
            }

            @Override
            public void onPeerReceiveStart(String sender, int count, long bytes) {
                recvBatchActive = true;
                recvBatchEnded = false;
                recvBatchExpectedCount = Math.max(0, count);
                recvBatchTotalBytes = Math.max(0, bytes);
                recvBatchDoneCount = 0;
                recvBatchDoneBytes = 0;
                recvActiveFileId = -1;
                recvActiveName = "";
                recvActiveDone = 0;
                recvStartedAt = 0;
                recvLastAt = 0;
                recvLastBytes = 0;
                recvBps = 0;
                peerRecvStartedIds.clear();
                showRecvProgressDialog(sender);
                if (fileRecvTitle != null) fileRecvTitle.setText("正在接收「" + sender + "」…");
                if (fileRecvSub != null) fileRecvSub.setText("端到端加密通道已建立，正在接收附近设备发来的内容…");
                if (fileRecvStats != null) fileRecvStats.setText(count + " 项 · " + fmtBytes(bytes) + " · 正在等待传输");
                appendLog("正在接收附近设备「" + sender + "」的 " + count + " 项内容（端到端加密）");
            }

            @Override
            public void onPeerReceiveProgress(int id, String name, long done, long total) {
                if (!peerRecvStartedIds.contains(id)) {
                    peerRecvStartedIds.add(id);
                    onTransferEvent(id, name, "in", "begin", 0, total, null, null, null);
                }
                onTransferEvent(id, name, "in", "progress", done, total, null, null, null);
            }

            @Override
            public void onPeerReceiveDone(int id, String name, long size, String location, String uri) {
                onTransferEvent(id, name, "in", "done", size, size, location, null, uri);
            }

            @Override
            public void onPeerReceiveFailed(int id, String name, String error) {
                onTransferEvent(id, name, "in", "failed", 0, 0, null, error, null);
            }

            @Override
            public void onPeerBatchDone(String sender, int count, long bytes) {
                finishRecvDialogSuccess(count);
                toast("已收到「" + sender + "」发来的 " + count + " 项 · 端到端加密");
                appendLog("附近设备直连接收完成：" + sender + " · " + count + " 项 · " + fmtBytes(bytes));
            }

            @Override
            public void onPeerBatchFailed(String sender, String error) {
                finishRecvDialogError(error);
                appendLog("附近设备接收失败（" + sender + "）：" + error);
            }

            @Override
            public void onPeerText(String sender, String text) {
                try {
                    ClipboardManager cm = (ClipboardManager) getSystemService(Context.CLIPBOARD_SERVICE);
                    if (cm != null) cm.setPrimaryClip(ClipData.newPlainText("Lumferry", text == null ? "" : text));
                } catch (Exception ignored) {
                }
                toast("收到「" + sender + "」发来的文字，已复制到剪贴板");
                appendLog("收到附近设备「" + sender + "」发来的文字");
            }

            @Override
            public void onPeerLink(String sender, String url, String title) {
                addLinkItem(url, TextUtils.isEmpty(title) ? "分享的链接" : title, sender, true);
                toast("收到「" + sender + "」发来的链接");
            }
        };
        return peerListener;
    }

    private void pairThenSend(DeviceTile tile) {
        autoSendAfterPair = true;
        host = tile.host;
        port = tile.port;
        appendLog("首次向 " + tile.name + " 发送：先配对并建立加密连接");
        toast("首次发送需要先完成一次配对：正在连接「" + tile.name + "」");
        if (!ControlAccessibilityService.isEnabled()) {
            new AlertDialog.Builder(this)
                    .setTitle("配对「" + tile.name + "」")
                    .setMessage("首次向这台电脑发送内容需要完成一次 6 位码配对。开启「光埠快传 · 电脑远程控制」可同时允许电脑操作手机；不开也能继续配对与互传。")
                    .setPositiveButton("开启电脑控制", (d, w) -> openAccessibilitySettings())
                    .setNegativeButton("仅配对互传", (d, w) -> requestProjection())
                    .show();
            return;
        }
        requestProjection();
    }

    private DeviceTile findTile(String h, int p) {
        for (DeviceTile t : buildDeviceTiles()) {
            if (t.host != null && t.host.equals(h) && t.port == p) return t;
        }
        return null;
    }

    /* ==================== 收到的文件（持久记录、打开、打开所在位置） ==================== */

    private void loadReceivedFiles() {
        receivedFiles.clear();
        try {
            SharedPreferences sp = getSharedPreferences(FILE_PREFS, MODE_PRIVATE);
            String raw = sp.getString("history", "");
            if (TextUtils.isEmpty(raw)) return;
            JSONArray arr = new JSONArray(raw);
            int n = Math.min(arr.length(), 80);
            for (int i = 0; i < n; i++) {
                JSONObject o = arr.optJSONObject(i);
                if (o == null) continue;
                receivedFiles.add(new ReceivedFile(
                        o.optString("name", "文件"),
                        o.optString("location", ""),
                        o.optString("uri", ""),
                        o.optLong("size", 0),
                        o.optLong("time", 0)));
            }
        } catch (Exception ignored) {
        }
    }

    private void saveReceivedFiles() {
        try {
            JSONArray arr = new JSONArray();
            int n = Math.min(receivedFiles.size(), 80);
            for (int i = 0; i < n; i++) {
                ReceivedFile f = receivedFiles.get(i);
                JSONObject o = new JSONObject();
                o.put("name", f.name);
                o.put("location", f.location);
                o.put("uri", f.uri);
                o.put("size", f.size);
                o.put("time", f.time);
                arr.put(o);
            }
            getSharedPreferences(FILE_PREFS, MODE_PRIVATE).edit().putString("history", arr.toString()).apply();
        } catch (Exception ignored) {
        }
    }

    private void renderReceivedFiles() {
        if (llReceived == null) return;
        llReceived.removeAllViews();
        long total = 0;
        for (ReceivedFile f : receivedFiles) total += Math.max(0, f.size);
        if (receivedFiles.isEmpty()) {
            tvReceivedSummary.setText("共 0 个 · 保存在 下载/Lumferry");
        } else if (total > 0) {
            tvReceivedSummary.setText("共 " + receivedFiles.size() + " 个 · 总大小 " + fmtBytes(total));
        } else {
            tvReceivedSummary.setText("共 " + receivedFiles.size() + " 个 · 保存在 下载/Lumferry");
        }
        tvReceivedEmpty.setVisibility(receivedFiles.isEmpty() ? View.VISIBLE : View.GONE);
        btnClearReceived.setAlpha(receivedFiles.isEmpty() ? 0.45f : 1f);

        for (int i = 0; i < receivedFiles.size(); i++) {
            final ReceivedFile f = receivedFiles.get(i);
            LinearLayout row = new LinearLayout(this);
            row.setOrientation(LinearLayout.HORIZONTAL);
            row.setGravity(Gravity.CENTER_VERTICAL);
            row.setPadding(dp(10), dp(10), dp(8), dp(10));
            GradientDrawable bg = new GradientDrawable();
            bg.setColor(Color.parseColor("#F7FBFF"));
            bg.setCornerRadius(dp(14));
            bg.setStroke(dp(1), Color.parseColor("#E0EDFF"));
            row.setBackground(bg);
            LinearLayout.LayoutParams lp = new LinearLayout.LayoutParams(
                    ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT);
            lp.topMargin = dp(8);
            row.setLayoutParams(lp);

            ReceivedFile fake = f;
            String label = badgeLabel(new PendingItem("file", "", f.name, "", f.size));
            PendingItem tmp = new PendingItem("file", "", f.name, "", f.size);
            row.addView(makeBadge(label, badgeColor(tmp), 40));

            LinearLayout info = new LinearLayout(this);
            info.setOrientation(LinearLayout.VERTICAL);
            LinearLayout.LayoutParams ilp = new LinearLayout.LayoutParams(0, ViewGroup.LayoutParams.WRAP_CONTENT, 1f);
            ilp.leftMargin = dp(10);
            info.setLayoutParams(ilp);
            TextView name = new TextView(this);
            name.setText(f.name);
            name.setTextColor(Color.parseColor("#0F2A4D"));
            name.setTextSize(13);
            name.setTypeface(Typeface.DEFAULT_BOLD);
            name.setSingleLine(true);
            name.setEllipsize(TextUtils.TruncateAt.MIDDLE);
            info.addView(name);
            TextView meta = new TextView(this);
            StringBuilder sb = new StringBuilder();
            if (f.time > 0) sb.append(fmtTime(f.time)).append(" · ");
            if (f.size > 0) sb.append(fmtBytes(f.size)).append(" · ");
            sb.append("下载/Lumferry");
            meta.setText(sb.toString());
            meta.setTextColor(Color.parseColor("#6B82A0"));
            meta.setTextSize(11);
            meta.setSingleLine(true);
            meta.setEllipsize(TextUtils.TruncateAt.END);
            meta.setPadding(0, dp(2), 0, 0);
            info.addView(meta);
            row.addView(info);

            LinearLayout actions = new LinearLayout(this);
            actions.setOrientation(LinearLayout.VERTICAL);
            actions.setGravity(Gravity.CENTER);
            TextView open = makeMiniPill("打开", true);
            open.setOnClickListener(v -> openReceivedFile(fake));
            actions.addView(open);
            TextView loc = makeMiniPill("打开位置", false);
            LinearLayout.LayoutParams llp = new LinearLayout.LayoutParams(ViewGroup.LayoutParams.WRAP_CONTENT, dp(30));
            llp.topMargin = dp(5);
            loc.setLayoutParams(llp);
            loc.setOnClickListener(v -> openReceivedFileLocation(fake));
            actions.addView(loc);
            row.addView(actions);

            row.setClickable(true);
            row.setOnClickListener(v -> openReceivedFile(fake));
            llReceived.addView(row);
        }
    }

    private TextView makeMiniPill(String text, boolean primary) {
        TextView tv = new TextView(this);
        tv.setText(text);
        tv.setTextSize(11);
        tv.setTypeface(Typeface.DEFAULT, Typeface.BOLD);
        tv.setGravity(Gravity.CENTER);
        tv.setSingleLine(true);
        tv.setTextColor(Color.parseColor(primary ? "#FFFFFF" : "#1F5FBF"));
        tv.setBackgroundResource(primary ? R.drawable.bg_pill_primary : R.drawable.bg_pill_ghost);
        tv.setPadding(dp(11), 0, dp(11), 0);
        tv.setLayoutParams(new LinearLayout.LayoutParams(ViewGroup.LayoutParams.WRAP_CONTENT, dp(32)));
        return tv;
    }

    private String fmtTime(long ms) {
        return new SimpleDateFormat("MM-dd HH:mm", Locale.getDefault()).format(new Date(ms));
    }

    private boolean ensureReadableUri(ReceivedFile f) {
        if (!TextUtils.isEmpty(f.uri) && f.uri.startsWith("content://")) {
            try (ParcelFileDescriptor pfd = getContentResolver().openFileDescriptor(Uri.parse(f.uri), "r")) {
                if (pfd != null) return true;
            } catch (Exception ignored) {
            }
            Uri found = findMediaStoreUri(f);
            if (found != null) {
                f.uri = found.toString();
                saveReceivedFiles();
                return true;
            }
            // 旧 URI 失效时继续尝试记录里的绝对路径 / 下载目录。
        }
        if (!TextUtils.isEmpty(f.location)) {
            File file = f.location.startsWith("/")
                    ? new File(f.location)
                    : new File(new File(Environment.getExternalStoragePublicDirectory(Environment.DIRECTORY_DOWNLOADS), "Lumferry"), f.name);
            if (file.exists() && file.isFile()) {
                try (java.io.FileInputStream fis = new java.io.FileInputStream(file)) {
                    if (!f.location.startsWith("/")) f.location = file.getAbsolutePath();
                    return true;
                } catch (Exception ignored) {
                }
            }
        }
        return false;
    }

    /** 旧记录里的 MediaStore URI 失效时，按文件名和保存目录在当前安装里重新查找。 */
    private Uri findMediaStoreUri(ReceivedFile f) {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.Q) return null;
        String nm = f.name == null ? "" : f.name;
        try (Cursor c = getContentResolver().query(
                MediaStore.Downloads.EXTERNAL_CONTENT_URI,
                new String[]{MediaStore.Downloads._ID, MediaStore.Downloads.DISPLAY_NAME, MediaStore.Downloads.RELATIVE_PATH},
                MediaStore.Downloads.DISPLAY_NAME + "=?",
                new String[]{nm},
                MediaStore.Downloads._ID + " DESC")) {
            if (c == null) return null;
            while (c.moveToNext()) {
                String rel = c.getString(2);
                if (rel == null) rel = "";
                rel = rel.replace('\\', '/');
                String norm = rel.endsWith("/") ? rel : rel + "/";
                if (norm.equals("Download/Lumferry/") || norm.endsWith("/Download/Lumferry/")) {
                    long id = c.getLong(0);
                    return android.content.ContentUris.withAppendedId(MediaStore.Downloads.EXTERNAL_CONTENT_URI, id);
                }
            }
        } catch (Exception ignored) {
        }
        return null;
    }

    private void openReceivedFile(ReceivedFile f) {
        if (f == null) return;
        if (!ensureReadableUri(f)) {
            toast("文件已不存在或被移动，已为你打开保存位置");
            openReceivedFileLocation(f);
            return;
        }
        Uri shareUri = ReceivedFileProvider.uriFor(f.name, f.location, f.uri, f.size);
        String mime = FileReceiver.mimeOf(f.name);
        if (!"application/octet-stream".equals(mime) && tryOpenWithMime(shareUri, mime)) return;
        if (tryOpenWithMime(shareUri, "*/*")) return;
        toast("没有找到可打开此文件的应用，可点「打开位置」查看");
    }

    /** 用系统「打开方式」拉起查看器，并给命中的应用逐个授予临时读取权限（兼容鸿蒙/EMUI）。 */
    private boolean tryOpenWithMime(Uri uri, String mime) {
        Intent i = new Intent(Intent.ACTION_VIEW);
        i.setDataAndType(uri, mime);
        i.addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION);
        i.setClipData(ClipData.newRawUri("file", uri));
        List<ResolveInfo> targets = null;
        try {
            targets = getPackageManager().queryIntentActivities(i, PackageManager.MATCH_DEFAULT_ONLY);
        } catch (Exception ignored) {
        }
        if (targets != null) {
            for (ResolveInfo ri : targets) {
                if (ri.activityInfo == null) continue;
                try {
                    grantUriPermission(ri.activityInfo.packageName, uri, Intent.FLAG_GRANT_READ_URI_PERMISSION);
                } catch (Exception ignored) {
                }
            }
        }
        try {
            startActivity(i);
            return true;
        } catch (ActivityNotFoundException e) {
            return false;
        } catch (Exception e) {
            return false;
        }
    }

    private String receivedFolderPath(ReceivedFile f) {
        if (f != null && !TextUtils.isEmpty(f.location) && f.location.startsWith("/")) {
            File parent = new File(f.location).getParentFile();
            if (parent != null && parent.exists()) return parent.getAbsolutePath();
        }
        File dir = new File(Environment.getExternalStoragePublicDirectory(Environment.DIRECTORY_DOWNLOADS), "Lumferry");
        return dir.getAbsolutePath();
    }

    /** 直接打开系统文件管理并定位到「下载/Lumferry」，逐级兼容华为/鸿蒙与原生机型。 */
    private void openReceivedFileLocation(ReceivedFile f) {
        String dir = receivedFolderPath(f);
        if (tryHuaweiFolder(dir)) return;
        if (tryDocumentsFolder(dir)) return;
        if (tryPickerFolder(dir)) return;
        String launched = tryLaunchFileManager();
        if (launched != null) {
            toast("已打开文件管理，请进入「下载 / Lumferry」查看");
            return;
        }
        showPathFallbackDialog(f);
    }

    /** 华为/鸿蒙文件管理（com.huawei.hidisk）支持显式打开指定目录。 */
    private boolean tryHuaweiFolder(String dir) {
        String[][] targets = new String[][]{
                {"com.huawei.hidisk", "com.huawei.hidisk.view.activity.category.StorageActivity"},
                {"com.huawei.filemanager", "com.huawei.filemanager.view.activity.category.StorageActivity"}
        };
        for (String[] t : targets) {
            try {
                Intent i = new Intent("android.intent.action.MEDIA_EJECT");
                i.setComponent(new ComponentName(t[0], t[1]));
                i.addCategory(Intent.CATEGORY_DEFAULT);
                i.putExtra("curr_dir", dir);
                i.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK | Intent.FLAG_ACTIVITY_CLEAR_TOP);
                startActivity(i);
                return true;
            } catch (Exception ignored) {
            }
        }
        return false;
    }

    private boolean tryDocumentsFolder(String dir) {
        try {
            Uri doc = DocumentsContract.buildDocumentUri("com.android.externalstorage.documents", "primary:Download/Lumferry");
            Intent i = new Intent(Intent.ACTION_VIEW);
            i.setDataAndType(doc, DocumentsContract.Document.MIME_TYPE_DIR);
            i.addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION | Intent.FLAG_ACTIVITY_NEW_TASK | Intent.FLAG_ACTIVITY_CLEAR_TOP);
            startActivity(i);
            return true;
        } catch (Exception ignored) {
            return false;
        }
    }

    /** 兜底：系统文档选择器直接落在「下载/Lumferry」目录，用户可直接看到文件。 */
    private boolean tryPickerFolder(String dir) {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.O) return false;
        try {
            Uri doc = DocumentsContract.buildDocumentUri("com.android.externalstorage.documents", "primary:Download/Lumferry");
            Intent i = new Intent(Intent.ACTION_OPEN_DOCUMENT);
            i.addCategory(Intent.CATEGORY_OPENABLE);
            i.setType("*/*");
            i.putExtra(DocumentsContract.EXTRA_INITIAL_URI, doc);
            i.putExtra(Intent.EXTRA_LOCAL_ONLY, true);
            i.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK);
            ResolveInfo ri = getPackageManager().resolveActivity(i, PackageManager.MATCH_DEFAULT_ONLY);
            if (ri == null || ri.activityInfo == null) return false;
            if (ri.activityInfo.packageName.contains("frameworkpackagestubs")) return false;
            startActivity(i);
            return true;
        } catch (Exception ignored) {
            return false;
        }
    }

    private String tryLaunchFileManager() {
        String[] pkgs = new String[]{
                "com.huawei.hidisk", "com.huawei.filemanager", "com.hihonor.filemanager",
                "com.android.documentsui", "com.google.android.documentsui",
                "com.android.filemanager", "com.miui.fileexplorer", "com.coloros.filemanager",
                "com.oppo.filemanager", "com.vivo.filemanager"
        };
        for (String pkg : pkgs) {
            try {
                Intent li = getPackageManager().getLaunchIntentForPackage(pkg);
                if (li == null) continue;
                li.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK);
                startActivity(li);
                return pkg;
            } catch (Exception ignored) {
            }
        }
        return null;
    }

    private void showPathFallbackDialog(ReceivedFile f) {
        String folder = receivedFolderPath(f);
        String filePath = new File(folder, f.name).getAbsolutePath();
        String detail = folder + "\n" + filePath;
        new AlertDialog.Builder(this)
                .setTitle("文件所在位置")
                .setMessage(detail)
                .setPositiveButton("复制路径", (d, w) -> {
                    ClipboardManager cm = (ClipboardManager) getSystemService(Context.CLIPBOARD_SERVICE);
                    if (cm != null) cm.setPrimaryClip(ClipData.newPlainText("Lumferry", filePath));
                    toast("路径已复制");
                })
                .setNeutralButton("打开文件", (d, w) -> openReceivedFile(f))
                .setNegativeButton("关闭", null)
                .show();
    }

    private void clearReceivedFiles() {
        if (receivedFiles.isEmpty()) {
            toast("还没有收到文件记录");
            return;
        }
        receivedFiles.clear();
        saveReceivedFiles();
        renderReceivedFiles();
        toast("已清空接收记录，文件仍保留在手机「下载/Lumferry」");
    }

    /* ==================== 链接记录 ==================== */

    private void renderLinksSummary() {
        if (tvLinkInboxSummary == null || llLinks == null) return;
        int n = llLinks.getChildCount();
        if (n == 0) tvLinkInboxSummary.setText("电脑发来的网页与分享链接会显示在这里");
        else tvLinkInboxSummary.setText("共 " + n + " 条链接 · 可打开或复制");
    }

    private void addLinkItem(String url, String title, String from, boolean incoming) {
        if (llLinks == null) return;
        LinearLayout card = new LinearLayout(this);
        card.setOrientation(LinearLayout.VERTICAL);
        card.setPadding(dp(12), dp(10), dp(12), dp(10));
        GradientDrawable bg = new GradientDrawable();
        bg.setColor(Color.parseColor(incoming ? "#F1FBF6" : "#F4F9FF"));
        bg.setCornerRadius(dp(14));
        bg.setStroke(dp(1), Color.parseColor(incoming ? "#BFE8CF" : "#DCEBFF"));
        card.setBackground(bg);
        LinearLayout.LayoutParams lp = new LinearLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT);
        lp.topMargin = dp(8);
        card.setLayoutParams(lp);

        LinearLayout top = new LinearLayout(this);
        top.setOrientation(LinearLayout.HORIZONTAL);
        top.setGravity(Gravity.CENTER_VERTICAL);
        TextView badge = new TextView(this);
        badge.setText(incoming ? "收到" : "已发送");
        badge.setTextSize(10);
        badge.setTypeface(Typeface.DEFAULT_BOLD);
        badge.setTextColor(Color.parseColor(incoming ? "#137A43" : "#1F5FBF"));
        badge.setBackgroundResource(R.drawable.bg_pill_soft);
        badge.setPadding(dp(7), dp(2), dp(7), dp(2));
        top.addView(badge);
        TextView head = new TextView(this);
        head.setText((incoming ? " 来自 " : " 发往 ") + from);
        head.setTextColor(Color.parseColor("#6B82A0"));
        head.setTextSize(11);
        head.setSingleLine(true);
        head.setEllipsize(TextUtils.TruncateAt.END);
        LinearLayout.LayoutParams hlp = new LinearLayout.LayoutParams(0, ViewGroup.LayoutParams.WRAP_CONTENT, 1f);
        top.addView(head, hlp);
        card.addView(top);

        TextView tvUrl = new TextView(this);
        tvUrl.setText(TextUtils.isEmpty(title) ? url : title);
        tvUrl.setTextColor(Color.parseColor("#0F2A4D"));
        tvUrl.setTextSize(13);
        tvUrl.setTypeface(Typeface.DEFAULT_BOLD);
        tvUrl.setPadding(0, dp(6), 0, dp(2));
        tvUrl.setSingleLine(true);
        tvUrl.setEllipsize(TextUtils.TruncateAt.END);
        card.addView(tvUrl);

        if (!TextUtils.isEmpty(title)) {
            TextView tvSub = new TextView(this);
            tvSub.setText(url);
            tvSub.setTextColor(Color.parseColor("#6B82A0"));
            tvSub.setTextSize(11);
            tvSub.setSingleLine(true);
            tvSub.setEllipsize(TextUtils.TruncateAt.END);
            tvSub.setPadding(0, 0, 0, dp(4));
            card.addView(tvSub);
        }

        LinearLayout acts = new LinearLayout(this);
        acts.setOrientation(LinearLayout.HORIZONTAL);
        acts.setGravity(Gravity.END);
        TextView copy = makeMiniPill("复制", false);
        copy.setOnClickListener(v -> {
            ClipboardManager cm = (ClipboardManager) getSystemService(Context.CLIPBOARD_SERVICE);
            if (cm != null) cm.setPrimaryClip(ClipData.newPlainText("Lumferry", url));
            toast("链接已复制");
        });
        acts.addView(copy);
        TextView open = makeMiniPill("打开", true);
        LinearLayout.LayoutParams olp = new LinearLayout.LayoutParams(ViewGroup.LayoutParams.WRAP_CONTENT, dp(32));
        olp.leftMargin = dp(8);
        open.setLayoutParams(olp);
        open.setOnClickListener(v -> openLink(url));
        acts.addView(open);
        LinearLayout.LayoutParams alp = new LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT);
        alp.topMargin = dp(4);
        card.addView(acts, alp);
        llLinks.addView(card);
        renderLinksSummary();
    }

    private void openLink(String url) {
        try {
            Intent i = new Intent(Intent.ACTION_VIEW, Uri.parse(url));
            i.addCategory(Intent.CATEGORY_BROWSABLE);
            startActivity(i);
        } catch (Exception e) {
            toast("无法打开链接：" + e.getMessage());
        }
    }

    private boolean requestNotificationPermission() {
        FileOfferNotifier.ensureChannel(this);
        refreshNotificationPermissionUi();
        if (FileOfferNotifier.notificationsEnabled(this)) return false;
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU
                && checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED) {
            boolean asked = FileOfferNotifier.wasPermissionPrompted(this);
            boolean rationale = shouldShowRequestPermissionRationale(Manifest.permission.POST_NOTIFICATIONS);
            if (!asked || rationale) {
                FileOfferNotifier.markPermissionPrompted(this);
                requestPermissions(new String[]{Manifest.permission.POST_NOTIFICATIONS}, REQ_NOTIFICATIONS);
                return true;
            } else {
                showNotificationSettingsGuide();
            }
        } else if (!notifyGuideShown) {
            // Android 12 及以下没有运行时通知权限，只能在系统设置里打开应用通知
            notifyGuideShown = true;
            showNotificationSettingsGuide();
        }
        return false;
    }

    /** 用户点顶部「开启通知」：优先弹系统运行时权限；被永久拒绝或旧系统则跳到系统通知设置。 */
    private void askNotificationPermissionNow() {
        FileOfferNotifier.ensureChannel(this);
        refreshNotificationPermissionUi();
        if (FileOfferNotifier.notificationsEnabled(this)) return;
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU
                && checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED) {
            boolean asked = FileOfferNotifier.wasPermissionPrompted(this);
            boolean rationale = shouldShowRequestPermissionRationale(Manifest.permission.POST_NOTIFICATIONS);
            if (!asked || rationale) {
                FileOfferNotifier.markPermissionPrompted(this);
                requestPermissions(new String[]{Manifest.permission.POST_NOTIFICATIONS}, REQ_NOTIFICATIONS);
                return;
            }
        }
        showNotificationSettingsGuide();
    }

    private void refreshNotificationPermissionUi() {
        boolean enabled = FileOfferNotifier.notificationsEnabled(this);
        if (llNotifyBanner != null) llNotifyBanner.setVisibility(enabled ? View.GONE : View.VISIBLE);
        if (!enabled) appendLog("通知权限未开启：电脑发来文件时无法在通知栏提醒，请点「开启通知」");
    }

    private void showNotificationSettingsGuide() {
        if (isFinishing()) return;
        new AlertDialog.Builder(this)
                .setTitle("开启通知权限")
                .setMessage("电脑给你发文件时，光埠快传需要通过通知提醒你确认接收。\n\n请在接下来的系统设置里打开「允许通知」（华为/荣耀手机如有「悬浮通知」「锁屏通知」也一并打开）。")
                .setPositiveButton("去开启", (d, w) -> openNotificationSettings())
                .setNegativeButton("稍后再说", null)
                .show();
    }

    private void openNotificationSettings() {
        Intent i = null;
        try {
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
                NotificationManager nm = (NotificationManager) getSystemService(NOTIFICATION_SERVICE);
                NotificationChannel ch = nm != null ? nm.getNotificationChannel(FileOfferNotifier.CHANNEL_ID) : null;
                if (ch != null && ch.getImportance() == NotificationManager.IMPORTANCE_NONE) {
                    i = new Intent(Settings.ACTION_CHANNEL_NOTIFICATION_SETTINGS);
                    i.putExtra(Settings.EXTRA_APP_PACKAGE, getPackageName());
                    i.putExtra(Settings.EXTRA_CHANNEL_ID, FileOfferNotifier.CHANNEL_ID);
                } else {
                    i = new Intent(Settings.ACTION_APP_NOTIFICATION_SETTINGS);
                    i.putExtra(Settings.EXTRA_APP_PACKAGE, getPackageName());
                }
            } else {
                i = new Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, Uri.parse("package:" + getPackageName()));
            }
            startActivity(i);
        } catch (Exception e) {
            try {
                startActivity(new Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, Uri.parse("package:" + getPackageName())));
            } catch (Exception ignored) {
                toast("请到系统设置 → 应用管理 → 光埠快传 → 通知 中开启通知权限");
            }
        }
    }

    /** 尚未授予的附近发现运行时权限；Android 12+ 为蓝牙扫描/广播/连接，旧系统仅蓝牙搜索需要位置权限。 */
    private String[] missingNearbyPermissions() {
        List<String> out = new ArrayList<>();
        if (Build.VERSION.SDK_INT >= 31) {
            if (checkSelfPermission(Manifest.permission.BLUETOOTH_SCAN) != PackageManager.PERMISSION_GRANTED) {
                out.add(Manifest.permission.BLUETOOTH_SCAN);
            }
            if (checkSelfPermission(Manifest.permission.BLUETOOTH_ADVERTISE) != PackageManager.PERMISSION_GRANTED) {
                out.add(Manifest.permission.BLUETOOTH_ADVERTISE);
            }
            if (checkSelfPermission(Manifest.permission.BLUETOOTH_CONNECT) != PackageManager.PERMISSION_GRANTED) {
                out.add(Manifest.permission.BLUETOOTH_CONNECT);
            }
        } else if (checkSelfPermission(Manifest.permission.ACCESS_FINE_LOCATION) != PackageManager.PERMISSION_GRANTED) {
            out.add(Manifest.permission.ACCESS_FINE_LOCATION);
        }
        return out.toArray(new String[0]);
    }

    /** 首次启动时自动申请 Android 12+ 的蓝牙附近发现权限；旧系统由用户在状态卡片里主动授权位置权限。 */
    private void maybeRequestNearbyPermissions() {
        if (Build.VERSION.SDK_INT < 31) return;
        if (!NearbyIdentity.enabled(this)) return;
        SharedPreferences sp = getSharedPreferences("lumferry_nearby", MODE_PRIVATE);
        if (sp.getBoolean("perm_asked", false)) return;
        String[] miss = missingNearbyPermissions();
        if (miss.length == 0) return;
        sp.edit().putBoolean("perm_asked", true).apply();
        requestPermissions(miss, REQ_NEARBY_PERMS);
    }

    private void requestNearbyPermissionsNow() {
        if (!NearbyIdentity.enabled(this)) return;
        String[] miss = missingNearbyPermissions();
        if (miss.length == 0) {
            if (Presence.isRunning()) NearbyBle.restart(this);
            refreshNearbyPrivacyCard();
            return;
        }
        SharedPreferences sp = getSharedPreferences("lumferry_nearby", MODE_PRIVATE);
        sp.edit().putBoolean("perm_asked", true).apply();
        requestPermissions(miss, REQ_NEARBY_PERMS);
    }

    private void refreshNearbyPrivacyCard() {
        if (tvNearbyPrivacy == null) return;
        boolean on = NearbyIdentity.enabled(this);
        String state = on ? ("已开启 · " + NearbyBle.status()) : "已关闭 · 点击可重新开启";
        String count = "";
        if (on && !nearDevices.isEmpty()) {
            int tablets = 0, phones = 0, pcs = 0;
            for (Discovery.Device d : nearDevices.values()) {
                if (d == null) continue;
                if (d.isPc()) pcs++;
                else if ("tablet".equals(d.kind)) tablets++;
                else if ("phone".equals(d.kind)) phones++;
            }
            StringBuilder sb = new StringBuilder(" · 已发现 ");
            int total = pcs + tablets + phones;
            if (total == 0) {
                sb.append(nearDevices.size()).append(" 台");
            } else {
                boolean first = true;
                if (pcs > 0) { sb.append("电脑 ").append(pcs); first = false; }
                if (tablets > 0) { if (!first) sb.append(" / "); sb.append("平板 ").append(tablets); first = false; }
                if (phones > 0) { if (!first) sb.append(" / "); sb.append("手机 ").append(phones); }
            }
            count = sb.toString();
        }
        tvNearbyPrivacy.setText("附近发现 " + state + count + "\n本机形态 " + ("tablet".equals(DeviceProfile.kind(this)) ? "平板" : "手机")
                + " · 本机 ID " + NearbyIdentity.shortId(this));
    }

    private boolean nearbyBleReady() {
        return NearbyBle.canAdvertise(this) && NearbyBle.canScan(this);
    }

    private void showNearbyPrivacyDialog() {
        if (isFinishing()) return;
        boolean on = NearbyIdentity.enabled(this);
        String msg = "本机附近 ID：" + NearbyIdentity.shortId(this) + "\n本机形态：" + ("tablet".equals(DeviceProfile.kind(this)) ? "平板" : "手机") + "\n\n"
                + "· 每台设备第一次使用时只在本机随机生成独立 ID，不读取 IMEI、Android ID、MAC 或账号，也不上传服务器。\n"
                + "· Wi-Fi 与蓝牙只广播每 10 分钟自动轮换的匿名标签和设备形态（手机/平板），不广播设备名、型号；只有同样安装光埠快传的设备（电脑、手机、平板）能识别到彼此。\n"
                + "· 识别到附近设备后，首次连接仍需 6 位配对码，连接全程端到端加密；关闭开关不影响已配对设备直连。\n"
                + "· 路由器隔离 Wi-Fi 广播时，仍可通过蓝牙匿名信标发现附近设备，列表会标注「仅蓝牙发现」。\n"
                + "· Android 11 及以下系统搜索附近蓝牙广播需要「位置信息」权限，仅用于读取蓝牙广播，不会获取或上传定位。\n"
                + "· 卸载光埠快传后，本机 ID、密钥、配对记录与接收记录会随应用私有数据自动删除。\n\n"
                + "当前蓝牙状态：" + NearbyBle.status();
        AlertDialog.Builder b = new AlertDialog.Builder(this)
                .setTitle("附近发现与隐私")
                .setMessage(msg)
                .setNegativeButton("取消", null)
                .setPositiveButton(on ? "关闭附近发现" : "开启附近发现", (d, w) -> {
                    boolean next = !NearbyIdentity.enabled(this);
                    Presence.setEnabled(this, next);
                    if (!next) {
                        nearDevices.clear();
                        refreshDevices();
                    } else {
                        requestNearbyPermissionsNow();
                    }
                    refreshNearbyPrivacyCard();
                    toast(next ? "附近发现已开启" : "附近发现已关闭，不再广播匿名标签");
                });
        if (on && !nearbyBleReady()) {
            b.setNeutralButton("授权蓝牙", (d, w) -> requestNearbyPermissionsNow());
        } else if (on) {
            b.setNeutralButton("刷新状态", (d, w) -> {
                if (Presence.isRunning()) NearbyBle.restart(this);
                refreshNearbyPrivacyCard();
            });
        }
        AlertDialog dlg = b.show();
        dlg.setOnDismissListener(d -> refreshNearbyPrivacyCard());
    }

    @Override
    public void onRequestPermissionsResult(int requestCode, String[] permissions, int[] grantResults) {
        super.onRequestPermissionsResult(requestCode, permissions, grantResults);
        if (requestCode == REQ_NEARBY_PERMS) {
            if (Presence.isRunning()) NearbyBle.restart(this);
            refreshNearbyPrivacyCard();
            boolean adv = NearbyBle.canAdvertise(this);
            boolean scan = NearbyBle.canScan(this);
            if (adv && scan) {
                toast("蓝牙附近发现已开启");
                appendLog("附近发现：蓝牙广播与搜索权限已开启");
            } else if (adv) {
                toast("蓝牙信标已开启；未授权蓝牙搜索，仍可用 Wi-Fi 发现");
                appendLog("附近发现：仅开启蓝牙信标，未授权蓝牙搜索");
            } else {
                toast("未开启蓝牙权限，继续使用 Wi-Fi 匿名发现");
                appendLog("附近发现：未开启蓝牙权限，仅 Wi-Fi 匿名发现");
            }
            return;
        }
        if (requestCode != REQ_NOTIFICATIONS) return;
        boolean granted = grantResults != null && grantResults.length > 0
                && grantResults[0] == PackageManager.PERMISSION_GRANTED;
        refreshNotificationPermissionUi();
        if (granted) {
            toast("通知权限已开启，电脑发文件时会弹窗提醒");
            appendLog("通知权限已开启");
        } else {
            showNotificationSettingsGuide();
        }
        maybeRequestNearbyPermissions();
    }

    /* ==================== 设备发现、发送页设备网格与协同雷达 ==================== */

    private void doDiscover() {
        btnDiscover.setEnabled(false);
        btnDiscover.setAlpha(0.6f);
        btnDiscover.setText("正在搜索局域网设备…");
        llDevices.removeAllViews();
        Discovery.scan(this, (devices, error) -> {
            btnDiscover.setEnabled(true);
            btnDiscover.setAlpha(1f);
            btnDiscover.setText("搜索附近的电脑");
            if (error != null) appendLog("扫描出错：" + error);
            scannedDevices.clear();
            if (devices.isEmpty()) {
                appendLog("暂未发现电脑。请确认电脑端光埠快传已打开，且手机和电脑在同一 Wi-Fi；附近手机/平板由匿名发现自动显示在上方。");
                TextView tv = new TextView(this);
                tv.setText("暂未发现电脑，可手动输入电脑 IP 直连");
                tv.setTextColor(Color.parseColor("#7A90AD"));
                tv.setTextSize(12);
                tv.setPadding(dp(4), dp(10), dp(4), dp(4));
                llDevices.addView(tv);
            } else {
                for (Discovery.Device d : devices) {
                    scannedDevices.put(d.ip + ":" + d.port, d);
                    addDeviceView(d.name, d.ip, d.port, d.name + " · " + d.ip + ":" + d.port);
                }
            }
            refreshDevices();
        });
    }

    private void autoScan() {
        long now = System.currentTimeMillis();
        if (now - lastAutoScanAt < 6000) return;
        lastAutoScanAt = now;
        Discovery.scan(this, (devices, error) -> {
            if (devices == null) return;
            for (Discovery.Device d : devices) {
                if (d != null && d.ip != null) scannedDevices.put(d.ip + ":" + d.port, d);
            }
            refreshDevices();
        });
    }

    private void addDeviceView(String name, String ip, int p, String label) {
        LinearLayout row = new LinearLayout(this);
        row.setOrientation(LinearLayout.HORIZONTAL);
        row.setGravity(Gravity.CENTER_VERTICAL);
        row.setPadding(dp(12), dp(10), dp(12), dp(10));
        GradientDrawable bg = new GradientDrawable();
        bg.setColor(Color.parseColor("#F7FBFF"));
        bg.setCornerRadius(dp(14));
        bg.setStroke(dp(1), Color.parseColor("#DCEBFF"));
        row.setBackground(bg);
        LinearLayout.LayoutParams lp = new LinearLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT);
        lp.topMargin = dp(8);
        row.setLayoutParams(lp);
        TextView tv = new TextView(this);
        tv.setText(label);
        tv.setTextColor(Color.parseColor("#0F2A4D"));
        tv.setTextSize(13);
        tv.setTypeface(Typeface.DEFAULT_BOLD);
        tv.setSingleLine(true);
        tv.setEllipsize(TextUtils.TruncateAt.END);
        LinearLayout.LayoutParams tlp = new LinearLayout.LayoutParams(0, ViewGroup.LayoutParams.WRAP_CONTENT, 1f);
        row.addView(tv, tlp);
        TextView sel = makeMiniPill("选择", false);
        row.addView(sel);
        row.setOnClickListener(v -> selectDevice(ip, p, label));
        llDevices.addView(row);
    }

    private boolean isPaired(String h, int p) {
        if (h == null) return false;
        SharedPreferences sp = getSharedPreferences(PAIR_PREFS, MODE_PRIVATE);
        return !TextUtils.isEmpty(sp.getString("token_" + h + ":" + p, ""));
    }

    private String savedPcName(String h, int p) {
        SharedPreferences sp = getSharedPreferences(PAIR_PREFS, MODE_PRIVATE);
        String n = sp.getString("name_" + h + ":" + p, "");
        return TextUtils.isEmpty(n) ? (h == null ? "电脑" : h) : n;
    }

    /** 汇总协同态、已配对、Presence 与扫描结果，按键与名称双重去重，供雷达和两处设备网格共用。 */
    private List<DeviceTile> buildDeviceTiles() {
        LinkedHashMap<String, DeviceTile> out = new LinkedHashMap<>();
        java.util.HashSet<String> seenKey = new java.util.HashSet<>();
        java.util.HashSet<String> seenNamePort = new java.util.HashSet<>();
        java.util.HashSet<String> seenPairedName = new java.util.HashSet<>();

        boolean live = serviceActive && connected && authed && !TextUtils.isEmpty(host);
        if (live) {
            DeviceTile t = new DeviceTile();
            t.id = "live:" + host + ":" + port;
            t.host = host;
            t.port = port;
            t.paired = true;
            t.live = true;
            t.name = savedPcName(host, port);
            t.sub = "协同中";
            out.put(t.id, t);
            seenKey.add(host + ":" + port);
            seenNamePort.add(t.name + "|" + port);
            seenPairedName.add(t.name);
        }

        SharedPreferences sp = getSharedPreferences(PAIR_PREFS, MODE_PRIVATE);
        Map<String, ?> all = sp.getAll();
        List<String> addrs = new ArrayList<>();
        for (Map.Entry<String, ?> e : all.entrySet()) {
            String k = e.getKey();
            if (k != null && k.startsWith("token_") && e.getValue() instanceof String && !((String) e.getValue()).isEmpty()) {
                addrs.add(k.substring("token_".length()));
            }
        }
        Collections.sort(addrs);
        for (String addr : addrs) {
            int idx = addr.lastIndexOf(':');
            if (idx <= 0) continue;
            String h = addr.substring(0, idx).trim();
            int p = Discovery.DEFAULT_PORT;
            try {
                p = Integer.parseInt(addr.substring(idx + 1).trim());
            } catch (Exception ignored) {
            }
            String nm = savedPcName(h, p);
            if (seenKey.contains(addr) || seenNamePort.contains(nm + "|" + p)) continue;
            DeviceTile t = new DeviceTile();
            t.id = "pair:" + addr;
            t.host = h;
            t.port = p;
            t.paired = true;
            t.live = false;
            t.disconnected = isDisconnectedAddr(h, p);
            t.name = nm;
            t.sub = t.disconnected ? "已断开 · 点击重新连接" : "已配对 · 点击发送";
            out.put(t.id, t);
            seenKey.add(addr);
            seenNamePort.add(nm + "|" + p);
            seenPairedName.add(nm);
        }

        for (Discovery.Device d : nearDevices.values()) {
            if (d == null) continue;
            if (!d.isPc()) {
                // 附近的手机 / 平板：匿名发现后可直接点一下头像端到端加密直传。
                if (TextUtils.isEmpty(d.name)) continue;
                DeviceTile t = new DeviceTile();
                t.id = "peer:" + d.key();
                t.kind = d.kind;
                t.peer = true;
                t.host = d.ip;
                t.port = 0;
                t.tag = d.tag;
                t.via = d.via;
                t.paired = false;
                t.live = false;
                String known = d.ip == null ? null : peerNames.get(d.ip);
                t.name = TextUtils.isEmpty(known) ? d.name : known;
                if ("ble".equals(d.via)) {
                    t.sub = "仅蓝牙发现 · 需同一 Wi-Fi";
                } else {
                    t.sub = "附近" + d.kindLabel() + " · 点一下发送";
                }
                out.put(t.id, t);
                continue;
            }
            if (TextUtils.isEmpty(d.ip)) continue;
            String key = d.ip + ":" + d.port;
            boolean paired = isPaired(d.ip, d.port);
            String nm = paired ? savedPcName(d.ip, d.port) : d.name;
            if (seenKey.contains(key) || seenNamePort.contains(nm + "|" + d.port)) continue;
            if (seenPairedName.contains(nm)) continue; // 同一台已配对电脑（如经 adb/热点换了地址）只保留已配对圆球
            DeviceTile t = new DeviceTile();
            t.id = "near:" + d.key();
            t.kind = "pc";
            t.tag = d.tag;
            t.host = d.ip;
            t.port = d.port;
            t.paired = paired;
            t.live = false;
            t.disconnected = paired && isDisconnectedAddr(d.ip, d.port);
            boolean viaBle = d.via != null && d.via.contains("ble");
            t.name = nm;
            t.via = d.via;
            t.sub = paired ? (t.disconnected ? "已断开 · 点击重新连接" : "已配对 · 点击发送") : (viaBle ? "附近 · Wi-Fi + 蓝牙已发现" : "附近 · 点击配对");
            out.put(t.id, t);
            seenKey.add(key);
            seenNamePort.add(nm + "|" + d.port);
        }

        for (Discovery.Device d : scannedDevices.values()) {
            if (d == null || TextUtils.isEmpty(d.ip)) continue;
            String key = d.ip + ":" + d.port;
            boolean paired = isPaired(d.ip, d.port);
            String nm = paired ? savedPcName(d.ip, d.port) : d.name;
            if (seenKey.contains(key) || seenNamePort.contains(nm + "|" + d.port)) continue;
            if (seenPairedName.contains(nm)) continue;
            DeviceTile t = new DeviceTile();
            t.id = "scan:" + key;
            t.kind = "pc";
            t.host = d.ip;
            t.port = d.port;
            t.paired = paired;
            t.live = false;
            t.disconnected = paired && isDisconnectedAddr(d.ip, d.port);
            boolean viaBle = d.via != null && d.via.contains("ble");
            t.name = nm;
            t.via = d.via;
            t.sub = paired ? (t.disconnected ? "已断开 · 点击重新连接" : "已配对 · 点击发送") : (viaBle ? "附近 · Wi-Fi + 蓝牙已发现" : "附近 · 点击配对");
            out.put(t.id, t);
            seenKey.add(key);
            seenNamePort.add(nm + "|" + d.port);
        }
        return new ArrayList<>(out.values());
    }

    private void refreshDevices() {
        List<DeviceTile> tiles = buildDeviceTiles();
        List<RadarView.Orb> orbs = new ArrayList<>();
        for (DeviceTile t : tiles) {
            String sub;
            if (t.peer) {
                sub = t.sub;
            } else {
                boolean sameSession = serviceActive && host != null && t.host != null && t.host.equals(host) && t.port == port;
                sub = t.live ? "协同中 · 点一下断开连接"
                        : (sameSession ? (connected ? "等待配对 · 点一下取消" : "正在连接 · 点一下取消")
                        : (t.disconnected ? "已断开 · 点一下重新连接"
                        : (t.paired ? "已配对 · 点按或拖入本机"
                        : ((t.via != null && t.via.contains("ble")) ? "附近 · 蓝牙 + Wi-Fi 已发现" : "附近 · 点按或拖入本机"))));
            }
            orbs.add(new RadarView.Orb(t.id, t.name, sub, t.host, t.port, t.paired, t.live, t.kind, t.disconnected));
        }
        if (radar != null) radar.setOrbs(orbs);
        if (radarSend != null) radarSend.setOrbs(orbs);
        tvNearbyCount.setText(tiles.size() + " 台");
        tvReceiveDevicesCount.setText(tiles.size() + " 台");
        buildDeviceGrid(llReceiveDevices, tiles, true);
    }

    /** 在发送页雷达上点按电脑圆球：有待发送就发送（未配对先配对再自动发），没有则提示先添加内容。 */
    private void onSendRadarTap(RadarView.Orb orb) {
        if (orb == null) return;
        DeviceTile t = findTileForOrb(orb);
        if (t == null) return;
        if (t.peer) {
            if (pendingItems.isEmpty()) {
                toast("发送台是空的：先添加文件、链接或读取剪贴板，再点一下手机/平板头像直传");
                return;
            }
            sendPendingToPeer(t);
            return;
        }
        if (pendingItems.isEmpty()) {
            toast("发送台是空的：先添加文件、链接或读取剪贴板，再点圆球发送");
            return;
        }
        onDeviceTileTap(t, false);
    }

    /** 在发送页雷达上把圆球拖入本机：电脑 = 切换协同；附近手机/平板 = 直接发送待发送内容。 */
    private void onSendRadarDrag(RadarView.Orb orb) {
        if (orb == null) return;
        DeviceTile t = findTileForOrb(orb);
        if (t != null && t.peer) {
            if (pendingItems.isEmpty()) {
                showPeerDeviceDialog(t);
            } else {
                sendPendingToPeer(t);
            }
            return;
        }
        switchTab(TAB_COLLAB);
        if (serviceActive && connected && authed && orb.host.equals(host) && orb.port == port) {
            toast("已连接到「" + orb.name + "」");
            return;
        }
        if (serviceActive) {
            toast("正在协同中，请先停止当前协同再连接其他电脑");
            return;
        }
        connectFromRadar(orb);
    }

    private DeviceTile findTileForOrb(RadarView.Orb orb) {
        if (orb == null) return null;
        List<DeviceTile> tiles = buildDeviceTiles();
        for (DeviceTile t : tiles) {
            if (t.id != null && t.id.equals(orb.id)) return t;
        }
        for (DeviceTile t : tiles) {
            if (t.host != null && t.host.equals(orb.host) && t.port == orb.port) return t;
        }
        DeviceTile fallback = new DeviceTile();
        fallback.id = orb.id;
        fallback.name = orb.name;
        fallback.host = orb.host;
        fallback.port = orb.port;
        fallback.paired = orb.paired;
        fallback.live = orb.live;
        fallback.sub = orb.sub;
        return fallback;
    }

    private void buildDeviceGrid(LinearLayout container, List<DeviceTile> tiles, boolean fromReceiveTab) {
        if (container == null) return;
        container.removeAllViews();
        if (tiles.isEmpty()) {
            TextView empty = new TextView(this);
            empty.setText("暂未发现附近设备\n请确认电脑端或另一台手机/平板已打开光埠快传，并处于同一 Wi-Fi");
            empty.setTextColor(Color.parseColor("#7A90AD"));
            empty.setTextSize(12);
            empty.setGravity(Gravity.CENTER);
            empty.setLineSpacing(dp(2), 1f);
            empty.setPadding(dp(8), dp(18), dp(8), dp(12));
            container.addView(empty);
            return;
        }
        LinearLayout row = null;
        for (int i = 0; i < tiles.size(); i++) {
            if (i % 4 == 0) {
                row = new LinearLayout(this);
                row.setOrientation(LinearLayout.HORIZONTAL);
                row.setGravity(Gravity.CENTER_HORIZONTAL);
                LinearLayout.LayoutParams rlp = new LinearLayout.LayoutParams(
                        ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT);
                container.addView(row, rlp);
            }
            final DeviceTile t = tiles.get(i);
            LinearLayout cell = new LinearLayout(this);
            cell.setOrientation(LinearLayout.VERTICAL);
            cell.setGravity(Gravity.CENTER_HORIZONTAL);
            cell.setPadding(dp(3), dp(8), dp(3), dp(6));
            cell.setLayoutParams(new LinearLayout.LayoutParams(0, ViewGroup.LayoutParams.WRAP_CONTENT, 1f));

            FrameLayout avatarWrap = new FrameLayout(this);
            TextView avatar = new TextView(this);
            String kindLabel = "tablet".equals(t.kind) ? "平板"
                    : "phone".equals(t.kind) ? "手机"
                    : ("pc".equals(t.kind) ? "PC" : "设备");
            avatar.setText(kindLabel);
            avatar.setTextSize("tablet".equals(t.kind) || "phone".equals(t.kind) ? 13 : 14);
            avatar.setTypeface(Typeface.DEFAULT_BOLD);
            avatar.setGravity(Gravity.CENTER);
            GradientDrawable av = new GradientDrawable();
            av.setShape(GradientDrawable.OVAL);
            if (t.live) {
                av.setOrientation(GradientDrawable.Orientation.TL_BR);
                av.setColors(new int[]{Color.parseColor("#34D399"), Color.parseColor("#10B981")});
                avatar.setTextColor(Color.WHITE);
            } else if (t.paired) {
                av.setOrientation(GradientDrawable.Orientation.TL_BR);
                av.setColors(new int[]{Color.parseColor("#4FB8FF"), Color.parseColor("#2F7BFF")});
                avatar.setTextColor(Color.WHITE);
            } else if (t.peer && "tablet".equals(t.kind)) {
                av.setOrientation(GradientDrawable.Orientation.TL_BR);
                av.setColors(new int[]{Color.parseColor("#7CC8FF"), Color.parseColor("#3F8CFF")});
                avatar.setTextColor(Color.WHITE);
            } else if (t.peer && "phone".equals(t.kind)) {
                av.setOrientation(GradientDrawable.Orientation.TL_BR);
                av.setColors(new int[]{Color.parseColor("#6FD9E8"), Color.parseColor("#2AA6C9")});
                avatar.setTextColor(Color.WHITE);
            } else {
                av.setColor(Color.parseColor("#EAF4FF"));
                av.setStroke(dp(1), Color.parseColor("#9FC7FF"));
                avatar.setTextColor(Color.parseColor("#1F5FBF"));
            }
            avatar.setBackground(av);
            avatarWrap.addView(avatar, new FrameLayout.LayoutParams(dp(56), dp(56)));

            if (t.live || t.paired) {
                TextView dot = new TextView(this);
                dot.setText("●");
                dot.setTextSize(10);
                dot.setTextColor(Color.parseColor(t.live ? "#10B981" : "#2F7BFF"));
                dot.setBackgroundColor(Color.TRANSPARENT);
                FrameLayout.LayoutParams dlp = new FrameLayout.LayoutParams(dp(16), dp(16));
                dlp.gravity = Gravity.BOTTOM | Gravity.END;
                avatarWrap.addView(dot, dlp);
            }
            LinearLayout.LayoutParams avlp = new LinearLayout.LayoutParams(dp(56), dp(56));
            avlp.gravity = Gravity.CENTER_HORIZONTAL;
            cell.addView(avatarWrap, avlp);

            TextView nm = new TextView(this);
            String shownName = t.name;
            if (shownName.length() > 15) {
                int hyphen = shownName.indexOf('-');
                if (hyphen > 0 && hyphen + 1 < shownName.length()) {
                    shownName = shownName.substring(0, hyphen + 1) + "\n" + shownName.substring(hyphen + 1);
                }
            }
            nm.setText(shownName);
            nm.setTextColor(Color.parseColor("#0F2A4D"));
            nm.setTextSize(t.name.length() > 15 ? 10 : 11);
            nm.setTypeface(Typeface.DEFAULT_BOLD);
            nm.setGravity(Gravity.CENTER);
            nm.setMaxLines(2);
            nm.setBreakStrategy(android.text.Layout.BREAK_STRATEGY_SIMPLE);
            nm.setEllipsize(TextUtils.TruncateAt.END);
            nm.setPadding(0, dp(6), 0, 0);
            cell.addView(nm, new LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT));

            TextView sub = new TextView(this);
            sub.setText(t.sub);
            sub.setTextColor(Color.parseColor(t.paired ? "#2F7BFF" : "#6B82A0"));
            sub.setTextSize(9);            sub.setGravity(Gravity.CENTER);
            sub.setSingleLine(true);
            sub.setEllipsize(TextUtils.TruncateAt.END);
            sub.setPadding(0, dp(2), 0, 0);
            cell.addView(sub, new LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT));

            cell.setOnClickListener(v -> onDeviceTileTap(t, fromReceiveTab));
            row.addView(cell);
            // 固定四列：末尾行用等权占位，避免只有 1 台设备时圆球被拉伸到整行。
            if (i == tiles.size() - 1) {
                int rest = 3 - (i % 4);
                for (int s = 0; s < rest; s++) {
                    View gap = new View(this);
                    gap.setLayoutParams(new LinearLayout.LayoutParams(0, 1, 1f));
                    row.addView(gap);
                }
            }
        }
    }

    /** 点按附近另一台手机/平板：展示匿名发现信息与直传用法。 */
    private void showPeerDeviceDialog(DeviceTile t) {
        if (t == null || isFinishing()) return;
        String kind = "tablet".equals(t.kind) ? "平板" : ("phone".equals(t.kind) ? "手机" : "设备");
        String via;
        if ("ble".equals(t.via)) {
            via = "仅蓝牙匿名信标（连上同一 Wi-Fi 后即可直传）";
        } else if (t.via != null && t.via.contains("ble")) {
            via = "Wi-Fi + 蓝牙匿名标签";
        } else {
            via = "同一局域网 Wi-Fi 匿名标签";
        }
        String tag4 = t.tag != null && t.tag.length() >= 4 ? t.tag.substring(0, 4).toUpperCase() : "----";
        String msg = "设备类型：" + kind + "\n"
                + "发现方式：" + via + "\n"
                + "匿名标签：" + tag4 + "（每 10 分钟自动轮换）\n\n"
                + "已确认附近有安装了光埠快传的" + kind + "，设备名和型号不会进入匿名广播。\n"
                + "在「发送」页添加文件、链接或文字后，点一下这台" + kind + "的头像即可直传；"
                + "连接使用端到端加密（ECDH P-256 + AES-256-GCM），对方确认后才会接收。"
                + (TextUtils.isEmpty(t.host) ? "\n当前仅通过蓝牙发现，请把两台设备连接到同一 Wi-Fi。" : "");
        new AlertDialog.Builder(this)
                .setTitle(t.name)
                .setMessage(msg)
                .setPositiveButton("知道了", null)
                .show();
    }

    private void onDeviceTileTap(DeviceTile t, boolean fromReceiveTab) {
        if (t == null) return;
        if (t.peer) {
            if (!pendingItems.isEmpty()) {
                sendPendingToPeer(t);
            } else {
                showPeerDeviceDialog(t);
            }
            return;
        }
        if (!pendingItems.isEmpty()) {
            if (t.paired) {
                sendPendingTo(t);
            } else {
                pairThenSend(t);
            }
            return;
        }
        if (fromReceiveTab) {
            switchTab(TAB_SEND);
            toast("先添加文件、链接或读取剪贴板，再点电脑图标发送");
            return;
        }
        if (t.paired) {
            if (t.live) {
                switchTab(TAB_COLLAB);
                toast("已连接到「" + t.name + "」");
                return;
            }
            host = t.host;
            port = t.port;
            disconnectedAddrs.remove(addrKey(host, port));
            renderPairedDevices();
            appendLog("发起协同：" + t.name + " · " + t.host + ":" + t.port);
            toast("正在连接「" + t.name + "」…");
            switchTab(TAB_COLLAB);
            refreshToggle();
            if (!ControlAccessibilityService.isEnabled()) {
                new AlertDialog.Builder(this)
                        .setTitle("连接「" + t.name + "」")
                        .setMessage("开启「光埠快传 · 电脑远程控制」后，电脑才能用鼠标点击、滑动和输入文字；不开也能只共享屏幕。")
                        .setPositiveButton("开启电脑控制", (d, w) -> openAccessibilitySettings())
                        .setNegativeButton("仅共享屏幕", (d, w) -> requestProjection())
                        .show();
            } else {
                requestProjection();
            }
        } else {
            selectDevice(t.host, t.port, t.name + " · " + t.host + ":" + t.port);
            switchTab(TAB_COLLAB);
            toast("首次使用「" + t.name + "」：请在协同页开始协同并输入电脑上的 6 位配对码");
        }
    }

    /** 协同页雷达点按电脑圆球：未连接 = 发起连接/配对；正在连接 = 取消；已连接 = 断开。断开后圆球仍保留在附近扫描中并变淡标注「已断开」。 */
    private void onCollabRadarTap(RadarView.Orb orb) {
        if (orb == null) return;
        DeviceTile rt = findTileForOrb(orb);
        if (rt != null && rt.peer) {
            showPeerDeviceDialog(rt);
            return;
        }
        boolean sameSession = serviceActive && !TextUtils.isEmpty(host) && orb.host.equals(host) && orb.port == port;
        if (sameSession) {
            boolean wasLive = connected && authed;
            stopCollabNow(wasLive);
            toast(wasLive ? "已断开与「" + orb.name + "」的连接；设备仍可被附近扫描到，点一下圆球可重新连接"
                    : "已取消连接「" + orb.name + "」");
            return;
        }
        if (serviceActive) {
            toast("正在协同中，请先停止当前协同再连接其他电脑");
            return;
        }
        connectFromRadar(orb);
    }

    /** 协同页雷达把圆球拖入本机：已连接的电脑展开协同页；其他情况沿用点按逻辑（连接 / 取消 / 断开）。 */
    private void onCollabRadarDrag(RadarView.Orb orb) {
        if (orb == null) return;
        DeviceTile rt = findTileForOrb(orb);
        if (rt != null && rt.peer) {
            showPeerDeviceDialog(rt);
            return;
        }
        boolean sameLive = serviceActive && connected && authed && orb.host.equals(host) && orb.port == port;
        if (sameLive) {
            switchTab(TAB_COLLAB);
            toast("已连接到「" + orb.name + "」");
            return;
        }
        onCollabRadarTap(orb);
    }

    /** 统一停止协同：断开时保留附近扫描结果，并把该电脑标记为「已断开」。 */
    private void stopCollabNow(boolean markDisconnected) {
        String oldHost = host;
        int oldPort = port;
        try {
            Intent stop = new Intent(this, CollabService.class);
            stop.setAction(CollabService.ACTION_STOP);
            startService(stop);
        } catch (Exception ignored) {
        }
        serviceActive = false;
        connected = false;
        authed = false;
        autoSendAfterPair = false;
        dismissPairDialog();
        if (markDisconnected && !TextUtils.isEmpty(oldHost)) disconnectedAddrs.add(addrKey(oldHost, oldPort));
        tvStatus.setText(markDisconnected ? "状态：已断开协同" : "状态：已停止协同");
        refreshToggle();
        refreshControlButton();
        refreshDevices();
        renderPairedDevices();
    }

    private void connectFromRadar(RadarView.Orb orb) {
        if (orb == null || TextUtils.isEmpty(orb.host)) return;
        host = orb.host;
        port = orb.port > 0 ? orb.port : Discovery.DEFAULT_PORT;
        disconnectedAddrs.remove(addrKey(host, port));
        renderPairedDevices();
        appendLog("雷达发起协同：" + orb.name + " · " + host + ":" + port);
        tvStatus.setText("状态：正在连接「" + orb.name + "」…（再次点击圆球可取消）");
        toast("正在连接「" + orb.name + "」…");
        refreshToggle();
        refreshDevices();
        if (!ControlAccessibilityService.isEnabled()) {
            new AlertDialog.Builder(this)
                    .setTitle("连接「" + orb.name + "」")
                    .setMessage("开启「光埠快传 · 电脑远程控制」后，电脑才能用鼠标点击、滑动和输入文字；不开也能只共享屏幕。")
                    .setPositiveButton("开启电脑控制", (d, w) -> openAccessibilitySettings())
                    .setNegativeButton("仅共享屏幕", (d, w) -> requestProjection())
                    .show();
            return;
        }
        requestProjection();
    }

    private void refreshControlButton() {
        if (btnControl == null) return;
        boolean ready = ControlAccessibilityService.isEnabled();
        if (ready) {
            btnControl.setText("电脑控制已开启 ✓（点击查看设置）");
        } else if (serviceActive) {
            btnControl.setText("电脑控制未开启 · 点此开启（否则只能看屏幕）");
        } else {
            btnControl.setText("开启电脑控制（无障碍设置）");
        }
    }

    /* ==================== 电脑直发文件：接收确认弹窗 + 进度/速度/剩余时间弹窗 ==================== */

    private static String fmtRateText(double bps) {
        if (bps < 1024) return String.format(Locale.US, "%.0f B/s", Math.max(0, bps));
        if (bps < 1024 * 1024) return String.format(Locale.US, "%.1f KB/s", bps / 1024.0);
        return String.format(Locale.US, "%.1f MB/s", bps / (1024.0 * 1024));
    }

    private static String fmtEtaText(long sec) {
        if (sec <= 1) return "不到 1 秒";
        if (sec < 60) return sec + " 秒";
        return (sec / 60) + " 分 " + (sec % 60) + " 秒";
    }

    /** 与鸿蒙端一致的浅天青白圆角弹窗卡片：去掉系统 AlertDialog 的方形白底板。 */
    private GradientDrawable dialogCardBg() {
        GradientDrawable bg = new GradientDrawable(GradientDrawable.Orientation.TOP_BOTTOM,
                new int[]{Color.parseColor("#FFFFFF"), Color.parseColor("#F7FBFF")});
        bg.setCornerRadius(dp(24));
        bg.setStroke(dp(1), Color.parseColor("#D3E7FF"));
        return bg;
    }

    private void styleDialogCard(AlertDialog dlg, LinearLayout box) {
        try {
            box.setBackground(dialogCardBg());
            Window w = dlg.getWindow();
            if (w != null) {
                w.setBackgroundDrawable(new ColorDrawable(Color.TRANSPARENT));
                WindowManager.LayoutParams lp = w.getAttributes();
                lp.width = (int) (getResources().getDisplayMetrics().widthPixels * 0.9f);
                lp.height = ViewGroup.LayoutParams.WRAP_CONTENT;
                w.setAttributes(lp);
                w.setDimAmount(0.46f);
            }
        } catch (Exception ignored) {
        }
    }

    private TextView dialogActionButton(String label, boolean primary) {        TextView b = new TextView(this);
        b.setText(label);
        b.setTextSize(14);
        b.setTypeface(Typeface.DEFAULT_BOLD);
        b.setGravity(Gravity.CENTER);
        b.setTextColor(Color.parseColor(primary ? "#FFFFFF" : "#1F5FBF"));
        b.setBackground(primary ? transferCardBg("#2F7BFF", "#2F7BFF") : transferCardBg("#EAF4FF", "#DCEBFF"));
        b.setClickable(true);
        b.setFocusable(true);
        return b;
    }

    /** 电脑还在按旧配对关系发文件，但手机端已经没有配对令牌（例如重装/清除数据）：明确提示重新配对，不再静默忽略。 */
    private void showPairingLostDialog(final String showName, final String ip, final int p, final String jobId) {
        if (isFinishing()) return;
        if (fileAskDialog != null && fileAskDialog.isShowing()) return;
        AlertDialog dlg = new AlertDialog.Builder(this)
                .setTitle("电脑「" + showName + "」想发送文件")
                .setMessage("但手机端没有与这台电脑的配对记录，无法建立端到端加密连接。\n\n点「手机端重新配对」后，手机会自动向这台电脑发起配对，电脑屏幕会自动弹出 6 位配对码，在手机上输入即可——全程不需要在电脑上点任何按钮。")
                .setPositiveButton("手机端重新配对", (d, w) -> {
                    declineFileInvite(ip, p, jobId);
                    startPairOnlyRepair(ip, p);
                })
                .setNegativeButton("忽略", (d, w) -> declineFileInvite(ip, p, jobId))
                .show();
        fileAskDialog = dlg;
        dlg.setOnDismissListener(d -> {
            if (fileAskDialog == dlg) fileAskDialog = null;
        });
        FileOfferNotifier.cancelPairingLost(this);
    }

    /** 手机端发起重新配对：不申请录屏权限，直接连接电脑的 /ws/app，电脑端页面会自动切到配对页并弹出 6 位配对码。 */
    private void startPairOnlyRepair(String ip, int p) {
        host = ip;
        port = p;
        switchTab(TAB_COLLAB);
        appendLog("手机端发起重新配对：连接 " + ip + ":" + p + "，电脑会自动弹出 6 位配对码，无需在电脑上操作");
        tvStatus.setText("状态：正在连接电脑并发起配对…");
        Intent start = new Intent(this, CollabService.class);
        start.setAction(CollabService.ACTION_PAIR_ONLY);
        start.putExtra(CollabService.EXTRA_HOST, host);
        start.putExtra(CollabService.EXTRA_PORT, port);
        serviceActive = true;
        connected = false;
        authed = false;
        try {
            startService(start);
        } catch (Exception e) {
            serviceActive = false;
            toast("无法发起配对：" + e.getMessage());
            return;
        }
        refreshToggle();
        refreshDevices();
        toast("电脑屏幕会自动显示 6 位配对码，在手机上输入即可");
    }

    private void showFileAskDialog(final String showName, final String ip, final int p,
                                   final int count, final long bytes, final String jobId) {
        if (isFinishing()) return;
        if ((fileAskDialog != null && fileAskDialog.isShowing())
                || (fileRecvDialog != null && fileRecvDialog.isShowing())) return;

        LinearLayout box = new LinearLayout(this);
        box.setOrientation(LinearLayout.VERTICAL);
        box.setPadding(dp(22), dp(20), dp(22), dp(18));

        TextView title = new TextView(this);
        title.setText("电脑「" + showName + "」想发送文件");
        title.setTextColor(Color.parseColor("#0F2A4D"));
        title.setTextSize(18);
        title.setTypeface(Typeface.DEFAULT_BOLD);
        box.addView(title);

        TextView desc = new TextView(this);
        StringBuilder sb = new StringBuilder();
        sb.append(count > 0 ? "共 " + count + " 个文件" : "电脑发来文件");
        if (bytes > 0) sb.append(" · 总大小 ").append(fmtBytes(bytes));
        sb.append("\n端到端加密传输，接收后保存到手机「下载/Lumferry」。");
        desc.setText(sb.toString());
        desc.setTextColor(Color.parseColor("#4B6587"));
        desc.setTextSize(13);
        desc.setLineSpacing(dp(3), 1f);
        LinearLayout.LayoutParams dlp = new LinearLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT);
        dlp.topMargin = dp(8);
        box.addView(desc, dlp);

        LinearLayout row = new LinearLayout(this);
        row.setOrientation(LinearLayout.HORIZONTAL);
        LinearLayout.LayoutParams rlp = new LinearLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT);
        rlp.topMargin = dp(18);
        box.addView(row, rlp);

        TextView ignore = dialogActionButton("忽略", false);
        LinearLayout.LayoutParams ilp = new LinearLayout.LayoutParams(0, dp(44), 1f);
        row.addView(ignore, ilp);

        TextView accept = dialogActionButton("接收", true);
        LinearLayout.LayoutParams alp = new LinearLayout.LayoutParams(0, dp(44), 1f);
        alp.leftMargin = dp(10);
        row.addView(accept, alp);

        final AlertDialog dlg = new AlertDialog.Builder(this).setView(box).create();
        dlg.setCancelable(false);
        ignore.setOnClickListener(v -> {
            dlg.dismiss();
            if (fileAskDialog == dlg) fileAskDialog = null;
            FileOfferNotifier.cancel(this);
            FileOfferNotifier.clearPending(this);
            appendLog("已忽略电脑「" + showName + "」发来的文件");
            toast("已忽略电脑「" + showName + "」发来的文件");
            declineFileInvite(ip, p, jobId);
        });
        accept.setOnClickListener(v -> {
            dlg.dismiss();
            if (fileAskDialog == dlg) fileAskDialog = null;
            FileOfferNotifier.cancel(this);
            FileOfferNotifier.clearPending(this);
            acceptFileReceive(showName, ip, p, count, bytes);
        });
        dlg.show();
        styleDialogCard(dlg, box);
        fileAskDialog = dlg;
    }

    /** 处理系统通知或「接收」快捷按钮带回来的文件邀请。 */
    private void handleFileOfferIntent(Intent intent) {
        if (intent == null) return;
        String offer = intent.getStringExtra(FileOfferNotifier.EXTRA_OFFER_JSON);
        if (TextUtils.isEmpty(offer)) return;
        pendingOfferIntentJson = offer;
        pendingOfferAcceptNow = intent.getBooleanExtra(FileOfferNotifier.EXTRA_ACCEPT_NOW, false);
        intent.removeExtra(FileOfferNotifier.EXTRA_OFFER_JSON);
        intent.removeExtra(FileOfferNotifier.EXTRA_ACCEPT_NOW);
        if (uiResumed) {
            deliverPendingFileOffer();
        }
    }

    /** 页面可见时弹出待处理的文件确认卡片；从通知「接收」进入则直接开始接收并显示进度。 */
    private void deliverPendingFileOffer() {
        if (!uiResumed || isFinishing()) return;
        String json = pendingOfferIntentJson;
        boolean acceptNow = pendingOfferAcceptNow;
        pendingOfferIntentJson = null;
        pendingOfferAcceptNow = false;
        if (TextUtils.isEmpty(json)) {
            json = FileOfferNotifier.consumePending(this);
            acceptNow = false;
        } else {
            FileOfferNotifier.clearPending(this);
        }
        if (TextUtils.isEmpty(json)) return;
        FileOfferNotifier.cancel(this);
        try {
            JSONObject o = new JSONObject(json);
            String pc = o.optString("pc", "电脑");
            String ip = o.optString("ip", "");
            int p = o.optInt("port", 0);
            int count = o.optInt("count", 0);
            long bytes = o.optLong("bytes", 0);
            String job = o.optString("job", "");
            if (TextUtils.isEmpty(ip) || p <= 0) return;
            if (acceptNow) {
                if (fileAskDialog != null && fileAskDialog.isShowing()) {
                    fileAskDialog.dismiss();
                    fileAskDialog = null;
                }
                appendLog("已从通知接收电脑「" + pc + "」发来的文件");
                acceptFileReceive(pc, ip, p, count, bytes);
            } else {
                showFileAskDialog(pc, ip, p, count, bytes, job);
            }
        } catch (Exception ignored) {
        }
    }

    private void declineFileInvite(final String ip, final int p, final String jobId) {
        if (TextUtils.isEmpty(jobId)) return;
        new Thread(() -> {
            HttpURLConnection conn = null;
            try {
                URL u = new URL("http://" + ip + ":" + p + "/api/app/decline");
                conn = (HttpURLConnection) u.openConnection();
                conn.setConnectTimeout(2500);
                conn.setReadTimeout(2500);
                conn.setRequestMethod("POST");
                conn.setDoOutput(true);
                conn.setRequestProperty("Content-Type", "application/json; charset=utf-8");
                String body = new JSONObject().put("job", jobId).toString();
                try (OutputStream os = conn.getOutputStream()) {
                    os.write(body.getBytes("UTF-8"));
                }
                conn.getResponseCode();
            } catch (Exception ignored) {
            } finally {
                if (conn != null) conn.disconnect();
            }
        }, "LumferryDecline").start();
    }

    private void acceptFileReceive(String showName, String ip, int p, int count, long bytes) {
        recvBatchActive = true;
        recvBatchEnded = false;
        recvBatchExpectedCount = Math.max(0, count);
        recvBatchTotalBytes = Math.max(0, bytes);
        recvBatchDoneCount = 0;
        recvBatchDoneBytes = 0;
        recvActiveFileId = -1;
        recvActiveName = "";
        recvActiveDone = 0;
        recvStartedAt = 0;
        recvLastAt = 0;
        recvLastBytes = 0;
        recvBps = 0;
        showRecvProgressDialog(showName);
        appendLog("已接受电脑「" + showName + "」发来的文件，正在建立加密连接…");
        Intent fi = new Intent(MainActivity.this, CollabService.class);
        fi.setAction(CollabService.ACTION_RECEIVE_FILES);
        fi.putExtra(CollabService.EXTRA_HOST, ip);
        fi.putExtra(CollabService.EXTRA_PORT, p);
        try {
            startService(fi);
        } catch (Exception e) {
            appendLog("启动文件接收服务失败：" + e.getMessage());
            toast("请回到光埠快传 App 保持前台后重试接收");
            finishRecvDialogError("无法启动接收服务，请保持 App 在前台后重试");
        }
    }

    private void showRecvProgressDialog(String showName) {
        if (fileRecvDialog != null && fileRecvDialog.isShowing()) {
            try { fileRecvDialog.dismiss(); } catch (Exception ignored) {}
        }
        fileRecvDialog = null;

        LinearLayout box = new LinearLayout(this);
        box.setOrientation(LinearLayout.VERTICAL);
        box.setPadding(dp(22), dp(20), dp(22), dp(18));

        fileRecvTitle = new TextView(this);
        fileRecvTitle.setText("正在连接「" + showName + "」…");
        fileRecvTitle.setTextColor(Color.parseColor("#0F2A4D"));
        fileRecvTitle.setTextSize(17);
        fileRecvTitle.setTypeface(Typeface.DEFAULT_BOLD);
        box.addView(fileRecvTitle);

        fileRecvSub = new TextView(this);
        fileRecvSub.setText("等待对方开始发送文件…");
        fileRecvSub.setTextColor(Color.parseColor("#4B6587"));
        fileRecvSub.setTextSize(13);
        fileRecvSub.setLineSpacing(dp(3), 1f);
        LinearLayout.LayoutParams slp = new LinearLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT);
        slp.topMargin = dp(8);
        box.addView(fileRecvSub, slp);

        fileRecvBar = new ProgressBar(this, null, android.R.attr.progressBarStyleHorizontal);
        fileRecvBar.setMax(100);
        fileRecvBar.setProgress(0);
        fileRecvBar.setProgressTintList(ColorStateList.valueOf(Color.parseColor("#2F7BFF")));
        fileRecvBar.setProgressBackgroundTintList(ColorStateList.valueOf(Color.parseColor("#DCEBFF")));
        LinearLayout.LayoutParams blp = new LinearLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, dp(8));
        blp.topMargin = dp(14);
        blp.bottomMargin = dp(10);
        box.addView(fileRecvBar, blp);

        fileRecvStats = new TextView(this);
        fileRecvStats.setText("正在建立端到端加密通道…");
        fileRecvStats.setTextColor(Color.parseColor("#6B82A0"));
        fileRecvStats.setTextSize(12);
        box.addView(fileRecvStats);

        fileRecvAction = dialogActionButton("后台接收", false);
        LinearLayout.LayoutParams al = new LinearLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, dp(44));
        al.topMargin = dp(16);
        box.addView(fileRecvAction, al);
        fileRecvAction.setOnClickListener(v -> {
            if (fileRecvDialog != null) fileRecvDialog.dismiss();
            fileRecvDialog = null;
            toast("文件继续在后台接收，进度可在通知栏查看");
        });

        final AlertDialog dlg = new AlertDialog.Builder(this).setView(box).create();
        dlg.setCancelable(false);
        dlg.show();
        styleDialogCard(dlg, box);
        fileRecvDialog = dlg;
    }

    private void refreshRecvDialogProgress(boolean force) {
        if (recvBatchEnded || fileRecvDialog == null || !fileRecvDialog.isShowing()) return;
        if (fileRecvBar == null || fileRecvSub == null || fileRecvStats == null) return;
        long now = System.currentTimeMillis();
        long agg = recvBatchDoneBytes + (recvActiveFileId >= 0 ? recvActiveDone : 0);
        long total = recvBatchTotalBytes;
        if (recvStartedAt == 0 && agg > 0) recvStartedAt = now;
        if (recvLastAt == 0) {
            recvLastAt = now;
            recvLastBytes = agg;
        } else {
            long dt = now - recvLastAt;
            if (dt >= 200) {
                double inst = (agg - recvLastBytes) * 1000.0 / dt;
                if (inst >= 0) recvBps = recvBps <= 0 ? inst : recvBps * 0.65 + inst * 0.35;
                recvLastAt = now;
                recvLastBytes = agg;
            }
        }
        double rate = recvBps;
        if (rate <= 0 && recvStartedAt > 0 && now > recvStartedAt && agg > 0) {
            rate = agg * 1000.0 / (now - recvStartedAt);
        }
        int pct = total > 0 ? (int) Math.max(0, Math.min(100, agg * 100 / total)) : 0;
        fileRecvBar.setProgress(pct);
        if (recvBatchExpectedCount > 1) {
            int idx = Math.min(recvBatchExpectedCount, recvBatchDoneCount + 1);
            fileRecvTitle.setText("正在接收文件 · 第 " + idx + "/" + recvBatchExpectedCount + " 个");
        } else {
            fileRecvTitle.setText("正在接收文件");
        }
        String sub = (recvActiveName.length() > 0 ? "「" + recvActiveName + "」 · " : "")
                + fmtBytes(agg) + " / " + (total > 0 ? fmtBytes(total) : "大小计算中") + " · " + pct + "%";
        fileRecvSub.setText(sub);
        if (agg <= 0) {
            fileRecvStats.setText("正在建立端到端加密通道，等待对方发送文件…");
        } else {
            String sp = rate > 1 ? fmtRateText(rate) : "计算中…";
            String eta;
            if (total > 0 && agg >= total) eta = "即将完成";
            else if (total > 0 && rate > 1) eta = fmtEtaText((long) Math.ceil((total - agg) / rate));
            else eta = "计算中…";
            fileRecvStats.setText("速度 " + sp + " · 剩余时间 " + eta);
        }
    }

    private void finishRecvDialogSuccess(int doneCount) {
        if (recvBatchEnded) return;
        recvBatchEnded = true;
        recvBatchActive = false;
        if (doneCount > 0) recvBatchDoneCount = doneCount;
        recvActiveFileId = -1;
        recvActiveName = "";
        if (fileRecvDialog == null || !fileRecvDialog.isShowing()) return;
        long now = System.currentTimeMillis();
        long elapsedMs = recvStartedAt > 0 ? Math.max(1, now - recvStartedAt) : 1;
        double avg = recvBatchTotalBytes > 0 ? recvBatchTotalBytes * 1000.0 / elapsedMs : 0;
        if (fileRecvTitle != null) fileRecvTitle.setText("✓ 接收完成");
        if (fileRecvSub != null) fileRecvSub.setText("已收到 " + recvBatchDoneCount + " 个文件 · 保存到手机「下载/Lumferry」");
        if (fileRecvStats != null) {
            fileRecvStats.setText(recvBatchTotalBytes > 0
                    ? "总大小 " + fmtBytes(recvBatchTotalBytes) + " · 平均速度 " + fmtRateText(avg) + " · 用时 " + fmtEtaText(Math.max(0, elapsedMs / 1000))
                    : "端到端加密传输已完成");
        }
        if (fileRecvBar != null) {
            fileRecvBar.setProgress(100);
            fileRecvBar.setProgressTintList(ColorStateList.valueOf(Color.parseColor("#12B76A")));
        }
        if (fileRecvAction != null) {
            fileRecvAction.setText("完成");
            fileRecvAction.setTextColor(Color.parseColor("#1F5FBF"));
            fileRecvAction.setBackground(transferCardBg("#EAF4FF", "#DCEBFF"));
            fileRecvAction.setOnClickListener(v -> {
                if (fileRecvDialog != null) fileRecvDialog.dismiss();
                fileRecvDialog = null;
            });
        }
    }

    private void finishRecvDialogError(String err) {
        if (recvBatchEnded) return;
        recvBatchEnded = true;
        recvBatchActive = false;
        recvActiveFileId = -1;
        recvActiveName = "";
        if (fileRecvDialog == null || !fileRecvDialog.isShowing()) return;
        if (fileRecvTitle != null) fileRecvTitle.setText("✕ 接收失败");
        if (fileRecvSub != null) fileRecvSub.setText(TextUtils.isEmpty(err) ? "传输未完成" : err);
        if (fileRecvStats != null) fileRecvStats.setText("请确认两台设备在同一 Wi-Fi，或让对方重新发送");
        if (fileRecvBar != null) {
            fileRecvBar.setProgressTintList(ColorStateList.valueOf(Color.parseColor("#E05656")));
        }
        if (fileRecvAction != null) {
            fileRecvAction.setText("关闭");
            fileRecvAction.setTextColor(Color.parseColor("#1F5FBF"));
            fileRecvAction.setBackground(transferCardBg("#EAF4FF", "#DCEBFF"));
            fileRecvAction.setOnClickListener(v -> {
                if (fileRecvDialog != null) fileRecvDialog.dismiss();
                fileRecvDialog = null;
            });
        }
    }

    private TransferCard createTransferCard() {
        TransferCard tc = new TransferCard();
        tc.card = new LinearLayout(this);
        tc.card.setOrientation(LinearLayout.VERTICAL);
        tc.card.setPadding(dp(12), dp(10), dp(12), dp(10));
        tc.card.setBackground(transferCardBg("#F4F9FF", "#DCEBFF"));
        LinearLayout.LayoutParams lp = new LinearLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT);
        lp.topMargin = dp(8);
        tc.card.setLayoutParams(lp);
        tc.title = new TextView(this);
        tc.title.setTextColor(Color.parseColor("#0F2A4D"));
        tc.title.setTextSize(13);
        tc.title.setTypeface(Typeface.DEFAULT_BOLD);
        tc.title.setSingleLine(true);
        tc.title.setEllipsize(TextUtils.TruncateAt.MIDDLE);
        tc.card.addView(tc.title);
        tc.sub = new TextView(this);
        tc.sub.setTextColor(Color.parseColor("#6B82A0"));
        tc.sub.setTextSize(11);
        tc.sub.setPadding(0, dp(3), 0, dp(6));
        tc.card.addView(tc.sub);
        tc.bar = new ProgressBar(this, null, android.R.attr.progressBarStyleHorizontal);
        tc.bar.setMax(100);
        tc.bar.setProgressTintList(ColorStateList.valueOf(Color.parseColor("#2F7BFF")));
        tc.bar.setProgressBackgroundTintList(ColorStateList.valueOf(Color.parseColor("#DCEBFF")));
        LinearLayout.LayoutParams blp = new LinearLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, dp(6));
        tc.card.addView(tc.bar, blp);
        return tc;
    }

    private GradientDrawable transferCardBg(String fill, String stroke) {
        GradientDrawable bg = new GradientDrawable();
        bg.setColor(Color.parseColor(fill));
        bg.setCornerRadius(dp(14));
        bg.setStroke(dp(1), Color.parseColor(stroke));
        return bg;
    }

    private static String fmtBytes(long v) {
        if (v < 1024) return v + " B";
        if (v < 1024 * 1024) return String.format(Locale.US, "%.1f KB", v / 1024.0);
        if (v < 1024L * 1024 * 1024) return String.format(Locale.US, "%.1f MB", v / (1024.0 * 1024));
        return String.format(Locale.US, "%.2f GB", v / (1024.0 * 1024 * 1024));
    }

    private void onTransferEvent(int id, String name, String dir, String state,
                                 long done, long total, String location, String error, String uri) {
        boolean out = "out".equals(dir);
        if (!out && "batch-done".equals(state)) {
            finishRecvDialogSuccess((int) done);
            return;
        }
        if (!out && "batch-failed".equals(state)) {
            finishRecvDialogError(error);
            return;
        }
        if (total > 0) transferTotals.put(id, total);
        Long knownTotal = transferTotals.get(id);
        long size = total > 0 ? total : (knownTotal == null ? 0 : knownTotal);
        TransferCard tc = transferCards.get(id);
        if (tc == null) {
            tc = createTransferCard();
            transferCards.put(id, tc);
            if (llTransfers != null) llTransfers.addView(tc.card, 0);
        }
        int pct = size > 0 ? (int) Math.max(0, Math.min(100, done * 100 / size)) : (("done".equals(state)) ? 100 : 0);
        if ("begin".equals(state)) {
            tc.title.setText((out ? "↑ 正在发送 · " : "↓ 正在接收文件 · ") + name);
            tc.sub.setText(size > 0 ? "大小 " + fmtBytes(size) + " · 端到端加密" : "端到端加密");
            tc.bar.setProgress(0);
            tc.bar.setProgressTintList(ColorStateList.valueOf(Color.parseColor("#2F7BFF")));
            tc.card.setBackground(transferCardBg("#F4F9FF", "#DCEBFF"));
            if (tvTransferHint != null) tvTransferHint.setText("正在传输：" + name);
            toast((out ? "开始发送文件：" : "正在接收文件：") + name);
            if (!out && recvBatchActive && !recvBatchEnded) {
                recvActiveFileId = id;
                recvActiveName = name;
                recvActiveDone = 0;
                if (recvBatchTotalBytes <= 0 && size > 0) recvBatchTotalBytes += size;
                if (recvStartedAt == 0) {
                    recvStartedAt = System.currentTimeMillis();
                    recvLastAt = 0;
                    recvLastBytes = 0;
                    recvBps = 0;
                }
                refreshRecvDialogProgress(true);
            }
        } else if ("progress".equals(state)) {
            tc.title.setText((out ? "↑ 正在发送 · " : "↓ 正在接收文件 · ") + name);
            String sizeText = size > 0
                    ? fmtBytes(done) + " / " + fmtBytes(size) + " · " + pct + "%"
                    : fmtBytes(done);
            long nowAt = System.currentTimeMillis();
            if (tc.lastAt == 0 || done < tc.lastDone) {
                tc.lastAt = nowAt;
                tc.lastDone = done;
                tc.bps = 0;
            } else {
                long dt = nowAt - tc.lastAt;
                if (dt >= 250) {
                    double inst = (done - tc.lastDone) * 1000.0 / dt;
                    if (inst >= 0) tc.bps = tc.bps <= 0 ? inst : tc.bps * 0.65 + inst * 0.35;
                    tc.lastAt = nowAt;
                    tc.lastDone = done;
                }
            }
            String extra = "";
            if (tc.bps > 1) {
                extra = " · " + fmtRateText(tc.bps);
                if (size > done) extra += " · 剩余 " + fmtEtaText((long) Math.ceil((size - done) / tc.bps));
            }
            tc.sub.setText(sizeText + extra + " · 端到端加密");
            tc.bar.setProgress(pct);
            if (tvTransferHint != null) tvTransferHint.setText((out ? "正在发送：" : "正在接收：") + name + " · " + pct + "%");
            if (!out && recvBatchActive && !recvBatchEnded && id == recvActiveFileId) {
                recvActiveDone = done;
                refreshRecvDialogProgress(false);
            }
        } else if ("done".equals(state)) {
            tc.title.setText((out ? "✓ 已发送到电脑 · " : "✓ 已收到文件 · ") + name);
            String detail = out ? "对方已保存" : "已保存到 下载/Lumferry";
            if (!TextUtils.isEmpty(location) && !out) detail = "已保存到 " + location;
            tc.sub.setText(detail);
            tc.bar.setProgress(100);
            tc.bar.setProgressTintList(ColorStateList.valueOf(Color.parseColor("#12B76A")));
            tc.card.setBackground(transferCardBg("#F1FBF5", "#BFE8CF"));
            if (!out && tvTransferHint != null) tvTransferHint.setText("最近收到：" + name);
            if (!out) {
                recordReceivedFile(name, location, uri, size);
                toast("已收到文件：" + name + "（已保存到 下载/Lumferry）");
            } else {
                toast("文件已发送到电脑：" + name);
            }
            if (!out && recvBatchActive && !recvBatchEnded && id == recvActiveFileId) {
                recvBatchDoneBytes += size;
                recvBatchDoneCount++;
                recvActiveFileId = -1;
                recvActiveName = "";
                recvActiveDone = 0;
                refreshRecvDialogProgress(true);
            }
        } else if ("failed".equals(state)) {
            tc.title.setText((out ? "✕ 发送失败 · " : "✕ 接收失败 · ") + name);
            tc.sub.setText(TextUtils.isEmpty(error) ? "传输未完成" : error);
            tc.bar.setProgressTintList(ColorStateList.valueOf(Color.parseColor("#E05656")));
            tc.card.setBackground(transferCardBg("#FFF5F5", "#F3C1C1"));
            if (tvTransferHint != null) tvTransferHint.setText("传输失败：" + name);
            toast((out ? "发送失败：" : "接收失败：") + name + (TextUtils.isEmpty(error) ? "" : " · " + error));
            if (!out && recvBatchActive && !recvBatchEnded) {
                finishRecvDialogError(TextUtils.isEmpty(error) ? "接收文件失败" : error);
            }
        }
    }

    private void recordReceivedFile(String name, String location, String uri, long size) {
        String nm = TextUtils.isEmpty(name) ? "文件" : name;
        String loc = location == null ? "" : location;
        boolean dup = false;
        for (int i = 0; i < Math.min(3, receivedFiles.size()); i++) {
            ReceivedFile f = receivedFiles.get(i);
            if (nm.equals(f.name) && loc.equals(f.location) && System.currentTimeMillis() - f.time < 8000) {
                dup = true;
                break;
            }
        }
        if (dup) return;
        receivedFiles.add(0, new ReceivedFile(nm, loc, uri, size, System.currentTimeMillis()));
        while (receivedFiles.size() > 80) receivedFiles.remove(receivedFiles.size() - 1);
        saveReceivedFiles();
        renderReceivedFiles();
    }

    private int dp(int v) {
        return Math.round(v * getResources().getDisplayMetrics().density);
    }

    private void selectDevice(String ip, int p, String label) {
        host = ip;
        port = p;
        disconnectedAddrs.remove(addrKey(ip, p));
        appendLog("已选择电脑：" + label);
        refreshToggle();
        refreshDevices();
    }

    private void refreshToggle() {
        if (btnToggle == null) return;
        if (serviceActive && host != null) {
            if (connected && authed) btnToggle.setText("停止协同（正在共享屏幕）");
            else if (connected) btnToggle.setText("停止协同（等待电脑配对…）");
            else btnToggle.setText("停止协同（正在连接/重连…）");
        } else {
            btnToggle.setText("开始协同（共享屏幕）");
        }
    }

    private void dismissPairDialog() {
        try {
            if (pairDialog != null && pairDialog.isShowing()) pairDialog.dismiss();
        } catch (Exception ignored) {
        }
        pairDialog = null;
    }

    private void toggleLog() {
        logExpanded = !logExpanded;
        if (tvLog != null) tvLog.setVisibility(logExpanded ? View.VISIBLE : View.GONE);
        if (tvLogToggle != null) tvLogToggle.setText(logExpanded ? "运行日志 · 点击收起 ▴" : "运行日志 · 点击展开 ▾");
    }

    private void renderPairedDevices() {
        if (llPaired == null) return;
        llPaired.removeAllViews();
        SharedPreferences sp = getSharedPreferences(PAIR_PREFS, MODE_PRIVATE);
        Map<String, ?> all = sp.getAll();
        List<String> addrs = new ArrayList<>();
        for (Map.Entry<String, ?> e : all.entrySet()) {
            String k = e.getKey();
            if (k != null && k.startsWith("token_") && e.getValue() instanceof String && !((String) e.getValue()).isEmpty()) {
                addrs.add(k.substring("token_".length()));
            }
        }
        Collections.sort(addrs);
        if (addrs.isEmpty()) {
            TextView empty = new TextView(this);
            empty.setText("还没有已配对电脑 · 首次连接并输入电脑上的 6 位配对码后，会自动记住并出现在这里");
            empty.setTextColor(Color.parseColor("#7A90AD"));
            empty.setTextSize(12);
            empty.setLineSpacing(dp(2), 1f);
            empty.setPadding(dp(4), dp(10), dp(4), dp(4));
            llPaired.addView(empty);
            return;
        }
        TextView head = new TextView(this);
        head.setText("已配对电脑 · 点按连接 / 再点断开");
        head.setTextColor(Color.parseColor("#5E7696"));
        head.setTextSize(12);
        head.setPadding(dp(2), dp(12), 0, dp(2));
        llPaired.addView(head);
        for (String addr : addrs) {
            int idx = addr.lastIndexOf(':');
            if (idx <= 0) continue;
            String h = addr.substring(0, idx).trim();
            int p = Discovery.DEFAULT_PORT;
            try {
                p = Integer.parseInt(addr.substring(idx + 1).trim());
            } catch (Exception ignored) {
            }
            String name = sp.getString("name_" + addr, "");
            if (TextUtils.isEmpty(name)) name = h;
            addPairedView(name, h, p);
        }
    }

    private void addPairedView(String name, final String h, final int p) {
        LinearLayout row = new LinearLayout(this);
        row.setOrientation(LinearLayout.HORIZONTAL);
        row.setGravity(Gravity.CENTER_VERTICAL);
        row.setPadding(dp(12), dp(11), dp(10), dp(11));
        GradientDrawable bg = new GradientDrawable();
        bg.setColor(Color.parseColor("#F7FBFF"));
        bg.setCornerRadius(dp(16));
        bg.setStroke(dp(1), Color.parseColor("#DCEBFF"));
        row.setBackground(bg);
        LinearLayout.LayoutParams rlp = new LinearLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT);
        rlp.topMargin = dp(8);
        row.setLayoutParams(rlp);

        TextView avatar = new TextView(this);
        avatar.setText("PC");
        avatar.setTextSize(12);
        avatar.setTypeface(Typeface.DEFAULT_BOLD);
        avatar.setTextColor(Color.parseColor("#2F7BFF"));
        avatar.setGravity(Gravity.CENTER);
        GradientDrawable abg = new GradientDrawable();
        abg.setShape(GradientDrawable.OVAL);
        abg.setColor(Color.parseColor("#EAF4FF"));
        avatar.setBackground(abg);
        row.addView(avatar, new LinearLayout.LayoutParams(dp(38), dp(38)));

        LinearLayout info = new LinearLayout(this);
        info.setOrientation(LinearLayout.VERTICAL);
        LinearLayout.LayoutParams ilp = new LinearLayout.LayoutParams(0, ViewGroup.LayoutParams.WRAP_CONTENT, 1f);
        ilp.leftMargin = dp(10);
        info.setLayoutParams(ilp);
        TextView tvName = new TextView(this);
        tvName.setText(name);
        tvName.setTextColor(Color.parseColor("#0F2A4D"));
        tvName.setTextSize(14);
        tvName.setTypeface(Typeface.DEFAULT_BOLD);
        tvName.setSingleLine(true);
        tvName.setEllipsize(TextUtils.TruncateAt.END);
        info.addView(tvName);
        boolean sameSession = serviceActive && h.equals(host) && p == port;
        boolean liveHere = sameSession && connected && authed;
        boolean off = !sameSession && isDisconnectedAddr(h, p);
        TextView tvAddr = new TextView(this);
        tvAddr.setText(liveHere ? (h + ":" + p + " · 协同中 · 端到端加密")
                : sameSession ? (h + ":" + p + " · 正在连接…")
                : off ? (h + ":" + p + " · 已断开，仍可被扫描到")
                : (h + ":" + p + " · 已记住，免配对"));
        tvAddr.setTextColor(Color.parseColor("#6B82A0"));
        tvAddr.setTextSize(11);
        info.addView(tvAddr);
        row.addView(info);

        TextView connect = makeMiniPill(liveHere ? "断开连接" : sameSession ? "取消连接" : off ? "重新连接" : "一键连接", true);
        connect.setLayoutParams(new LinearLayout.LayoutParams(ViewGroup.LayoutParams.WRAP_CONTENT, dp(36)));
        connect.setOnClickListener(v -> connectPaired(name, h, p));
        row.addView(connect);
        row.setOnClickListener(v -> connectPaired(name, h, p));
        llPaired.addView(row);
    }

    /** 已配对电脑一键连接：端口/令牌都已就绪，只差系统的屏幕采集授权。再次点按当前已连接电脑则断开/取消。 */
    private void connectPaired(String name, String h, int p) {
        boolean sameSession = serviceActive && h.equals(host) && p == port;
        if (sameSession) {
            boolean wasLive = connected && authed;
            stopCollabNow(wasLive);
            toast(wasLive ? "已断开与「" + name + "」的连接；设备仍可被附近扫描到，点一下可重新连接" : "已取消连接「" + name + "」");
            return;
        }
        if (serviceActive) {
            toast("正在协同中，请先停止当前协同再连接其他电脑");
            return;
        }
        host = h;
        port = p;
        disconnectedAddrs.remove(addrKey(h, p));
        appendLog("一键连接已配对电脑：" + name + " · " + h + ":" + p);
        tvStatus.setText("状态：正在连接已配对电脑「" + name + "」…");
        toast("正在连接「" + name + "」，请在系统弹窗确认共享屏幕");
        refreshDevices();
        renderPairedDevices();
        requestProjection();
    }

    /**
     * 从本机已有配对记录里挑选与当前文件邀请最相近的一条令牌用于迁移：
     * 电脑名完全一致 > 名称互相包含 > 同主机（端口变化）> 同 /24 网段（IP 变化）> 端口一致，最近保存的优先。
     * 返回 {token, 旧地址, 本机配对记录总数}；本机没有任何配对记录时返回 null。
     */
    private String[] recoverPairToken(SharedPreferences sp, String senderIp, int invitePort, String pcName) {
        String bestTok = "";
        String bestAddr = "";
        int bestScore = -1;
        long bestAt = -1L;
        int count = 0;
        String pcLower = pcName == null ? "" : pcName.trim().toLowerCase(Locale.US);
        for (Map.Entry<String, ?> e : sp.getAll().entrySet()) {
            String k = e.getKey();
            if (k == null || !k.startsWith("token_") || !(e.getValue() instanceof String)) continue;
            String tok = (String) e.getValue();
            if (TextUtils.isEmpty(tok)) continue;
            count++;
            String addr = k.substring("token_".length());
            int idx = addr.lastIndexOf(':');
            String h = idx > 0 ? addr.substring(0, idx).trim() : addr.trim();
            int pt = Discovery.DEFAULT_PORT;
            if (idx > 0) {
                try {
                    pt = Integer.parseInt(addr.substring(idx + 1).trim());
                } catch (Exception ignored) {
                }
            }
            String savedName = sp.getString("name_" + addr, "");
            String savedLower = savedName == null ? "" : savedName.trim().toLowerCase(Locale.US);
            int score = 0;
            if (!savedLower.isEmpty() && !pcLower.isEmpty()) {
                if (savedLower.equals(pcLower)) score += 1000;
                else if (savedLower.contains(pcLower) || pcLower.contains(savedLower)) score += 400;
            }
            if (!TextUtils.isEmpty(senderIp) && senderIp.equals(h)) score += 300;
            else if (sameSubnet24(senderIp, h)) score += 120;
            if (pt == invitePort) score += 80;
            long at = sp.getLong("saved_at_" + addr, 0L);
            if (score > bestScore || (score == bestScore && at > bestAt)) {
                bestScore = score;
                bestAt = at;
                bestTok = tok;
                bestAddr = addr;
            }
        }
        if (count == 0) return null;
        return new String[]{bestTok, bestAddr, String.valueOf(count)};
    }

    private static boolean sameSubnet24(String a, String b) {
        if (a == null || b == null) return false;
        a = a.trim();
        b = b.trim();
        if (a.isEmpty() || b.isEmpty()) return false;
        boolean la = a.startsWith("127."), lb = b.startsWith("127.");
        if (la || lb) return la && lb;
        int ia = a.lastIndexOf('.');
        int ib = b.lastIndexOf('.');
        if (ia <= 0 || ib <= 0) return false;
        return a.substring(0, ia).equals(b.substring(0, ib));
    }

    private void startInviteListener() {
        if (inviteRunning) return;
        inviteRunning = true;
        Thread t = new Thread(() -> {
            DatagramSocket s = null;
            try {
                s = new DatagramSocket(null);
                s.setReuseAddress(true);
                s.bind(new InetSocketAddress(INVITE_PORT));
                inviteSocket = s;
                byte[] buf = new byte[2048];
                while (inviteRunning) {
                    DatagramPacket pkt = new DatagramPacket(buf, buf.length);
                    try {
                        s.receive(pkt);
                    } catch (Exception e) {
                        if (!inviteRunning) break;
                        continue;
                    }
                    try {
                        String text = new String(pkt.getData(), pkt.getOffset(), pkt.getLength(), "UTF-8");
                        JSONObject o = new JSONObject(text);
                        if (!"lumferry-invite".equals(o.optString("t"))) continue;
                        final String ip = pkt.getAddress().getHostAddress();
                        int p = o.optInt("port", Discovery.DEFAULT_PORT);
                        final String pcName = o.optString("name", "电脑");
                        final String key = ip + ":" + p;
                        SharedPreferences sp = getSharedPreferences(PAIR_PREFS, MODE_PRIVATE);
                        String tok = sp.getString("token_" + key, "");
                        String savedName = sp.getString("name_" + key, "");
                        final boolean isFilesPurpose = "files".equals(o.optString("purpose", ""));
                        boolean migrated = false;
                        String migratedFrom = "";
                        String migratedTotal = "";
                        if (TextUtils.isEmpty(tok) && isFilesPurpose) {
                            // 电脑 IP/端口变化后，旧配对令牌可能还挂在旧地址下：从本机已有配对记录里挑最相近的一条迁移到当前地址。
                            // 只要本机有配对记录（哪怕有多台电脑/旧地址/改过电脑名），就不应该误报「需要重新配对」。
                            String[] rec = recoverPairToken(sp, ip, p, pcName);
                            if (rec != null && rec.length >= 3 && !TextUtils.isEmpty(rec[0])) {
                                String oldTok = rec[0];
                                migratedFrom = rec[1];
                                migratedTotal = rec[2];
                                tok = oldTok;
                                sp.edit().putString("token_" + key, oldTok)
                                        .putString("name_" + key, TextUtils.isEmpty(savedName) ? pcName : savedName)
                                        .apply();
                                if (TextUtils.isEmpty(savedName)) savedName = pcName;
                                migrated = true;
                            }
                        }
                        final boolean autoMigrated = migrated;
                        final String autoMigratedFrom = migratedFrom;
                        final String autoMigratedTotal = migratedTotal;
                        final String showName = TextUtils.isEmpty(savedName) ? pcName : savedName;
                        final boolean nearbyInvite = o.optBoolean("nearby", false) && o.optBoolean("start", false);
                        final boolean paired = !TextUtils.isEmpty(tok);
                        final boolean filesInvite = paired && isFilesPurpose;
                        final int filesCount = o.optInt("count", 0);
                        final long filesBytes = o.optLong("bytes", 0);
                        final String filesJob = o.optString("job", "");
                        if (!paired && !nearbyInvite) {
                            if (isFilesPurpose) {
                                final String pcLabel = showName;
                                runOnUiThread(() -> {
                                    appendLog("收到电脑「" + pcLabel + "」的文件邀请，但本机没有这台电脑的配对记录（来源 " + ip + ":" + p + "）");
                                    if (uiResumed) showPairingLostDialog(pcLabel, ip, p, filesJob);
                                });
                                if (!uiResumed) FileOfferNotifier.showPairingLost(MainActivity.this, pcLabel);
                            }
                            continue;
                        }
                        long now = System.currentTimeMillis();
                        if (key.equals(lastInviteKey) && now - lastInviteAt < 4000) continue;
                        lastInviteKey = key;
                        lastInviteAt = now;
                        runOnUiThread(() -> {
                            if (autoMigrated) {
                                appendLog("已从旧配对地址 " + autoMigratedFrom + " 恢复电脑「" + showName + "」的配对令牌（本机共 " + autoMigratedTotal + " 条已配对记录）");
                                renderPairedDevices();
                                refreshDevices();
                            }
                            if (serviceActive && connected && authed && ip.equals(host) && p == port) return;
                            if (serviceActive && connected && authed) return;
                            if (filesInvite) {
                                // 电脑拖文件到本机圆球/发送台直发：先确认，点「接收」后才经 /ws/transfer 加密收文件。
                                // App 在前台时直接弹圆角确认卡片；切到后台/锁屏时界面不可见，改为高优先级通知（带忽略/接收按钮）。
                                if (!uiResumed) {
                                    String offer = FileOfferNotifier.buildOffer(showName, ip, p, filesCount, filesBytes, filesJob);
                                    FileOfferNotifier.savePending(MainActivity.this, offer);
                                    FileOfferNotifier.show(MainActivity.this, offer);
                                    appendLog("后台收到电脑「" + showName + "」的文件邀请，已发送确认通知");
                                    return;
                                }
                                appendLog("收到电脑「" + showName + "」的文件邀请，已弹出确认卡片（" + ip + ":" + p + "）");
                                showFileAskDialog(showName, ip, p, filesCount, filesBytes, filesJob);
                                return;
                            }
                            toast("电脑「" + showName + "」邀请协同" + (paired ? "，正在连接…" : "，请确认共享屏幕授权"));
                            appendLog("收到电脑「" + showName + "」的协同邀请（" + ip + ":" + p + "）");
                            host = ip;
                            port = p;
                            refreshDevices();
                            switchTab(TAB_COLLAB);
                            if (!ControlAccessibilityService.isEnabled()) {
                                new AlertDialog.Builder(MainActivity.this)
                                        .setTitle("电脑「" + showName + "」邀请协同")
                                        .setMessage("开启电脑控制后电脑才能操作手机屏幕；不开也可以先只共享屏幕。")
                                        .setPositiveButton("开启电脑控制", (d, w) -> openAccessibilitySettings())
                                        .setNegativeButton("仅共享屏幕", (d, w) -> requestProjection())
                                        .show();
                            } else {
                                requestProjection();
                            }
                        });
                    } catch (Exception ignored) {
                    }
                }
            } catch (Exception e) {
                final String err = e.getMessage();
                runOnUiThread(() -> appendLog("协同邀请监听未启用：" + err));
            } finally {
                if (s != null) {
                    try {
                        s.close();
                    } catch (Exception ignored) {
                    }
                }
            }
        }, "LumferryInvite");
        t.setDaemon(true);
        t.start();
    }

    private void stopInviteListener() {
        inviteRunning = false;
        if (inviteSocket != null) {
            try {
                inviteSocket.close();
            } catch (Exception ignored) {
            }
            inviteSocket = null;
        }
    }

    private GradientDrawable digitBackground(boolean focused, boolean filled) {
        GradientDrawable bg = new GradientDrawable();
        bg.setColor(Color.parseColor(focused ? "#FFFFFF" : (filled ? "#EAF4FF" : "#F5F9FF")));
        bg.setCornerRadius(dp(14));
        bg.setStroke(dp(focused ? 2 : 1), Color.parseColor(focused ? "#2F7BFF" : (filled ? "#8FBEFF" : "#C9DEF8")));
        return bg;
    }

    private void showPairDialog(final String rid, final String msg, final String error) {
        dismissPairDialog();
        LinearLayout box = new LinearLayout(this);
        box.setOrientation(LinearLayout.VERTICAL);
        box.setGravity(Gravity.CENTER_HORIZONTAL);
        box.setPadding(dp(14), dp(6), dp(14), dp(4));

        TextView tvTitle = new TextView(this);
        tvTitle.setText("输入配对码");
        tvTitle.setTextColor(Color.parseColor("#14315C"));
        tvTitle.setTextSize(22);
        tvTitle.setTypeface(Typeface.DEFAULT_BOLD);
        tvTitle.setGravity(Gravity.CENTER);
        box.addView(tvTitle);

        TextView tvMsg = new TextView(this);
        tvMsg.setText(TextUtils.isEmpty(msg) ? "请输入电脑屏幕显示的 6 位配对码完成首次配对。" : msg);
        tvMsg.setTextColor(Color.parseColor("#526B8C"));
        tvMsg.setTextSize(13);
        tvMsg.setGravity(Gravity.CENTER);
        tvMsg.setLineSpacing(dp(2), 1f);
        LinearLayout.LayoutParams mlp = new LinearLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT);
        mlp.topMargin = dp(6);
        box.addView(tvMsg, mlp);

        LinearLayout row = new LinearLayout(this);
        row.setOrientation(LinearLayout.HORIZONTAL);
        row.setGravity(Gravity.CENTER);
        LinearLayout.LayoutParams rlp = new LinearLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT);
        rlp.topMargin = dp(18);
        box.addView(row, rlp);

        final EditText[] boxes = new EditText[6];
        final boolean[] guard = new boolean[]{false};
        for (int i = 0; i < 6; i++) {
            final int idx = i;
            EditText et = new EditText(this);
            et.setInputType(InputType.TYPE_CLASS_NUMBER);
            et.setSingleLine(true);
            et.setGravity(Gravity.CENTER);
            et.setTextSize(26);
            et.setTypeface(Typeface.DEFAULT_BOLD);
            et.setTextColor(Color.parseColor("#14315C"));
            et.setPadding(0, 0, 0, 0);
            et.setIncludeFontPadding(false);
            et.setBackground(digitBackground(false, false));
            LinearLayout.LayoutParams lp = new LinearLayout.LayoutParams(dp(40), dp(56));
            lp.leftMargin = dp(4);
            lp.rightMargin = dp(4);
            et.setLayoutParams(lp);
            et.setOnFocusChangeListener((v, hasFocus) -> {
                if (!guard[0]) et.setBackground(digitBackground(hasFocus, et.getText().length() > 0));
            });
            et.setOnKeyListener((v, keyCode, event) -> {
                if (event.getAction() == KeyEvent.ACTION_DOWN && keyCode == KeyEvent.KEYCODE_DEL
                        && et.getText().length() == 0 && idx > 0) {
                    EditText prev = boxes[idx - 1];
                    prev.setText("");
                    prev.requestFocus();
                    return true;
                }
                return false;
            });
            et.addTextChangedListener(new TextWatcher() {
                @Override
                public void beforeTextChanged(CharSequence s, int start, int count, int after) {
                }

                @Override
                public void onTextChanged(CharSequence s, int start, int before, int count) {
                }

                @Override
                public void afterTextChanged(Editable e) {
                    if (guard[0]) return;
                    String digits = e.toString().replaceAll("\\D", "");
                    if (digits.length() > 1) {
                        guard[0] = true;
                        int pos = idx;
                        for (int k = 0; k < digits.length() && pos < 6; k++, pos++) {
                            boxes[pos].setText(String.valueOf(digits.charAt(k)));
                        }
                        guard[0] = false;
                        int focus = Math.min(5, pos);
                        boxes[focus].requestFocus();
                        for (int k = 0; k < 6; k++) {
                            boxes[k].setBackground(digitBackground(boxes[k].isFocused(), boxes[k].getText().length() > 0));
                        }
                        return;
                    }
                    if (digits.isEmpty() && e.length() > 0) {
                        guard[0] = true;
                        et.setText("");
                        guard[0] = false;
                        return;
                    }
                    et.setBackground(digitBackground(et.hasFocus(), !digits.isEmpty()));
                    if (digits.length() == 1 && idx < 5) boxes[idx + 1].requestFocus();
                }
            });
            boxes[i] = et;
            row.addView(et);
        }

        final TextView tvErr = new TextView(this);
        tvErr.setTextColor(Color.parseColor("#B42318"));
        tvErr.setTextSize(13);
        tvErr.setGravity(Gravity.CENTER);
        LinearLayout.LayoutParams elp = new LinearLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT);
        elp.topMargin = dp(10);
        if (!TextUtils.isEmpty(error)) tvErr.setText(error);
        box.addView(tvErr, elp);

        AlertDialog.Builder b = new AlertDialog.Builder(this);
        b.setView(box);
        b.setCancelable(false);
        b.setPositiveButton("配对", null);
        b.setNegativeButton("取消", (d, w) -> {
            Intent stop = new Intent(MainActivity.this, CollabService.class);
            stop.setAction(CollabService.ACTION_STOP);
            startService(stop);
            serviceActive = false;
            connected = false;
            authed = false;
            autoSendAfterPair = false;
            tvStatus.setText("状态：已停止协同");
            refreshToggle();
            refreshDevices();
        });
        final AlertDialog dlg = b.create();
        dlg.setCanceledOnTouchOutside(false);
        dlg.setOnShowListener(d -> {
            dlg.getButton(AlertDialog.BUTTON_POSITIVE).setOnClickListener(v -> {
                StringBuilder sb = new StringBuilder();
                for (EditText box1 : boxes) sb.append(box1.getText().toString().trim());
                String code = sb.toString();
                if (!code.matches("\\d{6}")) {
                    tvErr.setText("请输入完整的 6 位数字配对码");
                    for (int k = 0; k < 6; k++) {
                        if (boxes[k].getText().length() == 0) {
                            boxes[k].requestFocus();
                            break;
                        }
                    }
                    return;
                }
                Intent i = new Intent(MainActivity.this, CollabService.class);
                i.setAction(CollabService.ACTION_PAIR_CODE);
                i.putExtra(CollabService.EXTRA_PAIR_RID, rid == null ? "" : rid);
                i.putExtra(CollabService.EXTRA_PAIR_CODE_VALUE, code);
                startService(i);
                appendLog("已提交配对码，等待电脑确认…");
                dlg.dismiss();
            });
        });
        dlg.show();
        try {
            if (dlg.getWindow() != null) dlg.getWindow().setSoftInputMode(WindowManager.LayoutParams.SOFT_INPUT_STATE_ALWAYS_VISIBLE);
        } catch (Exception ignored) {
        }
        boxes[0].requestFocus();
        pairDialog = dlg;
    }

    private void onToggleClick() {
        if (!serviceActive) {
            if (TextUtils.isEmpty(host)) {
                toast("请先点按附近的电脑图标，或手动输入电脑 IP");
                return;
            }
            disconnectedAddrs.remove(addrKey(host, port));
            refreshDevices();
            renderPairedDevices();
            if (!ControlAccessibilityService.isEnabled()) {
                new AlertDialog.Builder(this)
                        .setTitle("开启电脑控制")
                        .setMessage("不开无障碍也能单向共享屏幕；开启「光埠快传 · 电脑远程控制」后，电脑才能点击、滑动、输入文字。现在去开启吗？")
                        .setPositiveButton("去开启", (d, w) -> openAccessibilitySettings())
                        .setNegativeButton("仅共享屏幕", (d, w) -> requestProjection())
                        .show();
                return;
            }
            requestProjection();
        } else {
            boolean wasLive = connected && authed;
            stopCollabNow(wasLive);
        }
    }

    private void openAccessibilitySettings() {
        try {
            Intent i = new Intent(Settings.ACTION_ACCESSIBILITY_SETTINGS);
            i.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK);
            startActivity(i);
            Toast.makeText(this, "请在无障碍列表中找到「光埠快传 · 电脑远程控制」并开启", Toast.LENGTH_LONG).show();
        } catch (Exception e) {
            toast("无法打开无障碍设置：" + e.getMessage());
        }
    }

    private void requestProjection() {
        MediaProjectionManager mpm = (MediaProjectionManager) getSystemService(Context.MEDIA_PROJECTION_SERVICE);
        if (mpm == null) {
            toast("系统不支持屏幕采集");
            return;
        }
        startActivityForResult(mpm.createScreenCaptureIntent(), REQ_PROJECTION);
    }

    @Override
    protected void onActivityResult(int requestCode, int resultCode, Intent data) {
        super.onActivityResult(requestCode, resultCode, data);
        if (requestCode == REQ_PICK_FILES) {
            if (resultCode != RESULT_OK || data == null) return;
            ArrayList<Uri> uris = new ArrayList<>();
            try {
                ClipData clip = data.getClipData();
                if (clip != null) {
                    for (int i = 0; i < clip.getItemCount(); i++) {
                        Uri u = clip.getItemAt(i).getUri();
                        if (u != null) uris.add(u);
                    }
                } else if (data.getData() != null) {
                    uris.add(data.getData());
                }
            } catch (Exception e) {
                toast("读取所选文件失败：" + e.getMessage());
                return;
            }
            if (uris.isEmpty()) {
                toast("没有选择文件");
                return;
            }
            int added = 0;
            for (Uri u : uris) {
                if (addPendingUri(u)) added++;
            }
            renderPending();
            if (added > 0) {
                switchTab(TAB_SEND);
                toast("已加入 " + added + " 个文件到发送台，点击电脑图标即可发送");
            }
            return;
        }
        if (requestCode != REQ_PROJECTION) return;
        if (resultCode != RESULT_OK || data == null) {
            toast("已取消屏幕共享");
            appendLog("用户取消了屏幕共享授权");
            autoSendAfterPair = false;
            if (!serviceActive) {
                tvStatus.setText("状态：未连接");
                refreshToggle();
                refreshDevices();
                renderPairedDevices();
            }
            return;
        }
        if (TextUtils.isEmpty(host)) {
            toast("请先选择电脑");
            autoSendAfterPair = false;
            return;
        }
        Intent start = new Intent(this, CollabService.class);
        start.setAction(CollabService.ACTION_START);
        start.putExtra(CollabService.EXTRA_HOST, host);
        start.putExtra(CollabService.EXTRA_PORT, port);
        start.putExtra(CollabService.EXTRA_RESULT_CODE, resultCode);
        start.putExtra(CollabService.EXTRA_RESULT_DATA, data);
        serviceActive = true;
        connected = false;
        authed = false;
        tvStatus.setText("状态：正在启动协同…");
        refreshToggle();
        refreshDevices();
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            startForegroundService(start);
        } else {
            startService(start);
        }
    }

    private void appendLog(String line) {
        if (line == null || line.isEmpty()) return;
        logBuf.insert(0, line + "\n");
        if (logBuf.length() > 1600) logBuf.setLength(1600);
        tvLog.setText(logBuf.toString().trim());
    }

    private void toast(String s) {
        Toast.makeText(this, s, Toast.LENGTH_SHORT).show();
    }

    private void refreshDeviceName() {
        if (tvDeviceName == null) return;
        tvDeviceName.setText("✎ " + DeviceProfile.displayName(this));
        tvDeviceName.setContentDescription("本机名称，点击修改");
    }

    /** 修改本机名称：保存后刷新雷达广播（Presence），并向正在协同的电脑推加密 rename 消息。 */
    private void showRenameDialog() {
        final EditText input = new EditText(this);
        input.setSingleLine(true);
        input.setFilters(new InputFilter[]{new InputFilter.LengthFilter(DeviceProfile.MAX_NAME_LEN)});
        input.setHint("例如：我的 Mate 60 Pro");
        input.setText(DeviceProfile.displayName(this));
        input.setSelection(input.getText().length());
        int pad = Math.round(18 * getResources().getDisplayMetrics().density);
        LinearLayout box = new LinearLayout(this);
        box.setPadding(pad, pad / 2, pad, 0);
        box.addView(input, new LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT));
        new AlertDialog.Builder(this)
                .setTitle("修改本机名称")
                .setMessage("改名后电脑端雷达圆球、协同窗口和已配对列表都会同步显示新名称；留空保存可恢复默认名称。")
                .setView(box)
                .setNegativeButton("取消", null)
                .setPositiveButton("保存", (d, w) -> {
                    String name = DeviceProfile.save(this, input.getText().toString());
                    refreshDeviceName();
                    Presence.refreshHello();
                    CollabService.onLocalNameChanged();
                    appendLog("本机名称已改为「" + name + "」");
                    toast("本机名称已改为「" + name + "」");
                }).show();
    }

    private void startNearbyUiTicker() {
        if (nearbyUiHandler == null) return;
        if (nearbyUiTicker != null) nearbyUiHandler.removeCallbacks(nearbyUiTicker);
        nearbyUiTicker = new Runnable() {
            @Override
            public void run() {
                refreshNearbyPrivacyCard();
                if (nearbyUiHandler != null) nearbyUiHandler.postDelayed(this, 2500);
            }
        };
        nearbyUiHandler.postDelayed(nearbyUiTicker, 1200);
    }

    private void stopNearbyUiTicker() {
        if (nearbyUiHandler != null && nearbyUiTicker != null) {
            nearbyUiHandler.removeCallbacks(nearbyUiTicker);
        }
        nearbyUiTicker = null;
    }

    @Override
    protected void onStart() {
        super.onStart();
        Presence.acquire(this, "ui");
        PeerNet.start(getApplicationContext(), ensurePeerListener());
        refreshNearbyPrivacyCard();
        autoScan();
    }

    @Override
    protected void onStop() {
        PeerNet.stop();
        Presence.release("ui");
        super.onStop();
    }

    @Override
    protected void onResume() {
        super.onResume();
        uiResumed = true;
        refreshNotificationPermissionUi();
        FileOfferNotifier.cancelPairingLost(this);
        refreshDeviceName();
        renderPairedDevices();
        refreshDevices();
        refreshControlButton();
        refreshNearbyPrivacyCard();
        startNearbyUiTicker();
        renderPending();
        renderReceivedFiles();
        autoScan();
        deliverPendingFileOffer();
    }

    @Override
    protected void onPause() {
        uiResumed = false;
        stopNearbyUiTicker();
        super.onPause();
    }

    @Override
    protected void onNewIntent(Intent intent) {
        super.onNewIntent(intent);
        setIntent(intent);
        handleShareIntent(intent);
        handleFileOfferIntent(intent);
    }

    @Override
    protected void onDestroy() {
        stopNearbyUiTicker();
        stopInviteListener();
        dismissPairDialog();
        try {
            if (fileAskDialog != null) fileAskDialog.dismiss();
        } catch (Exception ignored) {
        }
        fileAskDialog = null;
        try {
            if (fileRecvDialog != null) fileRecvDialog.dismiss();
        } catch (Exception ignored) {
        }
        fileRecvDialog = null;
        try {
            if (peerAskDialog != null) peerAskDialog.dismiss();
        } catch (Exception ignored) {
        }
        peerAskDialog = null;
        PeerNet.stop();
        Presence.setListener(null);
        Presence.release("ui");
        try {
            unregisterReceiver(stateReceiver);
        } catch (Exception ignored) {
        }
        try {
            if (linkReceiver != null) unregisterReceiver(linkReceiver);
        } catch (Exception ignored) {
        }
        try {
            if (pairReceiver != null) unregisterReceiver(pairReceiver);
        } catch (Exception ignored) {
        }
        try {
            if (transferReceiver != null) unregisterReceiver(transferReceiver);
        } catch (Exception ignored) {
        }
        try {
            if (controlReceiver != null) unregisterReceiver(controlReceiver);
        } catch (Exception ignored) {
        }
        super.onDestroy();
    }
}
