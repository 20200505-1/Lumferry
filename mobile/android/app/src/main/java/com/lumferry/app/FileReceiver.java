package com.lumferry.app;

import android.content.ContentValues;
import android.content.Context;
import android.net.Uri;
import android.os.Build;
import android.os.Environment;
import android.provider.MediaStore;
import android.util.Log;
import android.webkit.MimeTypeMap;

import java.io.File;
import java.io.FileOutputStream;
import java.io.OutputStream;
import java.util.HashMap;
import java.util.Map;

/** 接收电脑拖拽过来的文件，保存到「下载/Lumferry」。 */
public final class FileReceiver {
    private static final String TAG = "LumferryFile";

    public static final class Saved {
        public final String name;
        public final String location;
        public final String uri;

        Saved(String name, String location, String uri) {
            this.name = name;
            this.location = location;
            this.uri = uri == null ? "" : uri;
        }
    }

    public interface Listener {
        void onFileBegin(int id, String name, long total);

        void onFileProgress(int id, String name, long done, long total);

        void onFileDone(int id, String name, boolean ok, String location, String error, String uri);
    }

    /** 按扩展名给出 MIME，确保 MediaStore 里的文件能被系统用正确应用直接打开。 */
    public static String mimeOf(String name) {
        String s = name == null ? "" : name.trim();
        int dot = s.lastIndexOf('.');
        if (dot >= 0 && dot + 1 < s.length()) {
            String ext = s.substring(dot + 1).toLowerCase(java.util.Locale.ROOT);
            switch (ext) {
                case "apk": return "application/vnd.android.package-archive";
                case "txt": case "log": case "md": case "markdown": case "csv":
                case "ini": case "conf": case "srt": case "vtt":
                    return "text/plain";
                case "json": return "application/json";
                case "xml": return "text/xml";
                case "html": case "htm": return "text/html";
                case "pdf": return "application/pdf";
                case "doc": return "application/msword";
                case "docx": return "application/vnd.openxmlformats-officedocument.wordprocessingml.document";
                case "xls": return "application/vnd.ms-excel";
                case "xlsx": return "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet";
                case "ppt": return "application/vnd.ms-powerpoint";
                case "pptx": return "application/vnd.openxmlformats-officedocument.presentationml.presentation";
                case "zip": return "application/zip";
                case "rar": return "application/x-rar-compressed";
                case "7z": return "application/x-7z-compressed";
                case "gz": case "tgz": return "application/gzip";
                case "tar": return "application/x-tar";
                case "epub": return "application/epub+zip";
                case "ofd": return "application/ofd";
                case "torrent": return "application/x-bittorrent";
                case "m3u8": return "application/vnd.apple.mpegurl";
                case "m4a": return "audio/mp4";
                case "flac": return "audio/flac";
                case "mkv": return "video/x-matroska";
                case "mov": return "video/quicktime";
                case "webp": return "image/webp";
                case "heic": return "image/heic";
                default: break;
            }
            String mime = MimeTypeMap.getSingleton().getMimeTypeFromExtension(ext);
            if (mime != null && !mime.isEmpty()) return mime;
        }
        return "application/octet-stream";
    }

    private static final class Incoming {
        int id;
        String name;
        long expected;
        long got;
        OutputStream os;
        Uri uri;
        File file;
        String error;
        long lastNotifyMs;
    }

    private final Context ctx;
    private final Map<Integer, Incoming> incoming = new HashMap<>();
    private Listener listener;

    public FileReceiver(Context ctx) {
        this.ctx = ctx.getApplicationContext();
    }

    public void setListener(Listener l) {
        listener = l;
    }

    private void notifyProgress(Incoming in, long now) {
        if (listener == null || now - in.lastNotifyMs < 130) return;
        in.lastNotifyMs = now;
        listener.onFileProgress(in.id, in.name, in.got, in.expected);
    }

    public synchronized void begin(int id, String name, long size) {
        Incoming old = incoming.remove(id);
        if (old != null) close(old);
        String safe = sanitize(name);
        Incoming in = new Incoming();
        in.id = id;
        in.name = safe;
        in.expected = size;
        boolean opened = false;
        try {
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
                ContentValues cv = new ContentValues();
                cv.put(MediaStore.Downloads.DISPLAY_NAME, safe);
                cv.put(MediaStore.Downloads.MIME_TYPE, mimeOf(safe));
                cv.put(MediaStore.Downloads.RELATIVE_PATH, Environment.DIRECTORY_DOWNLOADS + "/Lumferry");
                cv.put(MediaStore.Downloads.IS_PENDING, 1);
                Uri uri = ctx.getContentResolver().insert(MediaStore.Downloads.EXTERNAL_CONTENT_URI, cv);
                if (uri == null) throw new IllegalStateException("无法创建下载文件");
                in.uri = uri;
                in.os = ctx.getContentResolver().openOutputStream(uri);
                opened = in.os != null;
            } else {
                File dir = new File(Environment.getExternalStoragePublicDirectory(Environment.DIRECTORY_DOWNLOADS), "Lumferry");
                if (!dir.exists() && !dir.mkdirs()) {
                    dir = new File(ctx.getExternalFilesDir(Environment.DIRECTORY_DOWNLOADS), "Lumferry");
                    //noinspection ResultOfMethodCallIgnored
                    dir.mkdirs();
                }
                File f = uniqueFile(dir, safe);
                in.file = f;
                in.os = new FileOutputStream(f);
                opened = true;
            }
        } catch (Exception e) {
            Log.e(TAG, "begin file failed", e);
            // 回退到应用外部下载目录
            try {
                File dir = new File(ctx.getExternalFilesDir(Environment.DIRECTORY_DOWNLOADS), "Lumferry");
                //noinspection ResultOfMethodCallIgnored
                dir.mkdirs();
                File f = uniqueFile(dir, safe);
                in.uri = null;
                in.file = f;
                in.os = new FileOutputStream(f);
                opened = true;
            } catch (Exception e2) {
                Log.e(TAG, "fallback file failed", e2);
                in.error = "无法创建保存文件：" + e2.getMessage();
            }
        }
        if (!opened) {
            close(in);
            String err = in.error == null ? "无法创建保存文件" : in.error;
            if (listener != null) listener.onFileDone(id, safe, false, "", err, "");
            return;
        }
        incoming.put(id, in);
        if (listener != null) listener.onFileBegin(id, safe, size);
    }

    public synchronized void chunk(int id, byte[] data, int offset, int length) {
        Incoming in = incoming.get(id);
        if (in == null || in.os == null || length <= 0) return;
        try {
            in.os.write(data, offset, length);
            in.got += length;
            notifyProgress(in, System.currentTimeMillis());
        } catch (Exception e) {
            Log.e(TAG, "write chunk failed: " + e.getMessage());
            incoming.remove(id);
            close(in);
            String err = "写入文件失败：" + e.getMessage();
            if (listener != null) listener.onFileDone(id, in.name, false, "", err, "");
        }
    }

    public synchronized Saved end(int id) {
        Incoming in = incoming.remove(id);
        if (in == null) return null;
        close(in);
        if (in.uri != null) {
            try {
                ContentValues cv = new ContentValues();
                cv.put(MediaStore.Downloads.IS_PENDING, 0);
                ctx.getContentResolver().update(in.uri, cv, null, null);
            } catch (Exception e) {
                Log.w(TAG, "finalize media store failed: " + e.getMessage());
            }
        }
        String loc = in.file != null
                ? in.file.getAbsolutePath()
                : (Environment.DIRECTORY_DOWNLOADS + "/Lumferry/" + in.name);
        String uri = in.uri != null ? in.uri.toString() : "";
        if (listener != null) {
            listener.onFileProgress(id, in.name, in.got, in.expected);
            listener.onFileDone(id, in.name, true, loc, "", uri);
        }
        return new Saved(in.name, loc, uri);
    }

    private static void close(Incoming in) {
        if (in.os != null) {
            try {
                in.os.close();
            } catch (Exception ignored) {
            }
            in.os = null;
        }
    }

    private static File uniqueFile(File dir, String name) {
        File f = new File(dir, name);
        int dot = name.lastIndexOf('.');
        String base = dot > 0 ? name.substring(0, dot) : name;
        String ext = dot > 0 ? name.substring(dot) : "";
        int n = 1;
        while (f.exists()) {
            f = new File(dir, base + " (" + n + ")" + ext);
            n++;
        }
        return f;
    }

    private static String sanitize(String name) {
        String s = name == null ? "" : name.trim();
        s = s.replaceAll("[\\\\/:*?\"<>|\\p{Cntrl}]", "_");
        if (s.isEmpty() || s.equals(".") || s.equals("..")) s = "lumferry_file";
        return s.length() > 120 ? s.substring(0, 120) : s;
    }
}