package com.lumferry.app;

import android.util.Base64;

import java.io.BufferedInputStream;
import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.InetSocketAddress;
import java.net.Socket;
import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.security.SecureRandom;
import java.util.concurrent.atomic.AtomicBoolean;

/**
 * 极简 RFC6455 WebSocket 客户端（仅客户端、无第三方依赖）。
 * 仅用于光埠快传 /ws/app 协同通道：文本 JSON + 二进制 H.264/文件分块。
 */
public final class MiniWs {
    public interface Listener {
        void onOpen();
        void onText(String text);
        void onBinary(byte[] data, int offset, int length);
        void onClosed(String reason);
    }

    private final String host;
    private final int port;
    private final String path;
    private final Listener listener;
    private final Object writeLock = new Object();
    private final AtomicBoolean closedNotified = new AtomicBoolean(false);

    private Socket socket;
    private InputStream in;
    private OutputStream out;
    private volatile boolean open;
    private Thread readerThread;

    public MiniWs(String host, int port, String path, Listener listener) {
        this.host = host;
        this.port = port;
        this.path = path;
        this.listener = listener;
    }

    public boolean isOpen() {
        return open;
    }

    public void connect() throws IOException {
        Socket s = new Socket();
        s.connect(new InetSocketAddress(host, port), 5000);
        s.setTcpNoDelay(true);
        s.setKeepAlive(true);
        socket = s;
        InputStream rawIn = new BufferedInputStream(s.getInputStream());
        OutputStream rawOut = s.getOutputStream();
        in = rawIn;
        out = rawOut;

        byte[] nonce = new byte[16];
        new SecureRandom().nextBytes(nonce);
        String key = Base64.encodeToString(nonce, Base64.NO_WRAP);
        String req = "GET " + path + " HTTP/1.1\r\n"
                + "Host: " + host + ":" + port + "\r\n"
                + "Upgrade: websocket\r\n"
                + "Connection: Upgrade\r\n"
                + "Sec-WebSocket-Key: " + key + "\r\n"
                + "Sec-WebSocket-Version: 13\r\n"
                + "\r\n";
        rawOut.write(req.getBytes(StandardCharsets.UTF_8));
        rawOut.flush();

        String headers = readHttpHeaders(rawIn);
        String first = headers.split("\r\n")[0];
        if (!first.contains(" 101")) {
            closeQuietly(s);
            throw new IOException("WebSocket 握手失败：" + first);
        }
        String accept = null;
        for (String line : headers.split("\r\n")) {
            int p = line.indexOf(':');
            if (p > 0 && line.substring(0, p).trim().equalsIgnoreCase("Sec-WebSocket-Accept")) {
                accept = line.substring(p + 1).trim();
            }
        }
        String expected;
        try {
            expected = Base64.encodeToString(
                    MessageDigest.getInstance("SHA-1").digest(
                            (key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11").getBytes(StandardCharsets.US_ASCII)),
                    Base64.NO_WRAP);
        } catch (Exception e) {
            closeQuietly(s);
            throw new IOException("WebSocket 校验计算失败");
        }
        if (accept == null || !accept.equals(expected)) {
            closeQuietly(s);
            throw new IOException("WebSocket 校验响应无效");
        }

        open = true;
        readerThread = new Thread(this::readLoop, "LumferryWsReader");
        readerThread.setDaemon(true);
        readerThread.start();
        listener.onOpen();
    }

    private static String readHttpHeaders(InputStream in) throws IOException {
        ByteArrayOutputStream bos = new ByteArrayOutputStream();
        int state = 0;
        while (true) {
            int b = in.read();
            if (b < 0) throw new IOException("连接在握手期间关闭");
            bos.write(b);
            if ((state == 0 || state == 2) && b == '\r') state++;
            else if ((state == 1 || state == 3) && b == '\n') state++;
            else state = (b == '\r') ? 1 : 0;
            if (state == 4) break;
            if (bos.size() > 16384) throw new IOException("握手响应过长");
        }
        return new String(bos.toByteArray(), StandardCharsets.UTF_8);
    }

    private void readLoop() {
        String reason = "";
        try {
            while (open) {
                int b0 = in.read();
                int b1 = in.read();
                if (b0 < 0 || b1 < 0) {
                    reason = "对方已关闭连接";
                    break;
                }
                int opcode = b0 & 0x0F;
                boolean masked = (b1 & 0x80) != 0;
                long len = b1 & 0x7F;
                if (len == 126) {
                    len = ((long) readByte() << 8) | readByte();
                } else if (len == 127) {
                    len = 0;
                    for (int i = 0; i < 8; i++) len = (len << 8) | readByte();
                }
                if (len < 0 || len > 32L * 1024 * 1024) {
                    reason = "收到异常大小的帧";
                    break;
                }
                byte[] mask = null;
                if (masked) {
                    mask = new byte[4];
                    readFully(mask, 4);
                }
                byte[] data = new byte[(int) len];
                readFully(data, data.length);
                if (masked) {
                    for (int i = 0; i < data.length; i++) data[i] ^= mask[i & 3];
                }
                switch (opcode) {
                    case 0x1:
                        listener.onText(new String(data, StandardCharsets.UTF_8));
                        break;
                    case 0x2:
                        listener.onBinary(data, 0, data.length);
                        break;
                    case 0x8:
                        reason = "电脑端结束了连接";
                        open = false;
                        break;
                    case 0x9: // ping -> pong
                        try {
                            synchronized (writeLock) {
                                writeFrameLocked(0xA, data);
                            }
                        } catch (IOException ignored) {
                        }
                        break;
                    case 0xA:
                    default:
                        break;
                }
            }
        } catch (IOException e) {
            reason = e.getMessage() == null ? "网络中断" : e.getMessage();
        } finally {
            open = false;
            closeQuietly(socket);
            if (closedNotified.compareAndSet(false, true)) {
                listener.onClosed(reason);
            }
        }
    }

    private int readByte() throws IOException {
        int b = in.read();
        if (b < 0) throw new IOException("连接已断开");
        return b;
    }

    private void readFully(byte[] buf, int len) throws IOException {
        int off = 0;
        while (off < len) {
            int n = in.read(buf, off, len - off);
            if (n < 0) throw new IOException("连接已断开");
            off += n;
        }
    }

    public boolean sendText(String text) {
        return sendFrame(0x1, text.getBytes(StandardCharsets.UTF_8));
    }

    public boolean sendBinary(byte[] data) {
        return sendFrame(0x2, data);
    }

    private boolean sendFrame(int opcode, byte[] data) {
        if (!open) return false;
        try {
            synchronized (writeLock) {
                if (!open) return false;
                writeFrameLocked(opcode, data);
                out.flush();
            }
            return true;
        } catch (IOException e) {
            close();
            return false;
        }
    }

    private void writeFrameLocked(int opcode, byte[] data) throws IOException {
        ByteArrayOutputStream hdr = new ByteArrayOutputStream(14);
        hdr.write(0x80 | (opcode & 0x0F));
        int n = data.length;
        if (n <= 125) {
            hdr.write(0x80 | n);
        } else if (n <= 0xFFFF) {
            hdr.write(0x80 | 126);
            hdr.write((n >> 8) & 0xFF);
            hdr.write(n & 0xFF);
        } else {
            hdr.write(0x80 | 127);
            long l = n;
            for (int i = 7; i >= 0; i--) hdr.write((int) ((l >> (8 * i)) & 0xFF));
        }
        byte[] mask = new byte[4];
        MASK_RANDOM.nextBytes(mask);
        hdr.write(mask);
        byte[] header = hdr.toByteArray();
        byte[] masked = new byte[n];
        for (int i = 0; i < n; i++) masked[i] = (byte) (data[i] ^ mask[i & 3]);
        out.write(header);
        out.write(masked);
    }

    private static final SecureRandom MASK_RANDOM = new SecureRandom();

    public void close() {
        if (!open) {
            closeQuietly(socket);
            return;
        }
        try {
            synchronized (writeLock) {
                if (open) {
                    writeFrameLocked(0x8, new byte[]{0x03, (byte) 0xE8});
                    out.flush();
                }
            }
        } catch (IOException ignored) {
        }
        open = false;
        closeQuietly(socket);
    }

    private static void closeQuietly(Socket s) {
        if (s != null) {
            try {
                s.close();
            } catch (IOException ignored) {
            }
        }
    }
}