import { socket } from '@kit.NetworkKit';
import { fileIo } from '@kit.CoreFileKit';
import { BusinessError } from '@kit.BasicServicesKit';
import {
  E2eeSession,
  E2eeHandshake,
  E2eeOpened,
  newE2eeHandshake,
  finishE2eeHandshake,
  finishE2eeHandshakeAcceptor,
  utf8Encode,
  utf8Decode,
  toArrayBuffer,
  E2EE_KIND_TEXT,
  E2EE_KIND_BINARY
} from './E2ee';

// 光埠快传 · 手机 / 平板直连互传（Lumferry Peer Transfer v1），与 Android PeerNet.java 完全同协议。
// 发现：Wi-Fi UDP 53320 / 安卓另用 BLE 匿名信标；连接：TCP 53326；端到端加密：E2EE v3（ECDH P-256 + AES-256-GCM）。
// 帧：1 字节类型（0=握手明文 JSON，1=加密文本，2=加密二进制）+ 4 字节大端长度 + 数据。

export const PEER_PORT: number = 53326;
const MAX_FRAME: number = 4 * 1024 * 1024;
const CHUNK_SIZE: number = 32 * 1024;
const PEER_PROTO: number = 1;
const F_PLAIN: number = 0;
const F_TEXT: number = 1;
const F_BINARY: number = 2;

export interface PeerSendItem {
  kind: string;
  uri: string;
  name: string;
  content: string;
  size: number;
}

export interface PeerOfferItem {
  id: number;
  kind: string;
  name: string;
  size: number;
  url: string;
}

export interface PeerOffer {
  senderName: string;
  senderKind: string;
  sas: string;
  ip: string;
  items: PeerOfferItem[];
}

export interface PeerCallbacks {
  onLog: (msg: string) => void;
  onSeen: (ip: string, name: string, kind: string) => void;
  onOffer: (offer: PeerOffer) => Promise<boolean>;
  onReceiveStart: (sender: string, count: number, bytes: number) => void;
  onReceiveProgress: (id: number, name: string, done: number, total: number) => void;
  onReceiveDone: (id: number, name: string, size: number, path: string) => void;
  onReceiveFailed: (id: number, name: string, error: string) => void;
  onBatchDone: (sender: string, count: number, bytes: number) => void;
  onBatchFailed: (sender: string, error: string) => void;
  onText: (sender: string, text: string) => void;
  onLink: (sender: string, url: string, title: string) => void;
}

interface PeerFrame {
  type: number;
  data: Uint8Array;
}

interface RecvFileState {
  id: number;
  name: string;
  size: number;
  done: number;
  path: string;
  fd: number;
}

function strOf(obj: Record<string, Object>, key: string): string {
  const v = obj[key];
  return typeof v === 'string' ? v as string : '';
}

function numOf(obj: Record<string, Object>, key: string): number {
  const v = obj[key];
  return typeof v === 'number' ? v as number : 0;
}

function boolOf(obj: Record<string, Object>, key: string): boolean {
  return obj[key] === true;
}

function cleanName(raw: string, fallback: string): string {
  let s = raw.trim().replace(/[\u0000-\u001f]/g, ' ');
  if (s.length === 0) {
    s = fallback;
  }
  return s.length > 48 ? s.substring(0, 48) : s;
}

function safeFileName(raw: string): string {
  let s = raw.trim().replace(/[\\/:*?"<>|\u0000-\u001f]/g, '_');
  if (s.length === 0) {
    s = '分享文件';
  }
  return s.length > 80 ? s.substring(0, 80) : s;
}

function fmtBytes(v: number): string {
  if (v < 1024) {
    return Math.round(v).toString() + ' B';
  }
  if (v < 1024 * 1024) {
    return (v / 1024).toFixed(1) + ' KB';
  }
  if (v < 1024 * 1024 * 1024) {
    return (v / (1024 * 1024)).toFixed(1) + ' MB';
  }
  return (v / (1024 * 1024 * 1024)).toFixed(2) + ' GB';
}

function fmtRate(bps: number): string {
  if (bps < 1024) {
    return Math.round(bps).toString() + ' B/s';
  }
  if (bps < 1024 * 1024) {
    return (bps / 1024).toFixed(1) + ' KB/s';
  }
  return (bps / (1024 * 1024)).toFixed(1) + ' MB/s';
}

function fmtEta(sec: number): string {
  if (sec <= 1) {
    return '不到 1 秒';
  }
  if (sec < 60) {
    return Math.ceil(sec).toString() + ' 秒';
  }
  return Math.floor(sec / 60).toString() + ' 分 ' + Math.ceil(sec % 60).toString() + ' 秒';
}

class PeerConn {
  private client: socket.TCPSocket | null = null;
  private serverConn: socket.TCPSocketConnection | null = null;
  private buf: Uint8Array = new Uint8Array(0);
  private frames: PeerFrame[] = [];
  private waiter: ((f: PeerFrame | null) => void) | null = null;
  private closed: boolean = false;
  private errorMsg: string = '';

  attachClient(tcp: socket.TCPSocket): void {
    this.client = tcp;
    tcp.on('message', (info: socket.SocketMessageInfo) => {
      this.onData(info.message);
    });
    tcp.on('close', () => {
      this.markClosed();
    });
    tcp.on('error', (err: BusinessError) => {
      this.markError(err.message);
    });
  }

  attachServer(conn: socket.TCPSocketConnection): void {
    this.serverConn = conn;
    conn.on('message', (info: socket.SocketMessageInfo) => {
      this.onData(info.message);
    });
    conn.on('close', () => {
      this.markClosed();
    });
    conn.on('error', (err: BusinessError) => {
      this.markError(err.message);
    });
  }

  private onData(buf: ArrayBuffer): void {
    try {
      const inc = new Uint8Array(buf);
      const merged = new Uint8Array(this.buf.length + inc.length);
      merged.set(this.buf, 0);
      merged.set(inc, this.buf.length);
      this.buf = merged;
      while (this.buf.length >= 5) {
        const type = this.buf[0] & 0xFF;
        const len = ((this.buf[1] & 0xFF) * 16777216) + ((this.buf[2] & 0xFF) << 16)
          + ((this.buf[3] & 0xFF) << 8) + (this.buf[4] & 0xFF);
        if (len < 0 || len > MAX_FRAME) {
          this.markError('无效的数据帧');
          return;
        }
        if (this.buf.length < 5 + len) {
          if (this.buf.length > MAX_FRAME + 64) {
            this.markError('数据帧缓存溢出');
          }
          return;
        }
        const data = this.buf.slice(5, 5 + len);
        this.buf = this.buf.slice(5 + len);
        this.pushFrame({ type: type, data: data });
      }
    } catch (e) {
      this.markError('解析网络数据失败');
    }
  }

  private pushFrame(f: PeerFrame): void {
    if (this.waiter !== null) {
      const w = this.waiter;
      this.waiter = null;
      w(f);
      return;
    }
    this.frames.push(f);
  }

  private markClosed(): void {
    this.closed = true;
    if (this.waiter !== null) {
      const w = this.waiter;
      this.waiter = null;
      w(null);
    }
  }

  private markError(msg: string): void {
    if (this.errorMsg.length === 0) {
      this.errorMsg = msg;
    }
    this.closed = true;
    if (this.waiter !== null) {
      const w = this.waiter;
      this.waiter = null;
      w(null);
    }
  }

  nextFrame(timeoutMs: number): Promise<PeerFrame | null> {
    const first = this.frames.shift();
    if (first !== undefined) {
      return Promise.resolve(first);
    }
    if (this.closed) {
      return Promise.resolve(null);
    }
    return new Promise<PeerFrame | null>((resolve: (f: PeerFrame | null) => void) => {
      let done = false;
      const wake = (f: PeerFrame | null): void => {
        if (done) {
          return;
        }
        done = true;
        clearTimeout(timer);
        resolve(f);
      };
      const timer = setTimeout(() => {
        if (!done && this.waiter === wake) {
          this.waiter = null;
          done = true;
          resolve(null);
        }
      }, Math.max(1, timeoutMs));
      this.waiter = wake;
    });
  }

  getError(): string {
    return this.errorMsg;
  }

  private sendRaw(buf: ArrayBuffer): Promise<void> {
    const conn = this.serverConn;
    if (conn !== null) {
      return conn.send({ data: buf });
    }
    const tcp = this.client;
    if (tcp !== null) {
      return tcp.send({ data: buf });
    }
    return Promise.reject(new Error('连接已关闭'));
  }

  sendFrame(type: number, data: Uint8Array): Promise<void> {
    const out = new Uint8Array(5 + data.length);
    out[0] = type & 0xFF;
    out[1] = (data.length >>> 24) & 0xFF;
    out[2] = (data.length >>> 16) & 0xFF;
    out[3] = (data.length >>> 8) & 0xFF;
    out[4] = data.length & 0xFF;
    out.set(data, 5);
    return this.sendRaw(toArrayBuffer(out));
  }

  sendPlain(obj: Record<string, Object>): Promise<void> {
    return this.sendFrame(F_PLAIN, utf8Encode(JSON.stringify(obj)));
  }

  sendText(sec: E2eeSession, obj: Record<string, Object>): Promise<void> {
    const env = sec.seal(E2EE_KIND_TEXT, utf8Encode(JSON.stringify(obj)));
    return this.sendFrame(F_TEXT, env);
  }

  sendBinary(sec: E2eeSession, payload: Uint8Array): Promise<void> {
    const env = sec.seal(E2EE_KIND_BINARY, payload);
    return this.sendFrame(F_BINARY, env);
  }

  close(): void {
    this.markClosed();
    const conn = this.serverConn;
    this.serverConn = null;
    if (conn !== null) {
      try {
        conn.close();
      } catch (e) {
      }
    }
    const tcp = this.client;
    this.client = null;
    if (tcp !== null) {
      try {
        tcp.close();
      } catch (e) {
      }
    }
  }
}

export class PeerTransfer {
  private server: socket.TCPSocketServer | null = null;
  private running: boolean = false;
  private cb: PeerCallbacks | null = null;
  private saveDir: string = '';
  private displayName: string = '';
  private myKind: string = 'phone';
  private conns: PeerConn[] = [];

  isRunning(): boolean {
    return this.running;
  }

  async startServer(saveDir: string, displayName: string, kind: string, cb: PeerCallbacks): Promise<void> {
    if (this.running) {
      return;
    }
    this.saveDir = saveDir;
    this.displayName = displayName;
    this.myKind = kind;
    this.cb = cb;
    let srv: socket.TCPSocketServer | null = null;
    try {
      srv = socket.constructTCPSocketServerInstance();
      const self = this;
      srv.on('connect', (conn: socket.TCPSocketConnection) => {
        self.acceptConn(conn);
      });
      srv.on('error', (err: BusinessError) => {
        self.log('附近直连服务网络错误：' + err.message);
      });
      await srv.listen({ address: '0.0.0.0', port: PEER_PORT, family: 1 });
      this.server = srv;
      this.running = true;
      this.log('附近设备直连服务已启动：TCP ' + PEER_PORT + '（端到端加密）');
    } catch (e) {
      if (srv !== null) {
        try {
          srv.close();
        } catch (e2) {
        }
      }
      this.log('附近设备直连服务启动失败：' + JSON.stringify(e));
    }
  }

  stopServer(): void {
    this.running = false;
    const srv = this.server;
    this.server = null;
    if (srv !== null) {
      try {
        srv.close();
      } catch (e) {
      }
    }
    const list = this.conns.slice();
    this.conns = [];
    for (let i = 0; i < list.length; i++) {
      list[i].close();
    }
  }

  private log(msg: string): void {
    const c = this.cb;
    if (c !== null) {
      c.onLog(msg);
    }
  }

  private acceptConn(conn: socket.TCPSocketConnection): void {
    const pc = new PeerConn();
    pc.attachServer(conn);
    this.conns.push(pc);
    this.handleConnection(pc, conn).catch((e: Error) => {
      this.log('附近设备连接处理失败：' + e.message);
    });
  }

  private async remoteIp(conn: socket.TCPSocketConnection): Promise<string> {
    try {
      const addr = await conn.getRemoteAddress();
      return addr.address;
    } catch (e) {
      return '';
    }
  }

  private async handleConnection(pc: PeerConn, raw: socket.TCPSocketConnection): Promise<void> {
    const cb = this.cb;
    if (cb === null) {
      pc.close();
      return;
    }
    let senderName = '';
    let senderKind = 'phone';
    let accepted = false;
    let counted = false;
    const openFiles: Map<number, RecvFileState> = new Map();
    try {
      const ip = await this.remoteIp(raw);
      const plain = await this.readPlain(pc, 15000);
      if (plain === null || strOf(plain, 't') !== 'p2p-hello' || numOf(plain, 'v') !== PEER_PROTO) {
        pc.close();
        return;
      }
      const peerPub = strOf(plain, 'pub');
      if (peerPub.length === 0) {
        pc.close();
        return;
      }
      senderName = cleanName(strOf(plain, 'name'), '附近设备');
      senderKind = strOf(plain, 'kind') === 'tablet' ? 'tablet' : 'phone';
      cb.onSeen(ip, senderName, senderKind);

      const ours: E2eeHandshake = await newE2eeHandshake();
      const hello: Record<string, Object> = {
        't': 'p2p-hello',
        'v': PEER_PROTO,
        'role': 'acceptor',
        'name': this.displayName,
        'kind': this.myKind,
        'pub': ours.pubB64
      };
      await pc.sendPlain(hello);
      const sec: E2eeSession = await finishE2eeHandshakeAcceptor(ours, peerPub);

      const offerObj = await this.waitText(pc, sec, 120000, ['offer']);
      if (offerObj === null) {
        throw new Error('等待发送请求超时');
      }
      const offer = this.parseOffer(offerObj, ip, senderName, senderKind, sec.sas);
      if (offer.items.length === 0) {
        await pc.sendText(sec, { 't': 'reject', 'reason': '发送内容为空' } as Record<string, Object>);
        return;
      }
      accepted = await cb.onOffer(offer);
      if (!accepted) {
        await pc.sendText(sec, { 't': 'reject', 'reason': '对方已忽略' } as Record<string, Object>);
        return;
      }
      const acceptMsg: Record<string, Object> = { 't': 'accept', 'sas': sec.sas };
      await pc.sendText(sec, acceptMsg);
      cb.onReceiveStart(senderName, offer.items.length, this.offerBytes(offer));

      let doneCount = 0;
      let doneBytes = 0;
      while (true) {
        const f = await pc.nextFrame(120000);
        if (f === null) {
          throw new Error(pc.getError().length > 0 ? pc.getError() : '发送方已断开连接');
        }
        if (f.type === F_BINARY) {
          const opened: E2eeOpened = sec.open(f.data);
          if (opened.kind !== E2EE_KIND_BINARY) {
            continue;
          }
          const plainData = opened.data;
          if (plainData.length < 6 || (plainData[0] & 0xFF) !== 0x40) {
            continue;
          }
          const id = ((plainData[1] & 0xFF) << 24) | ((plainData[2] & 0xFF) << 16)
            | ((plainData[3] & 0xFF) << 8) | (plainData[4] & 0xFF);
          const st = openFiles.get(id);
          if (st === undefined) {
            continue;
          }
          try {
            fileIo.writeSync(st.fd, toArrayBuffer(plainData.slice(5)));
            st.done += plainData.length - 5;
            const cur = openFiles.get(id);
            if (cur !== undefined) {
              openFiles.set(id, cur);
            }
            cb.onReceiveProgress(st.id, st.name, st.done, st.size);
          } catch (e) {
            // 写入失败时保留错误给 item-end 回包；继续消费后续块避免对端阻塞。
          }
          continue;
        }
        if (f.type !== F_TEXT) {
          continue;
        }
        const openedText: E2eeOpened = sec.open(f.data);
        if (openedText.kind !== E2EE_KIND_TEXT) {
          continue;
        }
        let m: Record<string, Object>;
        try {
          m = JSON.parse(utf8Decode(openedText.data)) as Record<string, Object>;
        } catch (e) {
          continue;
        }
        const t = strOf(m, 't');
        if (t === 'item-begin') {
          const id = Math.floor(numOf(m, 'id'));
          const kind = strOf(m, 'kind');
          const name = cleanName(strOf(m, 'name'), kind === 'file' ? '文件' : '内容');
          if (kind === 'file') {
            const size = Math.max(0, numOf(m, 'size'));
            try {
              const path = this.uniquePath(name);
              const fh: fileIo.File = fileIo.openSync(path,
                fileIo.OpenMode.READ_WRITE | fileIo.OpenMode.CREATE | fileIo.OpenMode.TRUNC);
              openFiles.set(id, { id: id, name: name, size: size, done: 0, path: path, fd: fh.fd });
            } catch (e) {
              const errMsg = '无法创建接收文件';
              cb.onReceiveFailed(id, name, errMsg);
              const res: Record<string, Object> = { 't': 'item-result', 'id': id, 'ok': false, 'error': errMsg };
              await pc.sendText(sec, res);
              counted = true;
            }
          } else if (kind === 'text') {
            const text = strOf(m, 'content');
            cb.onText(senderName, text);
            doneCount++;
            const res: Record<string, Object> = { 't': 'item-result', 'id': id, 'ok': true };
            await pc.sendText(sec, res);
          } else if (kind === 'link') {
            const url = strOf(m, 'url');
            const title = strOf(m, 'title').length > 0 ? strOf(m, 'title') : '分享的链接';
            cb.onLink(senderName, url, title);
            doneCount++;
            const res: Record<string, Object> = { 't': 'item-result', 'id': id, 'ok': true };
            await pc.sendText(sec, res);
          }
        } else if (t === 'item-end') {
          const id = Math.floor(numOf(m, 'id'));
          const st = openFiles.get(id);
          if (st !== undefined) {
            try {
              fileIo.closeSync(st.fd);
            } catch (e) {
            }
            openFiles.delete(id);
            doneCount++;
            doneBytes += st.size;
            cb.onReceiveDone(st.id, st.name, st.size, st.path);
            const res: Record<string, Object> = { 't': 'item-result', 'id': id, 'ok': true };
            await pc.sendText(sec, res);
            counted = true;
          }
        } else if (t === 'done') {
          await pc.sendText(sec, { 't': 'done-ack' } as Record<string, Object>);
          cb.onBatchDone(senderName, doneCount, doneBytes);
          accepted = false;
          break;
        }
      }
    } catch (e) {
      const errText = e instanceof Error ? e.message : '传输中断';
      if (accepted) {
        cb.onBatchFailed(senderName, errText);
      } else if (senderName.length > 0) {
        this.log('附近设备「' + senderName + '」连接结束：' + errText);
      }
    } finally {
      openFiles.forEach((st: RecvFileState) => {
        try {
          fileIo.closeSync(st.fd);
        } catch (e) {
        }
      });
      pc.close();
      const idx = this.conns.indexOf(pc);
      if (idx >= 0) {
        this.conns.splice(idx, 1);
      }
    }
  }

  private parseOffer(obj: Record<string, Object>, ip: string, senderName: string, senderKind: string,
    sas: string): PeerOffer {
    const items: PeerOfferItem[] = [];
    const rawItems = obj['items'];
    if (Array.isArray(rawItems)) {
      const arr = rawItems as Object[];
      for (let i = 0; i < arr.length; i++) {
        const raw = arr[i];
        if (raw === null || raw === undefined) {
          continue;
        }
        let rec: Record<string, Object>;
        try {
          rec = raw as Record<string, Object>;
        } catch (e) {
          continue;
        }
        const kind = strOf(rec, 'kind').length > 0 ? strOf(rec, 'kind') : 'file';
        items.push({
          id: Math.floor(numOf(rec, 'id')) > 0 ? Math.floor(numOf(rec, 'id')) : i + 1,
          kind: kind,
          name: cleanName(strOf(rec, 'name'), kind === 'file' ? '文件' : '内容'),
          size: Math.max(0, numOf(rec, 'size')),
          url: strOf(rec, 'url')
        });
      }
    }
    const msgName = cleanName(strOf(obj, 'name'), senderName);
    const msgKind = strOf(obj, 'kind') === 'tablet' ? 'tablet' : 'phone';
    return { senderName: msgName, senderKind: msgKind, sas: sas, ip: ip, items: items };
  }

  private offerBytes(offer: PeerOffer): number {
    let total = 0;
    for (let i = 0; i < offer.items.length; i++) {
      total += Math.max(0, offer.items[i].size);
    }
    return total;
  }

  private async readPlain(pc: PeerConn, timeoutMs: number): Promise<Record<string, Object> | null> {
    const f = await pc.nextFrame(timeoutMs);
    if (f === null || f.type !== F_PLAIN) {
      return null;
    }
    try {
      return JSON.parse(utf8Decode(f.data)) as Record<string, Object>;
    } catch (e) {
      return null;
    }
  }

  private async waitText(pc: PeerConn, sec: E2eeSession, timeoutMs: number,
    wants: string[]): Promise<Record<string, Object> | null> {
    const deadline = Date.now() + timeoutMs;
    while (Date.now() < deadline) {
      const left = deadline - Date.now();
      const f = await pc.nextFrame(left);
      if (f === null) {
        if (pc.getError().length > 0) {
          throw new Error(pc.getError());
        }
        return null;
      }
      if (f.type !== F_TEXT) {
        continue;
      }
      let opened: E2eeOpened;
      try {
        opened = sec.open(f.data);
      } catch (e) {
        continue;
      }
      if (opened.kind !== E2EE_KIND_TEXT) {
        continue;
      }
      let m: Record<string, Object>;
      try {
        m = JSON.parse(utf8Decode(opened.data)) as Record<string, Object>;
      } catch (e) {
        continue;
      }
      const t = strOf(m, 't');
      if (t === 'reject') {
        throw new Error(strOf(m, 'reason').length > 0 ? strOf(m, 'reason') : '对方拒绝接收');
      }
      if (wants.indexOf(t) >= 0) {
        return m;
      }
    }
    return null;
  }

  private uniquePath(fileName: string): string {
    try {
      if (!fileIo.accessSync(this.saveDir)) {
        fileIo.mkdirSync(this.saveDir, true);
      }
    } catch (e) {
      try {
        fileIo.mkdirSync(this.saveDir, true);
      } catch (e2) {
      }
    }
    const safe = safeFileName(fileName);
    let path = this.saveDir + '/' + safe;
    if (!fileIo.accessSync(path)) {
      return path;
    }
    const dot = safe.lastIndexOf('.');
    const base = dot > 0 ? safe.substring(0, dot) : safe;
    const ext = dot > 0 ? safe.substring(dot) : '';
    for (let i = 1; i < 500; i++) {
      path = this.saveDir + '/' + base + ' (' + i.toString() + ')' + ext;
      if (!fileIo.accessSync(path)) {
        return path;
      }
    }
    return this.saveDir + '/' + base + '-' + Date.now().toString() + ext;
  }

  /* ==================== 发起方 ==================== */

  async send(host: string, targetName: string, items: PeerSendItem[],
    onProgress: (pct: number, msg: string) => void): Promise<void> {
    if (host.length === 0) {
      throw new Error('附近设备地址为空');
    }
    if (items.length === 0) {
      throw new Error('没有待发送内容');
    }
    const tcp = socket.constructTCPSocketInstance();
    const pc = new PeerConn();
    pc.attachClient(tcp);
    try {
      try {
        await tcp.bind({ address: '0.0.0.0', port: 0, family: 1 });
      } catch (e) {
        // 某些系统版本无需显式 bind；继续尝试 connect。
      }
      await tcp.connect({
        address: { address: host, port: PEER_PORT, family: 1 },
        timeout: 8000
      });

      const ours: E2eeHandshake = await newE2eeHandshake();
      const hello: Record<string, Object> = {
        't': 'p2p-hello',
        'v': PEER_PROTO,
        'role': 'initiator',
        'name': this.displayName,
        'kind': this.myKind,
        'pub': ours.pubB64
      };
      await pc.sendPlain(hello);
      const peerHi = await this.readPlain(pc, 15000);
      if (peerHi === null || strOf(peerHi, 't') !== 'p2p-hello' || numOf(peerHi, 'v') !== PEER_PROTO) {
        throw new Error('对方版本过旧，请两台设备都更新到最新版光埠快传');
      }
      const peerPub = strOf(peerHi, 'pub');
      if (peerPub.length === 0) {
        throw new Error('对方没有返回加密公钥');
      }
      const realName = cleanName(strOf(peerHi, 'name'), targetName.length > 0 ? targetName : '附近设备');
      const sec: E2eeSession = await finishE2eeHandshake(ours, peerPub);
      onProgress(2, '已建立端到端加密 · 校验码 ' + sec.sas + '，等待「' + realName + '」确认…');

      let totalBytes = 0;
      const offerItems: Record<string, Object>[] = [];
      for (let i = 0; i < items.length; i++) {
        const it = items[i];
        if (it.kind === 'file') {
          totalBytes += Math.max(0, it.size);
        }
        const rec: Record<string, Object> = {
          'id': i + 1,
          'kind': it.kind,
          'name': it.kind === 'file' ? (it.name.length > 0 ? it.name : '文件')
            : (it.name.length > 0 ? it.name : (it.kind === 'link' ? '分享的链接' : '文字消息')),
          'size': it.kind === 'file' ? Math.max(0, it.size) : 0
        };
        if (it.kind === 'link') {
          rec['url'] = it.content;
          rec['title'] = it.name.length > 0 ? it.name : '分享的链接';
        } else if (it.kind === 'text') {
          rec['content'] = it.content;
        }
        offerItems.push(rec);
      }
      const offer: Record<string, Object> = {
        't': 'offer',
        'name': this.displayName,
        'kind': this.myKind,
        'sas': sec.sas,
        'items': offerItems
      };
      await pc.sendText(sec, offer);
      const res = await this.waitText(pc, sec, 120000, ['accept', 'reject']);
      if (res === null) {
        throw new Error('等待对方确认超时');
      }
      onProgress(4, '对方已接收，正在发送…');

      let sentBytes = 0;
      const startedAt = Date.now();
      let lastUiAt = 0;
      for (let i = 0; i < items.length; i++) {
        const it = items[i];
        const id = i + 1;
        if (it.kind === 'file') {
          if (it.uri.length === 0) {
            throw new Error('文件地址为空');
          }
          const opened: fileIo.File = fileIo.openSync(it.uri, fileIo.OpenMode.READ_ONLY);
          const fd = opened.fd;
          let size = Math.max(0, it.size);
          try {
            const stSize = fileIo.statSync(fd).size;
            if (stSize > 0) {
              size = stSize;
            }
          } catch (e) {
          }
          const name = it.name.length > 0 ? it.name : '文件';
          try {
            const begin: Record<string, Object> = {
              't': 'item-begin', 'id': id, 'kind': 'file', 'name': name, 'size': size
            };
            await pc.sendText(sec, begin);
            let sentInFile = 0;
            while (true) {
              const buf = new ArrayBuffer(CHUNK_SIZE);
              const n = fileIo.readSync(fd, buf);
              if (n <= 0) {
                break;
              }
              const frame = new Uint8Array(5 + n);
              frame[0] = 0x40;
              frame[1] = (id >>> 24) & 0xFF;
              frame[2] = (id >>> 16) & 0xFF;
              frame[3] = (id >>> 8) & 0xFF;
              frame[4] = id & 0xFF;
              frame.set(new Uint8Array(buf, 0, n), 5);
              await pc.sendBinary(sec, frame);
              sentInFile += n;
              sentBytes += n;
              const now = Date.now();
              if (now - lastUiAt >= 140 || sentInFile >= size) {
                lastUiAt = now;
                const pct = totalBytes > 0 ? Math.min(99, Math.round(sentBytes * 100 / totalBytes)) : 50;
                const elapsed = Math.max(0.05, (now - startedAt) / 1000);
                const bps = sentBytes / elapsed;
                let extra = '';
                if (bps > 1) {
                  extra = ' · ' + fmtRate(bps);
                  if (totalBytes > sentBytes) {
                    extra += ' · 剩余 ' + fmtEta((totalBytes - sentBytes) / bps);
                  }
                }
                const filePct = size > 0 ? Math.min(100, Math.round(sentInFile * 100 / size)) : 0;
                onProgress(pct, '正在发送「' + name + '」 ' + filePct.toString() + '%' + extra);
              }
            }
            const end: Record<string, Object> = { 't': 'item-end', 'id': id, 'name': name };
            await pc.sendText(sec, end);
            const r = await this.waitText(pc, sec, 180000, ['item-result']);
            if (r === null || !boolOf(r, 'ok')) {
              throw new Error(r === null ? '等待对方确认超时' : (strOf(r, 'error').length > 0 ? strOf(r, 'error') : '对方保存文件失败'));
            }
          } finally {
            try {
              fileIo.closeSync(fd);
            } catch (e) {
            }
          }
        } else if (it.kind === 'link') {
          const title = it.name.length > 0 ? it.name : '分享的链接';
          const begin: Record<string, Object> = {
            't': 'item-begin', 'id': id, 'kind': 'link', 'title': title, 'url': it.content
          };
          await pc.sendText(sec, begin);
          const r = await this.waitText(pc, sec, 20000, ['item-result']);
          if (r === null || !boolOf(r, 'ok')) {
            throw new Error(r === null ? '等待对方确认超时' : (strOf(r, 'error').length > 0 ? strOf(r, 'error') : '对方未收到链接'));
          }
        } else {
          const begin: Record<string, Object> = {
            't': 'item-begin', 'id': id, 'kind': 'text', 'content': it.content
          };
          await pc.sendText(sec, begin);
          const r = await this.waitText(pc, sec, 20000, ['item-result']);
          if (r === null || !boolOf(r, 'ok')) {
            throw new Error(r === null ? '等待对方确认超时' : (strOf(r, 'error').length > 0 ? strOf(r, 'error') : '对方未收到文字'));
          }
        }
      }
      await pc.sendText(sec, { 't': 'done' } as Record<string, Object>);
      try {
        await this.waitText(pc, sec, 15000, ['done-ack']);
      } catch (e) {
      }
      onProgress(100, '已发送到「' + realName + '」· 端到端加密');
    } finally {
      pc.close();
    }
  }
}

export function peerOfferSummary(offer: PeerOffer): string {
  if (offer.items.length === 0) {
    return '空内容';
  }
  let files = 0;
  let bytes = 0;
  const names: string[] = [];
  for (let i = 0; i < offer.items.length; i++) {
    const it = offer.items[i];
    if (it.kind === 'file') {
      files++;
      bytes += Math.max(0, it.size);
    }
    if (names.length < 3) {
      names.push(it.kind === 'file' ? it.name : (it.kind === 'link' ? '链接' : '文字消息'));
    }
  }
  let s = '';
  if (files > 0) {
    s += '文件 ' + files.toString() + ' 个';
  }
  const other = offer.items.length - files;
  if (other > 0) {
    if (s.length > 0) {
      s += '、';
    }
    s += '文字/链接 ' + other.toString() + ' 项';
  }
  if (bytes > 0) {
    s += '\n总大小 ' + fmtBytes(bytes);
  }
  s += '\n' + names.join('、');
  if (offer.items.length > names.length) {
    s += ' 等 ' + offer.items.length.toString() + ' 项';
  }
  return s;
}
