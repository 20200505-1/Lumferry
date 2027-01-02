package com.lumferry.app;

import android.content.ContentProvider;
import android.content.ContentValues;
import android.database.Cursor;
import android.database.MatrixCursor;
import android.net.Uri;
import android.os.Environment;
import android.os.ParcelFileDescriptor;
import android.provider.OpenableColumns;
import android.text.TextUtils;

import java.io.File;
import java.io.FileNotFoundException;
import java.io.IOException;

/**
 * 把收到的文件以 content:// 临时授权给外部查看器/编辑器。
 * 优先转发 MediaStore 原始 URI；老系统或应用外部目录回退文件走只读文件描述符。
 */
public final class ReceivedFileProvider extends ContentProvider {
    public static final String AUTHORITY = "com.lumferry.app.received";
    private static final String PATH_FILE = "file";

    public static Uri uriFor(String name, String location, String sourceUri, long size) {
        Uri.Builder b = new Uri.Builder()
                .scheme("content")
                .authority(AUTHORITY)
                .appendPath(PATH_FILE);
        if (!TextUtils.isEmpty(sourceUri)) b.appendQueryParameter("src", sourceUri);
        if (!TextUtils.isEmpty(location)) b.appendQueryParameter("path", location);
        b.appendQueryParameter("name", name == null ? "" : name);
        b.appendQueryParameter("size", String.valueOf(Math.max(0L, size)));
        return b.build();
    }

    @Override
    public boolean onCreate() {
        return true;
    }

    @Override
    public String getType(Uri uri) {
        String name = uri == null ? "" : uri.getQueryParameter("name");
        return FileReceiver.mimeOf(name);
    }

    @Override
    public ParcelFileDescriptor openFile(Uri uri, String mode) throws FileNotFoundException {
        if (uri == null) throw new FileNotFoundException("empty uri");
        if (mode != null && !mode.startsWith("r")) throw new SecurityException("read-only provider");
        String src = uri.getQueryParameter("src");
        if (!TextUtils.isEmpty(src)) {
            Uri source = Uri.parse(src);
            String scheme = source.getScheme();
            String auth = source.getAuthority();
            if (!"content".equals(scheme)
                    || (!"media".equals(auth) && !"com.android.externalstorage.documents".equals(auth))) {
                throw new FileNotFoundException("unsupported source");
            }
            // 直接转发系统 MediaStore 的文件描述符，避免华为等 ROM 上跨应用 URI 授权失效。
            ParcelFileDescriptor pfd = getContext().getContentResolver().openFileDescriptor(source, "r");
            if (pfd == null) throw new FileNotFoundException("source unavailable");
            return pfd;
        }
        String path = uri.getQueryParameter("path");
        if (TextUtils.isEmpty(path)) throw new FileNotFoundException("missing path");
        File file = new File(path);
        if (!isAllowedFile(file)) throw new SecurityException("path not allowed");
        if (!file.exists() || !file.isFile()) throw new FileNotFoundException("file missing");
        return ParcelFileDescriptor.open(file, ParcelFileDescriptor.MODE_READ_ONLY);
    }

    private boolean isAllowedFile(File file) throws FileNotFoundException {
        try {
            String canonical = file.getCanonicalPath();
            String[] allowedDirs = new String[]{
                    new File(Environment.getExternalStoragePublicDirectory(Environment.DIRECTORY_DOWNLOADS), "Lumferry").getCanonicalPath(),
                    new File(getContext().getExternalFilesDir(Environment.DIRECTORY_DOWNLOADS), "Lumferry").getCanonicalPath()
            };
            for (String dir : allowedDirs) {
                if (canonical.equals(dir) || canonical.startsWith(dir + File.separator)) return true;
            }
            return false;
        } catch (IOException e) {
            throw new FileNotFoundException(e.getMessage());
        }
    }

    @Override
    public Cursor query(Uri uri, String[] projection, String selection, String[] selectionArgs, String sortOrder) {
        if (uri == null) return null;
        String[] cols = (projection == null || projection.length == 0)
                ? new String[]{OpenableColumns.DISPLAY_NAME, OpenableColumns.SIZE}
                : projection;
        String name = uri.getQueryParameter("name");
        if (TextUtils.isEmpty(name)) name = "文件";
        long size = 0;
        try {
            size = Long.parseLong(uri.getQueryParameter("size") == null ? "0" : uri.getQueryParameter("size"));
        } catch (Exception ignored) {
        }
        MatrixCursor c = new MatrixCursor(cols, 1);
        Object[] row = new Object[cols.length];
        for (int i = 0; i < cols.length; i++) {
            if (OpenableColumns.DISPLAY_NAME.equals(cols[i])) row[i] = name;
            else if (OpenableColumns.SIZE.equals(cols[i])) row[i] = size;
            else row[i] = null;
        }
        c.addRow(row);
        return c;
    }

    @Override
    public Uri insert(Uri uri, ContentValues values) {
        return null;
    }

    @Override
    public int delete(Uri uri, String selection, String[] selectionArgs) {
        return 0;
    }

    @Override
    public int update(Uri uri, ContentValues values, String selection, String[] selectionArgs) {
        return 0;
    }
}
