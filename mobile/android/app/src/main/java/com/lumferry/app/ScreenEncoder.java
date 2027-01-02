package com.lumferry.app;

import android.content.Context;
import android.graphics.Rect;
import android.hardware.display.DisplayManager;
import android.hardware.display.VirtualDisplay;
import android.media.MediaCodec;
import android.media.MediaCodecInfo;
import android.media.MediaFormat;
import android.media.projection.MediaProjection;
import android.os.Build;
import android.os.Bundle;
import android.util.Log;
import android.view.Display;
import android.view.Surface;
import android.view.WindowManager;

import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.nio.ByteBuffer;
import java.util.concurrent.atomic.AtomicBoolean;

/**
 * 使用 MediaProjection + MediaCodec Surface 输入采集屏幕 H.264。
 * 输出 Annex-B 配置帧（SPS/PPS）与普通帧，交给 CollabService 发给电脑。
 */
public final class ScreenEncoder {
    private static final String TAG = "LumferryEncoder";

    public interface Sink {
        void onConfig(byte[] annexB);
        void onFrame(byte[] annexB, long ptsMs, boolean keyFrame);
    }

    private final Sink sink;
    private MediaProjection projection;
    private VirtualDisplay virtualDisplay;
    private MediaCodec codec;
    private Surface inputSurface;
    private Thread thread;
    private final AtomicBoolean running = new AtomicBoolean(false);
    private volatile int width = 720;
    private volatile int height = 1280;
    private volatile boolean configSent = false;
    /** 最近一次 SPS/PPS 配置帧（Annex-B）：电脑重连、页面刷新或请求重置视频时原样重发。 */
    private volatile byte[] configCache;

    public ScreenEncoder(Sink sink) {
        this.sink = sink;
    }

    public int getWidth() {
        return width;
    }

    public int getHeight() {
        return height;
    }

    public boolean isRunning() {
        return running.get();
    }

    public void start(Context ctx, MediaProjection mp) throws IOException {
        if (running.get()) return;
        projection = mp;
        int[] real = realScreenSize(ctx);
        int sw = real[0], sh = real[1];
        // 短边缩放到 720，长边按比例取偶数（1080x2400 -> 720x1600）。
        double scale = 720.0 / Math.min(sw, sh);
        int tw = even((int) Math.round(sw * scale));
        int th = even((int) Math.round(sh * scale));
        if (Math.max(tw, th) > 1600) {
            double s2 = 1600.0 / Math.max(tw, th);
            tw = even((int) Math.round(tw * s2));
            th = even((int) Math.round(th * s2));
        }
        width = Math.max(2, tw);
        height = Math.max(2, th);

        MediaFormat fmt = MediaFormat.createVideoFormat(MediaFormat.MIMETYPE_VIDEO_AVC, width, height);
        fmt.setInteger(MediaFormat.KEY_COLOR_FORMAT, MediaCodecInfo.CodecCapabilities.COLOR_FormatSurface);
        fmt.setInteger(MediaFormat.KEY_BIT_RATE, 8_000_000);
        fmt.setInteger(MediaFormat.KEY_FRAME_RATE, 30);
        fmt.setInteger(MediaFormat.KEY_I_FRAME_INTERVAL, 1);
        fmt.setInteger(MediaFormat.KEY_PROFILE, MediaCodecInfo.CodecProfileLevel.AVCProfileBaseline);
        fmt.setInteger(MediaFormat.KEY_LEVEL, MediaCodecInfo.CodecProfileLevel.AVCLevel41);
        fmt.setInteger(MediaFormat.KEY_BITRATE_MODE, MediaCodecInfo.EncoderCapabilities.BITRATE_MODE_VBR);
        // 让编码器把 SPS/PPS 前置到每个 IDR 关键帧：即使电脑端错过独立配置帧、换了页面或网络抖动丢包，
        // WebCodecs 拿到关键帧也能独立解码（部分老编码器不识别该键，忽略即可）。
        try {
            fmt.setInteger("prepend-sps-pps-to-idr-frames", 1);
        } catch (Exception ignored) {
        }

        codec = MediaCodec.createEncoderByType(MediaFormat.MIMETYPE_VIDEO_AVC);
        try {
            codec.configure(fmt, null, null, MediaCodec.CONFIGURE_FLAG_ENCODE);
        } catch (MediaCodec.CodecException e) {
            // 部分硬件/软件编码器（如 OMX.google.h264.encoder）不支持把 SPS/PPS 前置到每个 IDR：
            // ACodec 会直接让 configure 失败（err -1010）。此时退回不带该键的格式，
            // 由独立的配置帧 + configCache 重发来保证电脑端拿到 SPS/PPS。
            Log.w(TAG, "encoder rejected prepend-sps-pps-to-idr-frames, retrying plain format", e);
            try {
                codec.release();
            } catch (Exception ignored) {
            }
            MediaFormat plain = MediaFormat.createVideoFormat(MediaFormat.MIMETYPE_VIDEO_AVC, width, height);
            plain.setInteger(MediaFormat.KEY_COLOR_FORMAT, MediaCodecInfo.CodecCapabilities.COLOR_FormatSurface);
            plain.setInteger(MediaFormat.KEY_BIT_RATE, 8_000_000);
            plain.setInteger(MediaFormat.KEY_FRAME_RATE, 30);
            plain.setInteger(MediaFormat.KEY_I_FRAME_INTERVAL, 1);
            plain.setInteger(MediaFormat.KEY_PROFILE, MediaCodecInfo.CodecProfileLevel.AVCProfileBaseline);
            plain.setInteger(MediaFormat.KEY_LEVEL, MediaCodecInfo.CodecProfileLevel.AVCLevel41);
            plain.setInteger(MediaFormat.KEY_BITRATE_MODE, MediaCodecInfo.EncoderCapabilities.BITRATE_MODE_VBR);
            codec = MediaCodec.createEncoderByType(MediaFormat.MIMETYPE_VIDEO_AVC);
            codec.configure(plain, null, null, MediaCodec.CONFIGURE_FLAG_ENCODE);
        }
        inputSurface = codec.createInputSurface();
        codec.start();

        float density = ctx.getResources().getDisplayMetrics().density;
        virtualDisplay = projection.createVirtualDisplay(
                "LumferryScreen", width, height, Math.round(density * 160),
                DisplayManager.VIRTUAL_DISPLAY_FLAG_AUTO_MIRROR,
                inputSurface, null, null);
        running.set(true);
        configSent = false;
        thread = new Thread(this::encodeLoop, "LumferryEncoder");
        thread.start();
        Log.i(TAG, "encoder started " + width + "x" + height);
    }

    private static int even(int v) {
        return (v / 2) * 2;
    }

    private static int[] realScreenSize(Context ctx) {
        WindowManager wm = (WindowManager) ctx.getSystemService(Context.WINDOW_SERVICE);
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
            Rect r = wm.getMaximumWindowMetrics().getBounds();
            if (r.width() > 0 && r.height() > 0) return new int[]{r.width(), r.height()};
        }
        Display d = wm.getDefaultDisplay();
        android.util.DisplayMetrics dm = new android.util.DisplayMetrics();
        d.getRealMetrics(dm);
        if (dm.widthPixels <= 0) return new int[]{1080, 2400};
        return new int[]{dm.widthPixels, dm.heightPixels};
    }

    private void encodeLoop() {
        MediaCodec.BufferInfo info = new MediaCodec.BufferInfo();
        try {
            while (running.get()) {
                int idx = codec.dequeueOutputBuffer(info, 10_000);
                if (idx == MediaCodec.INFO_TRY_AGAIN_LATER) continue;
                if (idx == MediaCodec.INFO_OUTPUT_FORMAT_CHANGED) {
                    emitConfigFromFormat(codec.getOutputFormat());
                    continue;
                }
                if (idx < 0) continue;
                ByteBuffer out = codec.getOutputBuffer(idx);
                if (out != null && info.size > 0) {
                    out.position(info.offset);
                    out.limit(info.offset + info.size);
                    byte[] data = new byte[info.size];
                    out.get(data);
                    boolean cfg = (info.flags & MediaCodec.BUFFER_FLAG_CODEC_CONFIG) != 0;
                    long ptsMs = info.presentationTimeUs / 1000L;
                    if (cfg) {
                        configCache = data.clone();
                        if (!configSent) {
                            configSent = true;
                            sink.onConfig(data);
                        }
                    } else if ((info.flags & MediaCodec.BUFFER_FLAG_KEY_FRAME) != 0) {
                        sink.onFrame(data, ptsMs, true);
                    } else {
                        sink.onFrame(data, ptsMs, false);
                    }
                }
                codec.releaseOutputBuffer(idx, false);
            }
        } catch (Exception e) {
            Log.e(TAG, "encode loop error", e);
        }
    }

    private void emitConfigFromFormat(MediaFormat format) throws IOException {
        ByteBuffer csd0 = format.getByteBuffer("csd-0");
        ByteBuffer csd1 = format.getByteBuffer("csd-1");
        if (csd0 == null && csd1 == null) return;
        ByteArrayOutputStream bos = new ByteArrayOutputStream();
        appendAnnexB(bos, csd0);
        appendAnnexB(bos, csd1);
        byte[] cfg = bos.toByteArray();
        if (cfg.length > 0) {
            configCache = cfg.clone();
            configSent = true;
            sink.onConfig(cfg);
        }
    }

    /** 重发缓存的 SPS/PPS 配置帧（电脑重连 / 刷新页面 / 请求重置视频时调用）。线程安全，无缓存时直接忽略。 */
    public void resendConfig() {
        byte[] cfg = configCache;
        if (cfg == null || cfg.length == 0 || !running.get()) return;
        try {
            sink.onConfig(cfg);
        } catch (Exception e) {
            Log.w(TAG, "resendConfig failed: " + e.getMessage());
        }
    }

    private static void appendAnnexB(ByteArrayOutputStream bos, ByteBuffer buf) {
        if (buf == null) return;
        ByteBuffer d = buf.duplicate();
        if (d.remaining() <= 0) return;
        byte[] b = new byte[d.remaining()];
        d.get(b);
        boolean hasStart = (b.length >= 4 && b[0] == 0 && b[1] == 0 && b[2] == 0 && b[3] == 1)
                || (b.length >= 3 && b[0] == 0 && b[1] == 0 && b[2] == 1);
        if (!hasStart) {
            bos.write(0);
            bos.write(0);
            bos.write(0);
            bos.write(1);
        }
        bos.write(b, 0, b.length);
    }

    public void requestKeyFrame() {
        MediaCodec c = codec;
        if (c == null || !running.get()) return;
        try {
            Bundle b = new Bundle();
            b.putInt(MediaCodec.PARAMETER_KEY_REQUEST_SYNC_FRAME, 0);
            c.setParameters(b);
        } catch (Exception e) {
            Log.w(TAG, "requestKeyFrame failed: " + e.getMessage());
        }
    }

    public void stop() {
        running.set(false);
        VirtualDisplay vd = virtualDisplay;
        virtualDisplay = null;
        if (vd != null) {
            try {
                vd.release();
            } catch (Exception ignored) {
            }
        }
        Thread t = thread;
        thread = null;
        if (t != null && t != Thread.currentThread()) {
            try {
                t.join(600);
            } catch (InterruptedException ignored) {
            }
        }
        MediaCodec c = codec;
        codec = null;
        if (c != null) {
            try {
                c.stop();
            } catch (Exception ignored) {
            }
            try {
                c.release();
            } catch (Exception ignored) {
            }
        }
        Surface s = inputSurface;
        inputSurface = null;
        if (s != null) {
            try {
                s.release();
            } catch (Exception ignored) {
            }
        }
    }
}