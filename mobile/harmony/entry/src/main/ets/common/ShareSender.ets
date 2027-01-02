import { webSocket } from '@kit.NetworkKit';
import { fileIo } from '@kit.CoreFileKit';
import { BusinessError } from '@kit.BasicServicesKit';
import { DeviceProfile } from './DeviceProfile';
import {
  E2eeSession,
  E2eeHandshake,
  E2eeOpened,
  newE2eeHandshake,
  finishE2eeHandshake,
  utf8Encode,
  utf8Decode,
  toArrayBuffer,
  E2EE_VERSION,
  E2EE_ALG,
  E2EE_KIND_TEXT,
  E2EE_KIND_BINARY
} from './E2ee';
import { SharedPayload } from './ShareInbox';

interface AckWaiter {
  resolve: () => void;
  reject: (err: Error) => void;
  timer: number;
}

const SHARE_CHUNK: number = 32 * 1024;
const SHARE_PROTO: number = 3;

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

function delayMs(ms: number): Promise<void> {
  return new Promise<void>((resolve: () => void) => {
    setTimeout(() => resolve(), ms);
  });
}

// 系统分享面板「光埠快传」专用发送器：连接电脑 /ws/transfer，复用同一套 E2EE v3 握手与已配对令牌，
// 只发文件/链接/文字，不建立投屏会话、不要求录屏授权。
export class ShareSender {
  private host: string;
  private port: number;
  private pcName: string;
  private token: string;
  private ws: webSocket.WebSocket | null = null;
  private connected: boolean = false;
  private e2eeReady: boolean = false;
  private secure: E2eeSession | null = null;
  private hs: E2eeHandshake | null = null;
  private ackWaiters: Map<string, AckWaiter> = new Map();
  private fileId: number = 0;

  constructor(host: string, port: number, pcName: string, token: string) {
    this.host = host;
    this.port = port;
    this.pcName = pcName;
    this.token = token;
  }

  async sendAll(items: SharedPayload[], onProgress: (pct: number, msg: string) => void): Promise<void> {
    if (items.length === 0) {
      return;
    }
    await this.connect();
    try {
      const totalCount = items.length;
      for (let i = 0; i < totalCount; i++) {
        const it = items[i];
        const base = i * 100 / totalCount;
        const span = 100 / totalCount;
        if (it.kind === 'file') {
          onProgress(Math.round(base), `正在发送「${it.name}」…`);
          await this.sendFileItem(it, (p: number) => {
            onProgress(Math.round(base + span * p), `正在发送「${it.name}」 ${Math.round(p * 100)}%`);
          });
        } else if (it.kind === 'link') {
          onProgress(Math.round(base), '正在发送链接…');
          await this.sendLinkItem(it);
        } else {
          onProgress(Math.round(base), '正在发送文字…');
          await this.wsSendText(JSON.stringify({ 't': 'clipboard', 'text': it.content } as Record<string, Object>));
          await delayMs(220);
        }
      }
      onProgress(100, `已发送到 ${this.pcName}`);
      try {
        await this.wsSendText(JSON.stringify({ 't': 'bye' } as Record<string, Object>));
      } catch (e) {
      }
    } finally {
      this.close();
    }
  }

  private connect(): Promise<void> {
    return new Promise<void>((resolve: () => void, reject: (err: Error) => void) => {
      let settled = false;
      const finishOk = () => {
        if (settled) {
          return;
        }
        settled = true;
        clearTimeout(timer);
        resolve();
      };
      const fail = (msg: string) => {
        if (settled) {
          return;
        }
        settled = true;
        clearTimeout(timer);
        this.rejectAll(new Error(msg));
        this.closeSocket();
        reject(new Error(msg));
      };
      const timer = setTimeout(() => {
        fail('连接电脑超时，请确认电脑端光埠快传已打开且在同一局域网');
      }, 9000);
      const ws = webSocket.createWebSocket();
      this.ws = ws;
      ws.on('open', (err: BusinessError, value: Object) => {
        if (this.ws !== ws) {
          return;
        }
        this.connected = true;
        this.beginHandshake(ws, fail);
      });
      ws.on('message', (err: BusinessError, value: string | ArrayBuffer) => {
        if (this.ws !== ws) {
          return;
        }
        if (typeof value === 'string') {
          this.handlePlainText(value, ws, fail, finishOk);
        } else {
          this.handleCipherText(value as ArrayBuffer, finishOk, fail);
        }
      });
      ws.on('close', (err: BusinessError, value: webSocket.CloseResult) => {
        if (this.ws !== ws) {
          return;
        }
        this.connected = false;
        if (!settled) {
          fail('连接已断开，请确认电脑端光埠快传已打开');
        }
      });
      ws.on('error', (err: BusinessError) => {
        if (this.ws !== ws) {
          return;
        }
        if (!settled) {
          fail('网络错误：' + err.message);
        }
      });
      ws.connect(`ws://${this.host}:${this.port}/ws/transfer`).catch((err: BusinessError) => {
        if (this.ws === ws) {
          fail('无法连接电脑：' + err.message);
        }
      });
    });
  }

  private async beginHandshake(ws: webSocket.WebSocket, fail: (msg: string) => void): Promise<void> {
    try {
      const hs = await newE2eeHandshake();
      if (this.ws !== ws) {
        return;
      }
      this.hs = hs;
      const nm = DeviceProfile.displayName();
      const md = DeviceProfile.modelName();
      const hello: Record<string, Object> = {
        't': 'hello',
        'v': SHARE_PROTO,
        'name': nm,
        'model': md,
        'platform': 'harmony',
        'w': 720,
        'h': 1280,
        'fps': 30,
        'codec': 'avc1.42E01E',
        'pub': hs.pubB64
      };
      ws.send(JSON.stringify(hello)).catch((err: BusinessError) => {
        if (this.ws === ws) {
          fail('发送加密握手失败：' + err.message);
        }
      });
    } catch (e) {
      if (this.ws === ws) {
        fail('端到端加密初始化失败');
      }
    }
  }

  private handlePlainText(text: string, ws: webSocket.WebSocket, fail: (msg: string) => void,
    finishOk: () => void): void {
    if (this.e2eeReady) {
      return;
    }
    let obj: Record<string, Object>;
    try {
      obj = JSON.parse(text) as Record<string, Object>;
    } catch (e) {
      return;
    }
    const t = strOf(obj, 't');
    if (t === 'e2ee') {
      this.completeHandshake(strOf(obj, 'pub'), strOf(obj, 'sas'), strOf(obj, 'alg'),
        numOf(obj, 'v'), ws, fail);
    } else if (t === 'reject') {
      fail(strOf(obj, 'reason') || '电脑拒绝接收');
    }
  }

  private async completeHandshake(pcPubB64: string, pcSas: string, pcAlg: string, pcVer: number,
    ws: webSocket.WebSocket, fail: (msg: string) => void): Promise<void> {
    const hs = this.hs;
    if (hs === null || this.e2eeReady) {
      return;
    }
    if (pcVer !== E2EE_VERSION || pcAlg !== E2EE_ALG) {
      fail('电脑端版本过旧，请更新电脑端光埠快传');
      return;
    }
    try {
      const session = await finishE2eeHandshake(hs, pcPubB64);
      if (this.ws !== ws) {
        return;
      }
      if (pcSas.length > 0 && pcSas !== session.sas) {
        throw new Error('安全校验码不一致');
      }
      this.secure = session;
      this.e2eeReady = true;
      const auth: Record<string, Object> = { 't': 'auth', 'token': this.token };
      await this.wsSendText(JSON.stringify(auth));
    } catch (e) {
      if (this.ws === ws) {
        fail('端到端加密握手失败，已终止发送');
      }
    }
  }

  private handleCipherText(buf: ArrayBuffer, finishOk: () => void, fail: (msg: string) => void): void {
    const sec = this.secure;
    if (sec === null) {
      return;
    }
    let opened: E2eeOpened;
    try {
      opened = sec.open(new Uint8Array(buf));
    } catch (e) {
      return;
    }
    if (opened.kind !== E2EE_KIND_TEXT) {
      return;
    }
    let obj: Record<string, Object>;
    try {
      obj = JSON.parse(utf8Decode(opened.data)) as Record<string, Object>;
    } catch (e) {
      return;
    }
    const t = strOf(obj, 't');
    if (t === 'welcome') {
      finishOk();
      return;
    }
    if (t === 'reject') {
      const reason = strOf(obj, 'reason') || '电脑拒绝接收';
      this.rejectAll(new Error(reason));
      fail(reason);
      return;
    }
    if (t === 'file-result') {
      const id = Math.floor(numOf(obj, 'id'));
      const key = 'file:' + id;
      const waiter = this.ackWaiters.get(key);
      if (waiter !== undefined) {
        this.ackWaiters.delete(key);
        clearTimeout(waiter.timer);
        if (boolOf(obj, 'ok')) {
          waiter.resolve();
        } else {
          waiter.reject(new Error(strOf(obj, 'error') || '电脑保存文件失败'));
        }
      }
      return;
    }
    if (t === 'link-result') {
      const waiter = this.ackWaiters.get('link');
      if (waiter !== undefined) {
        this.ackWaiters.delete('link');
        clearTimeout(waiter.timer);
        if (boolOf(obj, 'ok')) {
          waiter.resolve();
        } else {
          waiter.reject(new Error(strOf(obj, 'error') || '电脑未识别到链接'));
        }
      }
    }
  }

  private wsSendText(text: string): Promise<void> {
    const ws = this.ws;
    const sec = this.secure;
    if (ws === null || sec === null || !this.e2eeReady) {
      return Promise.reject(new Error('连接已断开'));
    }
    try {
      const env = sec.seal(E2EE_KIND_TEXT, utf8Encode(text));
      return ws.send(toArrayBuffer(env)).then(() => {
      });
    } catch (e) {
      return Promise.reject(new Error('加密发送失败'));
    }
  }

  private wsSendBinary(payload: Uint8Array): Promise<void> {
    const ws = this.ws;
    const sec = this.secure;
    if (ws === null || sec === null || !this.e2eeReady) {
      return Promise.reject(new Error('连接已断开'));
    }
    try {
      const env = sec.seal(E2EE_KIND_BINARY, payload);
      return ws.send(toArrayBuffer(env)).then(() => {
      });
    } catch (e) {
      return Promise.reject(new Error('加密发送文件失败'));
    }
  }

  private waitAck(key: string, timeoutMs: number): Promise<void> {
    return new Promise<void>((resolve: () => void, reject: (err: Error) => void) => {
      const timer = setTimeout(() => {
        this.ackWaiters.delete(key);
        reject(new Error('等待电脑确认超时'));
      }, timeoutMs);
      this.ackWaiters.set(key, {
        resolve: resolve,
        reject: reject,
        timer: timer
      });
    });
  }

  private async sendLinkItem(it: SharedPayload): Promise<void> {
    const msg: Record<string, Object> = {
      't': 'link',
      'url': it.content,
      'title': it.name.length > 0 ? it.name : '分享的链接'
    };
    await this.wsSendText(JSON.stringify(msg));
    await this.waitAck('link', 12000);
  }

  private async sendFileItem(it: SharedPayload, onProgress: (p: number) => void): Promise<void> {
    if (it.uri.length === 0) {
      throw new Error('分享文件地址为空');
    }
    const opened: fileIo.File = fileIo.openSync(it.uri, fileIo.OpenMode.READ_ONLY);
    const fd: number = opened.fd;
    let size = 0;
    try {
      size = fileIo.statSync(fd).size;
    } catch (e) {
      size = 0;
    }
    const id = ++this.fileId;
    const name = it.name.length > 0 ? it.name : '分享文件';
    try {
      const begin: Record<string, Object> = { 't': 'file-begin', 'id': id, 'name': name, 'size': size };
      await this.wsSendText(JSON.stringify(begin));
      let sent = 0;
      while (true) {
        const buf = new ArrayBuffer(SHARE_CHUNK);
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
        await this.wsSendBinary(frame);
        sent += n;
        if (size > 0) {
          onProgress(Math.min(0.99, sent / size));
        }
      }
      await this.wsSendText(JSON.stringify({ 't': 'file-end', 'id': id } as Record<string, Object>));
      onProgress(1);
      await this.waitAck('file:' + id, 120000);
    } finally {
      try {
        fileIo.closeSync(fd);
      } catch (e) {
      }
    }
  }

  private rejectAll(err: Error): void {
    this.ackWaiters.forEach((w: AckWaiter) => {
      clearTimeout(w.timer);
      w.reject(err);
    });
    this.ackWaiters.clear();
  }

  private closeSocket(): void {
    const ws = this.ws;
    this.ws = null;
    this.connected = false;
    this.e2eeReady = false;
    this.secure = null;
    this.hs = null;
    if (ws !== null) {
      try {
        ws.close();
      } catch (e) {
      }
    }
  }

  close(): void {
    this.rejectAll(new Error('发送已取消'));
    this.closeSocket();
  }
}
