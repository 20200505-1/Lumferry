import { common, wantAgent, WantAgent, wantConstant } from '@kit.AbilityKit';
import { BusinessError, deviceInfo, pasteboard } from '@kit.BasicServicesKit';
import { backgroundTaskManager } from '@kit.BackgroundTasksKit';
import { socket, webSocket, connection, http } from '@kit.NetworkKit';
import { fileIo, fileUri, picker } from '@kit.CoreFileKit';
import { display, promptAction } from '@kit.ArkUI';
import { buffer, util } from '@kit.ArkTS';
import { preferences } from '@kit.ArkData';
import { cryptoFramework } from '@kit.CryptoArchitectureKit';
import capture from 'liblumferry_capture.so';
import { AccessBridge } from '../common/AccessBridge';
import { ShareInbox, SharedPayload } from '../common/ShareInbox';
import { ShareSender } from '../common/ShareSender';
import {
  PeerTransfer,
  PeerOffer,
  PeerCallbacks,
  PeerSendItem,
  PEER_PORT,
  peerOfferSummary
} from '../common/PeerTransfer';
import { DeviceProfile } from '../common/DeviceProfile';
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
} from '../common/E2ee';

interface DeviceInfo {
  name: string;
  ip: string;
  port: number;
}

interface LinkItem {
  url: string;
  title: string;
  from: string;
  incoming: boolean;
  time: string;
}

interface ScanSocket {
  udp: socket.UDPSocket;
  label: string;
  bound: boolean;
}

interface PairedDevice {
  name: string;
  host: string;
  port: number;
}

// 极光妙传式发送台的待发送条目：文件 / 链接 / 文字统一排队，点电脑圆球一次发送。
interface PendingItem {
  id: number;
  kind: string;
  uri: string;
  name: string;
  content: string;
  size: number;
}

// 收到的文件记录：保存其真实路径，支持直接打开或拉起文件管理定位。
interface ReceivedFile {
  name: string;
  path: string;
  size: number;
  time: number;
}

// 发送/接收页设备网格与协同页共用的统一设备模型（已配对 + 附近去重合并）。
interface DeviceTile {
  key: string;
  name: string;
  host: string;
  port: number;
  paired: boolean;
  live: boolean;
  peer?: boolean;
  kind?: string;
  via?: string;
  tag?: string;
}

// 附近另一台安装了光埠快传的手机 / 平板（匿名发现，点一下头像即可端到端加密直传）。
interface NearbyPeer {
  key: string;
  name: string;
  ip: string;
  tag: string;
  kind: string;
  via: string;
  seenAt: number;
}

const DISCOVERY_PORT: number = 53320;
const DEFAULT_PORT: number = 53319;
const INVITE_PORT: number = 53321;
const PAIR_CELLS: number[] = [0, 1, 2, 3, 4, 5];

@Entry
@Component
struct Index {
  @State status: string = '未连接';
  @State devices: DeviceInfo[] = [];
  @State peerDevices: NearbyPeer[] = [];
  @State selectedKey: string = '';
  @State manualInput: string = '';
  @State connected: boolean = false;
  @State running: boolean = false;
  @State logText: string = '';
  @State linkInput: string = '';
  @State linkItems: LinkItem[] = [];
  @State pairRequired: boolean = false;
  @State pairCode: string = '';
  @State pairError: string = '';
  @State pairedDevices: PairedDevice[] = [];
  @State logExpanded: boolean = false;
  @State manualOpen: boolean = false;
  @State scanningView: boolean = false;
  // 本机名称（可在「本机：xxx · 点击改名」胶囊里修改）
  @State deviceName: string = '';
  @State renameOpen: boolean = false;
  @State renameInput: string = '';
  // 系统分享面板（相册/文件/浏览器 → 分享 → 光埠快传）传入的内容
  @State shareOpen: boolean = false;
  @State shareItems: SharedPayload[] = [];
  @State shareSending: boolean = false;
  @State shareDone: boolean = false;
  @State shareError: boolean = false;
  @State shareProgress: number = 0;
  @State shareMessage: string = '';
  @State shareTarget: string = '';
  private shareSender: ShareSender | null = null;
  private shareCloseTimer: number = -1;
  private shareSeq: number = 0;

  // 极光妙传式「发送 / 接收 / 协同」三标签页
  @State activeTab: string = 'send';
  @State pendingItems: PendingItem[] = [];
  @State sendingPending: boolean = false;
  @State sendProgress: number = 0;
  @State sendMessage: string = '';
  @State sendError: boolean = false;
  @State sendDone: boolean = false;
  @State receivedFiles: ReceivedFile[] = [];
  private pendingSender: ShareSender | null = null;
  private sendResetTimer: number = -1;
  private pendingSeq: number = 0;
  private autoSendAfterPair: boolean = false;
  private filePref: preferences.Preferences | null = null;
  private fileLabels: Map<number, string> = new Map();

  // 手机 / 平板直连互传（与 Android PeerNet.java 同协议）：Wi-Fi 发现 + TCP 53326 + E2EE v3。
  private peerNet: PeerTransfer = new PeerTransfer();
  private peerStarting: boolean = false;
  @State peerAskOpen: boolean = false;
  @State peerAskName: string = '';
  @State peerAskKind: string = 'phone';
  @State peerAskSas: string = '';
  @State peerAskSummary: string = '';
  @State peerAskCount: number = 0;
  @State peerAskBytes: number = 0;
  private peerAskResolver: ((ok: boolean) => void) | null = null;
  private peerRecvActiveId: number = -1;
  private peerRecvSizes: Map<number, number> = new Map();

  private udpList: socket.UDPSocket[] = [];
  private scanning: boolean = false;
  private ws: webSocket.WebSocket | null = null;
  private selectedHost: string = '';
  private selectedPort: number = DEFAULT_PORT;
  private authed: boolean = false;
  private pairRid: string = '';
  private pairToken: string = '';
  private pairPref: preferences.Preferences | null = null;
  private readonly collabProto: number = 3;
  private secure: E2eeSession | null = null;
  private e2eeHs: E2eeHandshake | null = null;
  private e2eeReady: boolean = false;
  private reconnectTimer: number = -1;
  private reconnectAttempt: number = 0;
  private bgRunning: boolean = false;
  private inviteUdp: socket.UDPSocket | null = null;
  private inviteRunning: boolean = false;
  private lastInviteKey: string = '';
  private lastInviteAt: number = 0;
  // 电脑端发来 purpose=files 的邀请：先弹「接收 / 忽略」确认卡片，点接收后再经 /ws/transfer 加密收文件。
  private fileOnlyMode: boolean = false;
  private fileReceiveTimer: number = -1;
  @State recvAskOpen: boolean = false;
  @State recvAskPc: string = '';
  @State recvAskCount: number = 0;
  @State recvAskBytes: number = 0;
  private recvAskHost: string = '';
  private recvAskPort: number = 0;
  private recvAskJob: string = '';
  @State recvPanelOpen: boolean = false;
  @State recvPanelDone: boolean = false;
  @State recvPanelError: string = '';
  @State recvPct: number = 0;
  @State recvTitleText: string = '正在连接电脑…';
  @State recvSubText: string = '等待电脑开始发送文件…';
  @State recvSpeedText: string = '速度 计算中…';
  @State recvEtaText: string = '剩余时间 计算中…';
  @State recvAvgText: string = '';
  private recvBatchExpected: number = 0;
  private recvBatchTotal: number = 0;
  private recvBatchDoneBytes: number = 0;
  private recvBatchDoneCount: number = 0;
  private recvActiveId: number = -1;
  private recvActiveName: string = '';
  private recvActiveDone: number = 0;
  private recvStartedAt: number = 0;
  private recvLastAt: number = 0;
  private recvLastBytes: number = 0;
  private recvBps: number = 0;
  private recvLastUiAt: number = 0;
  private recvEnded: boolean = false;
  private fileSizes: Map<number, number> = new Map();
  private fileGot: Map<number, number> = new Map();

  private captureStarted: boolean = false;
  private touchPoints: number[][] = [];
  private touchStart: number = 0;
  private fileFds: Map<number, number> = new Map();
  private fileNames: Map<number, string> = new Map();
  private lastPhoneClip: string = '';
  private lastPcClip: string = '';
  private clipTimer: number = -1;
  private warnedNoAccess: boolean = false;
  private presenceTimer: number = -1;
  private rescanManual: boolean = false;
  // 附近匿名发现（与 Android / Windows 端相同的 LUMFERRY_NEARBY_V1 协议，仅 Wi-Fi）
  private nearbyPref: preferences.Preferences | null = null;
  private nearbyListener: socket.UDPSocket | null = null;
  private nearbyListening: boolean = false;
  private nearbyPruneTimer: number = -1;
  private nearbyPeers: NearbyPeer[] = [];
  private nearbyTagCache: string = '';
  private nearbyTagEpoch: number = -1;
  private nearbyPacketCache: string = '';
  private nearbyPacketEpoch: number = -1;

  aboutToAppear(): void {
    DeviceProfile.init(getContext(this) as common.Context);
    this.deviceName = DeviceProfile.displayName();
    this.renameInput = this.deviceName;
    this.loadPairedDevices();
    this.loadReceivedFiles();
    ShareInbox.onPush = () => {
      this.pullSharedItems();
    };
    this.pullSharedItems();
    this.startInviteListener();
    this.startPresence();
    this.startPeerNearby();
    this.startPeerServer();
  }

  aboutToDisappear(): void {
    this.resolvePeerAsk(false);
    this.stopPeerServer();
    if (ShareInbox.onPush !== null) {
      ShareInbox.onPush = null;
    }
    if (this.shareCloseTimer >= 0) {
      clearTimeout(this.shareCloseTimer);
      this.shareCloseTimer = -1;
    }
    if (this.shareSender !== null) {
      this.shareSender.close();
      this.shareSender = null;
    }
    if (this.pendingSender !== null) {
      this.pendingSender.close();
      this.pendingSender = null;
    }
    if (this.sendResetTimer >= 0) {
      clearTimeout(this.sendResetTimer);
      this.sendResetTimer = -1;
    }
    this.stopPresence();
    this.stopPeerNearby();
    this.stopCollab();
    this.closeUdp();
    this.stopInviteListener();
    this.stopKeepAlive();
    if (this.clipTimer >= 0) {
      clearInterval(this.clipTimer);
      this.clipTimer = -1;
    }
  }

  /* ---------- 系统分享面板内容：展示、选择电脑并直传 ---------- */
  private pullSharedItems(): void {
    const items = ShareInbox.drain();
    if (items.length === 0) {
      return;
    }
    if (this.shareCloseTimer >= 0) {
      clearTimeout(this.shareCloseTimer);
      this.shareCloseTimer = -1;
    }
    if (this.shareSender !== null) {
      this.shareSender.close();
      this.shareSender = null;
    }
    this.shareSeq++;
    this.shareItems = items;
    this.shareOpen = true;
    this.shareSending = false;
    this.shareDone = false;
    this.shareError = false;
    this.shareProgress = 0;
    this.shareMessage = '';
    this.activeTab = 'send';
    this.loadPairedDevices();
    if (this.pairedDevices.length > 0 && !this.hasShareTarget()) {
      const first = this.pairedDevices[0];
      this.shareTarget = `${first.host}:${first.port}`;
    }
    this.log(`系统分享进入：${items.length} 项`);
  }

  private hasShareTarget(): boolean {
    for (let i = 0; i < this.pairedDevices.length; i++) {
      const p = this.pairedDevices[i];
      if (`${p.host}:${p.port}` === this.shareTarget) {
        return true;
      }
    }
    return false;
  }

  private closeShareSheet(): void {
    if (this.shareCloseTimer >= 0) {
      clearTimeout(this.shareCloseTimer);
      this.shareCloseTimer = -1;
    }
    if (this.shareSending && this.shareSender !== null) {
      this.shareSender.close();
      this.shareSender = null;
    }
    this.shareOpen = false;
    this.shareSending = false;
    this.shareItems = [];
    this.shareMessage = '';
    this.shareError = false;
    this.shareDone = false;
    this.shareProgress = 0;
  }

  private shareTargetDevice(): PairedDevice | null {
    for (let i = 0; i < this.pairedDevices.length; i++) {
      const p = this.pairedDevices[i];
      if (`${p.host}:${p.port}` === this.shareTarget) {
        return p;
      }
    }
    return null;
  }

  private readPairToken(host: string, port: number): string {
    const pref = this.getPairPref();
    if (pref === null) {
      return '';
    }
    try {
      const v = pref.getSync(`token_${host}:${port}`, '');
      return typeof v === 'string' ? v as string : '';
    } catch (e) {
      return '';
    }
  }

  private async sendSharedItems(): Promise<void> {
    if (this.shareSending) {
      return;
    }
    if (this.shareDone) {
      this.closeShareSheet();
      return;
    }
    if (this.shareItems.length === 0) {
      return;
    }
    const target = this.shareTargetDevice();
    if (target === null) {
      this.shareError = true;
      this.shareMessage = '还没有已配对电脑，请先在下方「协同电脑」里连接并完成一次 6 位码配对';
      return;
    }
    const token = this.readPairToken(target.host, target.port);
    if (token.length === 0) {
      this.shareError = true;
      this.shareMessage = '这台电脑的配对信息已失效，请先在下方重新连接一次';
      return;
    }
    this.shareSending = true;
    this.shareDone = false;
    this.shareError = false;
    this.shareProgress = 0;
    this.shareMessage = `正在连接「${target.name}」…`;
    const seq = this.shareSeq;
    const sender = new ShareSender(target.host, target.port, target.name, token);
    this.shareSender = sender;
    try {
      await sender.sendAll(this.shareItems, (pct: number, msg: string) => {
        if (seq !== this.shareSeq) {
          return;
        }
        this.shareProgress = pct;
        this.shareMessage = msg;
      });
      if (seq !== this.shareSeq) {
        return;
      }
      this.shareSender = null;
      this.shareSending = false;
      this.shareDone = true;
      this.shareError = false;
      this.shareProgress = 100;
      this.shareMessage = `已发送到「${target.name}」`;
      this.log(`分享内容已发送到 ${target.name}（端到端加密）`);
      this.toast(`已发送到「${target.name}」`);
      this.shareCloseTimer = setTimeout(() => {
        this.shareCloseTimer = -1;
        if (this.shareDone) {
          this.closeShareSheet();
        }
      }, 1400);
    } catch (e) {
      if (seq !== this.shareSeq) {
        return;
      }
      this.shareSender = null;
      this.shareSending = false;
      this.shareDone = false;
      this.shareError = true;
      const err = e as Error;
      const msg = (err !== undefined && err !== null && err.message !== undefined && err.message.length > 0)
        ? err.message : '发送失败，请重试';
      this.shareMessage = msg;
      this.log('分享发送失败：' + msg);
    }
  }

  private log(line: string): void {
    const time = new Date();
    const hh = time.getHours().toString().padStart(2, '0');
    const mm = time.getMinutes().toString().padStart(2, '0');
    const ss = time.getSeconds().toString().padStart(2, '0');
    const next = `[${hh}:${mm}:${ss}] ${line}\n${this.logText}`;
    this.logText = next.length > 2400 ? next.substring(0, 2400) : next;
  }

  private setStatus(s: string): void {
    this.status = s;
    this.log(s);
  }

  private toast(msg: string): void {
    try {
      promptAction.showToast({ message: msg, duration: 2000 });
    } catch (e) {
      console.warn('toast failed');
    }
  }

  private sleep(ms: number): Promise<void> {
    return new Promise<void>((resolve) => {
      setTimeout(() => resolve(), ms);
    });
  }

  private closeUdp(): void {
    const list = this.udpList;
    this.udpList = [];
    for (let i = 0; i < list.length; i++) {
      try {
        list[i].close();
      } catch (e) {
      }
    }
  }

  private isIPv4(s: string): boolean {
    const parts = s.split('.');
    if (parts.length !== 4) {
      return false;
    }
    for (let i = 0; i < 4; i++) {
      const v = Number.parseInt(parts[i], 10);
      if (Number.isNaN(v) || v < 0 || v > 255) {
        return false;
      }
    }
    return true;
  }

  // 由本机 IPv4 与掩码前缀计算定向广播地址（如 192.168.3.39/24 → 192.168.3.255）。
  // 很多手机（尤其鸿蒙 / 多网卡并存时）会丢弃 255.255.255.255 全局广播，定向广播更可靠。
  private broadcastOf(ip: string, prefixLength: number): string {
    const parts = ip.split('.');
    if (parts.length !== 4) {
      return '';
    }
    let num = 0;
    for (let i = 0; i < 4; i++) {
      const v = Number.parseInt(parts[i], 10);
      if (Number.isNaN(v) || v < 0 || v > 255) {
        return '';
      }
      num = ((num << 8) | v) >>> 0;
    }
    const prefix = (prefixLength > 0 && prefixLength <= 32) ? prefixLength : 24;
    const mask = prefix === 0 ? 0 : (0xFFFFFFFF << (32 - prefix)) >>> 0;
    const bcast = (num | ((~mask) >>> 0)) >>> 0;
    return `${(bcast >>> 24) & 255}.${(bcast >>> 16) & 255}.${(bcast >>> 8) & 255}.${bcast & 255}`;
  }

  private addTarget(list: string[], addr: string): void {
    const s = addr.trim();
    if (s.length === 0) {
      return;
    }
    for (let i = 0; i < list.length; i++) {
      if (list[i] === s) {
        return;
      }
    }
    list.push(s);
  }

  // 收集所有可用的局域网类型网络（Wi-Fi / 有线），并生成对应的定向广播目标。
  private async collectLanNets(targets: string[]): Promise<connection.NetHandle[]> {
    const handles: connection.NetHandle[] = [];
    try {
      const all: connection.NetHandle[] = await connection.getAllNets();
      for (let i = 0; i < all.length; i++) {
        const h = all[i];
        try {
          const caps: connection.NetCapabilities = await connection.getNetCapabilities(h);
          let isLan = false;
          for (let j = 0; j < caps.bearerTypes.length; j++) {
            const bt = caps.bearerTypes[j];
            if (bt === connection.NetBearType.BEARER_WIFI || bt === connection.NetBearType.BEARER_ETHERNET) {
              isLan = true;
            }
          }
          if (!isLan) {
            continue;
          }
          const props: connection.ConnectionProperties = await connection.getConnectionProperties(h);
          const links = props.linkAddresses;
          let foundV4 = false;
          for (let j = 0; j < links.length; j++) {
            const la = links[j];
            const addr = la.address.address;
            if (!this.isIPv4(addr)) {
              continue;
            }
            foundV4 = true;
            const bcast = this.broadcastOf(addr, la.prefixLength);
            if (bcast.length > 0 && bcast !== addr) {
              this.addTarget(targets, bcast);
            }
            this.log(`局域网网卡 ${props.interfaceName}: ${addr}/${la.prefixLength} → 广播 ${bcast}`);
          }
          if (foundV4) {
            handles.push(h);
          }
        } catch (e) {
          this.log('读取单个网络信息失败：' + JSON.stringify(e));
        }
      }
    } catch (e) {
      this.log('读取网络列表失败：' + JSON.stringify(e));
    }
    return handles;
  }

  // 每个 Wi-Fi / 有线网络单独建一个 UDP 套接字，并绑定到该网络。
  // 鸿蒙 7 等多网络并存（Wi-Fi + 蜂窝）时，不绑定网络会把广播发到错误网卡，导致搜不到电脑。
  private async openScanSocket(handle: connection.NetHandle | null, label: string): Promise<ScanSocket | null> {
    let udp: socket.UDPSocket | null = null;
    try {
      udp = socket.constructUDPSocketInstance();
      await udp.bind({ address: '0.0.0.0', port: 0, family: 1 });
      await udp.setExtraOptions({ broadcast: true });
      udp.on('message', (info: socket.SocketMessageInfo) => {
        this.handleDiscoveryMessage(info);
      });
      udp.on('error', (err: BusinessError) => {
        this.log('UDP 错误：' + err.message);
      });
      let bound = false;
      if (handle !== null) {
        try {
          await handle.bindSocket(udp);
          bound = true;
        } catch (e) {
          this.log(`绑定 ${label} 网络失败，改为默认网络发送：` + JSON.stringify(e));
        }
      }
      this.udpList.push(udp);
      return { udp: udp, label: label, bound: bound };
    } catch (e) {
      if (udp !== null) {
        try {
          udp.close();
        } catch (e2) {
        }
      }
      this.log(`创建 ${label} UDP 套接字失败：` + JSON.stringify(e));
      return null;
    }
  }

  /* 前台存在感广播：App 打开期间每 4 秒发一次发现探测（带设备名/型号/平台），
     电脑端收到后会把这台手机放到首页雷达的「待配对 App」圆球里；同时也能发现附近的电脑。 */
  private startPresence(): void {
    if (this.presenceTimer >= 0) {
      return;
    }
    this.startScan(true);
    this.presenceTimer = setInterval(() => {
      this.startScan(true);
    }, 4000);
  }

  private stopPresence(): void {
    if (this.presenceTimer >= 0) {
      clearInterval(this.presenceTimer);
      this.presenceTimer = -1;
    }
  }

  /* ==================== 附近匿名发现（HarmonyOS 端） ====================
     与 Android / Windows 端共用 LUMFERRY_NEARBY_V1 协议：
     - 本机首次启用时只在本机生成随机 16 字节 ID 与 32 字节密钥，存入应用私有
       preferences("lumferry_nearby")，不读取硬件标识、不上传，卸载应用即删除；
     - 只广播每 10 分钟轮换的 HMAC-SHA256 匿名标签与手机/平板形态，不含名称或型号；
     - 监听 UDP 53320：收到 Android 手机/平板广播的匿名存在包后，在附近设备列表里展示。 */

  private getNearbyPref(): preferences.Preferences | null {
    if (this.nearbyPref !== null) {
      return this.nearbyPref;
    }
    try {
      const ctx = getContext(this) as common.Context;
      this.nearbyPref = preferences.getPreferencesSync(ctx, { name: 'lumferry_nearby' });
      return this.nearbyPref;
    } catch (e) {
      return null;
    }
  }

  private isHexText(s: string): boolean {
    if (s === null || s === undefined || s.length === 0) {
      return false;
    }
    for (let i = 0; i < s.length; i++) {
      const c = s.charCodeAt(i);
      const ok = (c >= 48 && c <= 57) || (c >= 65 && c <= 70) || (c >= 97 && c <= 102);
      if (!ok) {
        return false;
      }
    }
    return true;
  }

  private randomHex(bytes: number): string {
    let out = '';
    try {
      const rnd = cryptoFramework.createRandom();
      const blob: cryptoFramework.DataBlob = rnd.generateRandomSync(bytes);
      const data = blob.data;
      for (let i = 0; i < data.length && i < bytes; i++) {
        const v = data[i] & 0xFF;
        out += (v < 16 ? '0' : '') + v.toString(16);
      }
    } catch (e) {
      out = '';
    }
    if (out.length !== bytes * 2) {
      out = '';
      for (let i = 0; i < bytes; i++) {
        const v = Math.floor(Math.random() * 256) & 0xFF;
        out += (v < 16 ? '0' : '') + v.toString(16);
      }
    }
    return out;
  }

  private ensureNearbySecret(): string {
    const pref = this.getNearbyPref();
    if (pref === null) {
      return '';
    }
    let secret = '';
    let id = '';
    try {
      const sv = pref.getSync('secret', '');
      if (typeof sv === 'string') {
        secret = sv as string;
      }
      const iv = pref.getSync('id', '');
      if (typeof iv === 'string') {
        id = iv as string;
      }
    } catch (e) {
    }
    let dirty = false;
    if (secret.length !== 64 || !this.isHexText(secret)) {
      secret = this.randomHex(32);
      dirty = true;
    }
    if (id.length !== 32 || !this.isHexText(id)) {
      id = this.randomHex(16);
      dirty = true;
    }
    if (dirty) {
      try {
        pref.putSync('secret', secret);
        pref.putSync('id', id);
        pref.flush().catch(() => {
        });
      } catch (e) {
      }
    }
    return secret.toLowerCase();
  }

  private nearbyShortId(): string {
    const pref = this.getNearbyPref();
    if (pref === null) {
      return 'LF-????-????';
    }
    try {
      const iv = pref.getSync('id', '');
      if (typeof iv === 'string' && (iv as string).length >= 8) {
        const up = (iv as string).toUpperCase();
        return 'LF-' + up.substring(0, 4) + '-' + up.substring(4, 8);
      }
    } catch (e) {
    }
    return 'LF-????-????';
  }

  private hexToBytes(hex: string): Uint8Array {
    const len = Math.floor(hex.length / 2);
    const out = new Uint8Array(len);
    for (let i = 0; i < len; i++) {
      out[i] = Number.parseInt(hex.substring(i * 2, i * 2 + 2), 16) & 0xFF;
    }
    return out;
  }

  private bytesToHex(data: Uint8Array, len: number): string {
    let out = '';
    const n = Math.min(len, data.length);
    for (let i = 0; i < n; i++) {
      const v = data[i] & 0xFF;
      out += (v < 16 ? '0' : '') + v.toString(16);
    }
    return out;
  }

  private nearbyTagAt(millis: number): string {
    const epoch = Math.floor(millis / 1000 / 600);
    if (this.nearbyTagEpoch === epoch && this.nearbyTagCache.length === 16) {
      return this.nearbyTagCache;
    }
    const secret = this.ensureNearbySecret();
    if (secret.length !== 64) {
      return '';
    }
    let tag = '';
    try {
      const keyBytes = this.hexToBytes(secret);
      const keyBlob: cryptoFramework.DataBlob = { data: keyBytes };
      const gen = cryptoFramework.createSymKeyGenerator('HMAC');
      const symKey = gen.convertKeySync(keyBlob);
      const mac = cryptoFramework.createMac('SHA256');
      mac.initSync(symKey);
      const msg = 'lumferry-nearby-v1:' + epoch;
      const msgBytes = new util.TextEncoder().encodeInto(msg);
      const msgBlob: cryptoFramework.DataBlob = { data: msgBytes };
      mac.updateSync(msgBlob);
      const sumBlob: cryptoFramework.DataBlob = mac.doFinalSync();
      tag = this.bytesToHex(sumBlob.data, 8);
    } catch (e) {
      console.warn('nearby hmac failed: ' + JSON.stringify(e));
      tag = '';
    }
    if (tag.length !== 16) {
      return '';
    }
    this.nearbyTagCache = tag;
    this.nearbyTagEpoch = epoch;
    return tag;
  }

  private nearbyKind(): string {
    try {
      const dt: string = deviceInfo.deviceType;
      if (dt === 'tablet' || dt === '2in1') {
        return 'tablet';
      }
    } catch (e) {
    }
    return 'phone';
  }

  private nearbyPacketText(): string {
    const now = Date.now();
    const epoch = Math.floor(now / 1000 / 600);
    if (this.nearbyPacketEpoch === epoch && this.nearbyPacketCache.length > 0) {
      return this.nearbyPacketCache;
    }
    const tag = this.nearbyTagAt(now);
    if (tag.length !== 16) {
      return '';
    }
    const msg = JSON.stringify({
      v: 1,
      t: this.nearbyKind(),
      tag: tag,
      e: epoch,
      proto: 3
    });
    const packet = 'LUMFERRY_NEARBY_V1:' + msg;
    this.nearbyPacketCache = packet;
    this.nearbyPacketEpoch = epoch;
    return packet;
  }

  private async startPeerNearby(): Promise<void> {
    if (this.nearbyListening) {
      return;
    }
    let udp: socket.UDPSocket | null = null;
    try {
      udp = socket.constructUDPSocketInstance();
      await udp.bind({ address: '0.0.0.0', port: DISCOVERY_PORT, family: 1 });
      try {
        await udp.setExtraOptions({ broadcast: true, reuseAddress: true });
      } catch (e) {
        // 部分系统版本在 bind 后不允许再改 reuseAddress；不影响单实例监听。
      }
      udp.on('message', (info: socket.SocketMessageInfo) => {
        this.handleNearbyPacket(info);
      });
      udp.on('error', (err: BusinessError) => {
        console.warn('nearby listener error: ' + err.message);
      });
      this.nearbyListener = udp;
      this.nearbyListening = true;
      if (this.nearbyPruneTimer < 0) {
        this.nearbyPruneTimer = setInterval(() => {
          this.pruneNearbyPeers();
        }, 1000);
      }
      this.log('附近匿名发现监听已启动：UDP ' + DISCOVERY_PORT);
    } catch (e) {
      if (udp !== null) {
        try {
          udp.close();
        } catch (e2) {
        }
      }
      this.log('附近匿名发现监听启动失败：' + JSON.stringify(e));
    }
  }

  private stopPeerNearby(): void {
    if (this.nearbyPruneTimer >= 0) {
      clearInterval(this.nearbyPruneTimer);
      this.nearbyPruneTimer = -1;
    }
    const s = this.nearbyListener;
    this.nearbyListener = null;
    this.nearbyListening = false;
    if (s !== null) {
      try {
        s.close();
      } catch (e) {
      }
    }
    this.nearbyPeers = [];
    this.peerDevices = [];
  }

  private handleNearbyPacket(info: socket.SocketMessageInfo): void {
    try {
      const text = buffer.from(info.message).toString('utf-8').trim();
      const src: string = info.remoteInfo.address;
      if (text.startsWith('LUMFERRY_PC_SEEK_V1')) {
        const reply = this.nearbyPacketText();
        const s = this.nearbyListener;
        if (reply.length > 0 && s !== null) {
          const bytes = new util.TextEncoder().encodeInto(reply);
          const msg: ArrayBuffer = bytes.buffer.slice(0);
          s.send({
            data: msg,
            address: { address: src, port: info.remoteInfo.port, family: 1 }
          }).catch(() => {
          });
        }
        return;
      }
      if (text.startsWith('LUMFERRY_NEARBY_V1:')) {
        this.handleNearbyPeerText(text, src);
      }
    } catch (e) {
      console.warn('bad nearby packet: ' + JSON.stringify(e));
    }
  }

  private handleNearbyPeerText(text: string, src: string): void {
    const prefix = 'LUMFERRY_NEARBY_V1:';
    const rest = text.substring(prefix.length).trim();
    if (!rest.startsWith('{') || src.length === 0) {
      return;
    }
    let obj: Record<string, Object>;
    try {
      obj = JSON.parse(rest) as Record<string, Object>;
    } catch (e) {
      return;
    }
    const tag = this.str(obj, 'tag').trim().toLowerCase();
    if (tag.length !== 16 || !this.isHexText(tag)) {
      return;
    }
    const ownTag = this.nearbyTagAt(Date.now());
    if (ownTag.length === 16 && ownTag === tag) {
      return;
    }
    const rawKind = this.str(obj, 't').trim().toLowerCase();
    const kind = rawKind === 'tablet' ? 'tablet' : 'phone';
    const label = kind === 'tablet' ? '平板' : '手机';
    const peer: NearbyPeer = {
      key: 'peer:' + src,
      name: '光埠快传' + label + ' · ' + tag.substring(0, 4).toUpperCase(),
      ip: src,
      tag: tag,
      kind: kind,
      via: 'wifi',
      seenAt: Date.now()
    };
    const next: NearbyPeer[] = [];
    let found = false;
    for (let i = 0; i < this.nearbyPeers.length; i++) {
      const old = this.nearbyPeers[i];
      if (old.key === peer.key) {
        next.push(peer);
        found = true;
      } else {
        next.push(old);
      }
    }
    if (!found) {
      next.push(peer);
    }
    this.nearbyPeers = next;
    this.peerDevices = next.slice();
  }

  private pruneNearbyPeers(): void {
    const now = Date.now();
    const next: NearbyPeer[] = [];
    let changed = false;
    for (let i = 0; i < this.nearbyPeers.length; i++) {
      const p = this.nearbyPeers[i];
      if (now - p.seenAt <= 16000) {
        next.push(p);
      } else {
        changed = true;
      }
    }
    if (changed) {
      this.nearbyPeers = next;
      this.peerDevices = next.slice();
    }
  }

  private async startScan(quiet: boolean = false): Promise<void> {
    if (this.scanning) {
      if (!quiet) {
        this.rescanManual = true;
        this.setStatus('正在扫描同一局域网内的电脑…');
      }
      return;
    }
    this.scanning = true;
    this.closeUdp();
    if (!quiet) {
      this.devices = [];
      this.scanningView = true;
      this.setStatus('正在扫描同一局域网内的电脑…');
    }
    try {
      const targets: string[] = [];
      this.addTarget(targets, '255.255.255.255');
      const handles = await this.collectLanNets(targets);
      const socks: ScanSocket[] = [];
      for (let i = 0; i < handles.length; i++) {
        const s = await this.openScanSocket(handles[i], `局域网网络 #${i + 1}`);
        if (s !== null) {
          socks.push(s);
        }
      }
      let boundCount = 0;
      for (let i = 0; i < socks.length; i++) {
        if (socks[i].bound) {
          boundCount++;
        }
      }
      // 没有拿到可绑定网络（或绑定失败）时，再建一个默认网络套接字兜底。
      if (boundCount === 0 || socks.length === 0) {
        const fallback = await this.openScanSocket(null, '默认网络');
        if (fallback !== null) {
          socks.push(fallback);
        }
      }
      if (socks.length === 0) {
        if (!quiet) {
          this.setStatus('扫描失败：无法创建 UDP 套接字');
        }
        return;
      }
      if (!quiet) {
        this.log(`开始发现广播：${targets.join(' / ')}（${socks.length} 个套接字）`);
      }
      const phoneName = DeviceProfile.displayName();
      let phoneModel = DeviceProfile.modelName();
      if (phoneModel === 'HarmonyOS') {
        try {
          const mn: string = deviceInfo.marketName;
          const pm: string = deviceInfo.productModel;
          if (pm !== undefined && pm !== null && pm.length > 0) {
            phoneModel = pm;
          } else if (mn !== undefined && mn !== null && mn.length > 0) {
            phoneModel = mn;
          }
        } catch (e) {
        }
      }
      const hello = JSON.stringify({ t: 'lumferry-phone', v: 1, name: phoneName, model: phoneModel, platform: 'harmony' });
      const bytes = new util.TextEncoder().encodeInto('LUMFERRY_DISCOVER_V1:' + hello);
      const msg: ArrayBuffer = bytes.buffer.slice(0);
      // 同一轮扫描里顺带广播匿名存在包，局域网里的 Android 手机 / 平板和电脑都能收到并互相发现。
      const nearbyText = this.nearbyPacketText();
      let nearbyMsg: ArrayBuffer | null = null;
      if (nearbyText.length > 0) {
        const nb = new util.TextEncoder().encodeInto(nearbyText);
        nearbyMsg = nb.buffer.slice(0);
      }
      let loggedErr = false;
      const rounds = quiet ? 2 : 3;
      const roundGap = quiet ? 250 : 380;
      for (let round = 0; round < rounds; round++) {
        for (let i = 0; i < socks.length; i++) {
          for (let j = 0; j < targets.length; j++) {
            try {
              await socks[i].udp.send({ data: msg, address: { address: targets[j], port: DISCOVERY_PORT, family: 1 } });
            } catch (e) {
              if (!quiet && !loggedErr) {
                loggedErr = true;
                this.log(`广播发送失败（${targets[j]} / ${socks[i].label}）：` + JSON.stringify(e));
              }
            }
            if (nearbyMsg !== null) {
              try {
                await socks[i].udp.send({ data: nearbyMsg, address: { address: targets[j], port: DISCOVERY_PORT, family: 1 } });
              } catch (e) {
              }
            }
          }
        }
        await this.sleep(roundGap);
      }
      await this.sleep(quiet ? 300 : 1100);
      if (!quiet) {
        if (this.devices.length === 0) {
          this.setStatus('没有发现电脑，可手动输入电脑 IP 直连');
          this.toast('没有发现电脑，请确认电脑端光埠快传已打开且防火墙允许局域网访问');
        } else {
          this.setStatus(`发现 ${this.devices.length} 台电脑`);
        }
      }
    } catch (e) {
      if (!quiet) {
        this.setStatus('扫描失败：' + JSON.stringify(e));
      }
    } finally {
      this.closeUdp();
      this.scanning = false;
      if (!quiet) {
        this.scanningView = false;
      }
      if (this.rescanManual) {
        this.rescanManual = false;
        this.startScan(false);
      }
    }
  }

  private handleDiscoveryMessage(info: socket.SocketMessageInfo): void {
    try {
      const text = buffer.from(info.message).toString('utf-8').trim();
      if (text.startsWith('LUMFERRY_NEARBY_V1:')) {
        this.handleNearbyPeerText(text, info.remoteInfo.address);
        return;
      }
      const obj: Record<string, Object> = JSON.parse(text) as Record<string, Object>;
      if (this.str(obj, 't') === 'lumferry-pc') {
        const ip: string = info.remoteInfo.address;
        let port = this.num(obj, 'port');
        if (port <= 0) {
          port = DEFAULT_PORT;
        }
        const name = this.str(obj, 'name');
        const d: DeviceInfo = {
          name: name.length > 0 ? name : 'Lumferry PC',
          ip: ip,
          port: port
        };
        const key = `${ip}:${port}`;
        for (let i = 0; i < this.devices.length; i++) {
          const existing = this.devices[i];
          if (`${existing.ip}:${existing.port}` === key) {
            return;
          }
        }
        const list = this.devices.slice();
        list.push(d);
        this.devices = list;
      }
    } catch (e) {
      console.warn('bad discovery reply: ' + JSON.stringify(e));
    }
  }

  private selectDevice(ip: string, port: number, label: string): void {
    this.selectedHost = ip;
    this.selectedPort = port;
    this.selectedKey = `${ip}:${port}`;
    this.setStatus('已选择电脑：' + label);
  }

  private useManual(): void {
    let s = this.manualInput.trim();
    if (s.length === 0) {
      this.toast('请输入电脑 IP，例如 192.168.3.39:53319');
      return;
    }
    let host = s;
    let port = DEFAULT_PORT;
    const idx = s.lastIndexOf(':');
    if (idx > 0) {
      host = s.substring(0, idx).trim();
      const parsed = Number.parseInt(s.substring(idx + 1).trim());
      if (!Number.isNaN(parsed) && parsed > 0) {
        port = parsed;
      }
    }
    this.selectDevice(host, port, `${host}:${port}`);
  }

  private openAccessibilitySettings(): void {
    try {
      const ctx = getContext(this) as common.UIAbilityContext;
      ctx.startAbility({
        action: 'ohos.settings.accessibility'
      }).then(() => {
        this.toast('请在无障碍中找到「光埠快传 · 电脑远程控制」并开启');
      }).catch((err: BusinessError) => {
        this.toast('请到 设置 → 辅助功能 → 无障碍 中开启「光埠快传 · 电脑远程控制」');
        this.log('打开无障碍设置失败：' + err.message);
      });
    } catch (e) {
      this.toast('请到 设置 → 辅助功能 → 无障碍 中开启「光埠快传 · 电脑远程控制」');
    }
  }

  private startOrStop(): void {
    if (this.running || this.ws !== null) {
      this.stopCollab();
      return;
    }
    if (this.selectedHost.length === 0) {
      this.toast('请先扫描并选择电脑，或手动输入电脑地址');
      return;
    }
    if (!AccessBridge.isReady()) {
      this.log('提示：未开启无障碍时电脑只能看屏幕，不能点击/滑动手机');
    }
    this.running = true;
    this.reconnectAttempt = 0;
    this.warnedNoAccess = false;
    this.startKeepAlive();
    this.connectWebSocket();
  }

  private stopCollab(): void {
    this.running = false;
    this.fileOnlyMode = false;
    this.clearFileReceiveTimeout();
    this.authed = false;
    this.autoSendAfterPair = false;
    this.pairRequired = false;
    this.pairError = '';
    this.pairCode = '';
    this.pairRid = '';
    this.clearReconnectTimer();
    this.reconnectAttempt = 0;
    this.stopKeepAlive();
    const old = this.ws;
    const sec = this.secure;
    const wasEncrypted = this.e2eeReady;
    this.ws = null;
    this.secure = null;
    this.e2eeHs = null;
    this.e2eeReady = false;
    if (old !== null) {
      if (this.connected && wasEncrypted && sec !== null) {
        try {
          const env = sec.seal(E2EE_KIND_TEXT, utf8Encode('{"t":"bye"}'));
          old.send(toArrayBuffer(env)).catch(() => {
          });
        } catch (e) {
        }
      }
      try {
        old.close();
      } catch (e) {
      }
    }
    this.connected = false;
    this.stopCapture();
    if (this.clipTimer >= 0) {
      clearInterval(this.clipTimer);
      this.clipTimer = -1;
    }
    this.setStatus('已停止协同');
  }

  /** 电脑端直接发文件：只走 /ws/transfer 加密收文件，不启动录屏、不进入投屏页。 */
  private startFileReceive(pcName: string, ip: string, port: number): void {
    this.selectDevice(ip, port, pcName);
    this.fileOnlyMode = true;
    this.running = true;
    this.reconnectAttempt = 0;
    this.warnedNoAccess = false;
    this.autoSendAfterPair = false;
    this.startKeepAlive();
    this.armFileReceiveTimeout();
    this.toast(`正在连接电脑「${pcName}」接收文件…`);
    this.log(`已接受电脑「${pcName}」的文件发送，正在建立加密连接…`);
    this.connectWebSocket();
  }

  private acceptRecvAsk(): void {
    const pc = this.recvAskPc;
    const ip = this.recvAskHost;
    const port = this.recvAskPort;
    const count = this.recvAskCount;
    const bytes = this.recvAskBytes;
    this.recvAskOpen = false;
    this.recvBatchExpected = Math.max(0, count);
    this.recvBatchTotal = Math.max(0, bytes);
    this.recvBatchDoneBytes = 0;
    this.recvBatchDoneCount = 0;
    this.recvActiveId = -1;
    this.recvActiveName = '';
    this.recvActiveDone = 0;
    this.recvStartedAt = 0;
    this.recvLastAt = 0;
    this.recvLastBytes = 0;
    this.recvBps = 0;
    this.recvLastUiAt = 0;
    this.recvEnded = false;
    this.recvPanelDone = false;
    this.recvPanelError = '';
    this.recvAvgText = '';
    this.recvPct = 0;
    this.recvTitleText = `正在连接「${pc}」…`;
    this.recvSubText = '等待电脑开始发送文件…';
    this.recvSpeedText = '正在建立端到端加密通道…';
    this.recvEtaText = '';
    this.recvPanelOpen = true;
    this.startFileReceive(pc, ip, port);
  }

  private declineRecvAsk(): void {
    const pc = this.recvAskPc;
    const host = this.recvAskHost;
    const port = this.recvAskPort;
    const job = this.recvAskJob;
    this.recvAskOpen = false;
    this.toast(`已忽略电脑「${pc}」发来的文件`);
    this.log(`已忽略电脑「${pc}」发来的文件`);
    this.declineFileJob(host, port, job);
  }

  private declineFileJob(host: string, port: number, job: string): void {
    if (job.length === 0 || host.length === 0 || port <= 0) {
      return;
    }
    try {
      const req = http.createHttp();
      req.request(`http://${host}:${port}/api/app/decline`, {
        method: http.RequestMethod.POST,
        header: { 'Content-Type': 'application/json' },
        extraData: JSON.stringify({ job: job }),
        connectTimeout: 2500,
        readTimeout: 2500
      }).then(() => {
        req.destroy();
      }).catch(() => {
        req.destroy();
      });
    } catch (e) {
    }
  }

  private fmtRate(bps: number): string {
    if (bps < 1024) {
      return `${Math.max(0, Math.round(bps))} B/s`;
    }
    if (bps < 1024 * 1024) {
      return `${(bps / 1024).toFixed(1)} KB/s`;
    }
    return `${(bps / (1024 * 1024)).toFixed(1)} MB/s`;
  }

  private fmtEta(sec: number): string {
    if (sec <= 1) {
      return '不到 1 秒';
    }
    if (sec < 60) {
      return `${Math.ceil(sec)} 秒`;
    }
    return `${Math.floor(sec / 60)} 分 ${Math.ceil(sec % 60)} 秒`;
  }

  private refreshRecvPanel(): void {
    if (!this.recvPanelOpen || this.recvEnded) {
      return;
    }
    const now = Date.now();
    const agg = this.recvBatchDoneBytes + (this.recvActiveId >= 0 ? this.recvActiveDone : 0);
    const total = this.recvBatchTotal;
    if (this.recvStartedAt === 0 && agg > 0) {
      this.recvStartedAt = now;
    }
    if (this.recvLastAt === 0) {
      this.recvLastAt = now;
      this.recvLastBytes = agg;
    } else {
      const dt = now - this.recvLastAt;
      if (dt >= 200) {
        const inst = (agg - this.recvLastBytes) * 1000 / dt;
        if (inst >= 0) {
          this.recvBps = this.recvBps <= 0 ? inst : this.recvBps * 0.65 + inst * 0.35;
        }
        this.recvLastAt = now;
        this.recvLastBytes = agg;
      }
    }
    let rate = this.recvBps;
    if (rate <= 0 && this.recvStartedAt > 0 && now > this.recvStartedAt && agg > 0) {
      rate = agg * 1000 / (now - this.recvStartedAt);
    }
    const pct = total > 0 ? Math.min(100, Math.floor(agg * 100 / total)) : 0;
    this.recvPct = pct;
    if (this.recvBatchExpected > 1) {
      const idx = Math.min(this.recvBatchExpected, this.recvBatchDoneCount + 1);
      this.recvTitleText = `正在接收文件 · 第 ${idx}/${this.recvBatchExpected} 个`;
    } else {
      this.recvTitleText = '正在接收文件';
    }
    const namePart = this.recvActiveName.length > 0 ? `「${this.recvActiveName}」 · ` : '';
    const totalPart = total > 0 ? this.fmtBytes(total) : '大小计算中';
    this.recvSubText = `${namePart}${this.fmtBytes(agg)} / ${totalPart} · ${pct}%`;
    if (agg <= 0) {
      this.recvSpeedText = '正在建立端到端加密通道…';
      this.recvEtaText = '';
    } else {
      this.recvSpeedText = rate > 1 ? `速度 ${this.fmtRate(rate)}` : '速度 计算中…';
      if (total > 0 && agg >= total) {
        this.recvEtaText = '剩余时间 即将完成';
      } else if (total > 0 && rate > 1) {
        this.recvEtaText = `剩余时间 ${this.fmtEta(Math.ceil((total - agg) / rate))}`;
      } else {
        this.recvEtaText = '剩余时间 计算中…';
      }
    }
  }

  private successRecvPanel(doneCount: number): void {
    if (this.recvEnded) {
      return;
    }
    this.recvEnded = true;
    if (doneCount > 0) {
      this.recvBatchDoneCount = doneCount;
    }
    this.recvActiveId = -1;
    this.recvActiveName = '';
    this.recvPanelDone = true;
    this.recvPanelError = '';
    this.recvPct = 100;
    const now = Date.now();
    const elapsedMs = this.recvStartedAt > 0 ? Math.max(1, now - this.recvStartedAt) : 1;
    const avg = this.recvBatchTotal > 0 ? this.recvBatchTotal * 1000 / elapsedMs : 0;
    this.recvTitleText = '✓ 接收完成';
    this.recvSubText = `已收到 ${this.recvBatchDoneCount} 个文件 · 保存到应用接收目录`;
    this.recvSpeedText = '';
    this.recvEtaText = '';
    this.recvAvgText = this.recvBatchTotal > 0
      ? `总大小 ${this.fmtBytes(this.recvBatchTotal)} · 平均速度 ${this.fmtRate(avg)} · 用时 ${this.fmtEta(elapsedMs / 1000)}`
      : '端到端加密传输已完成';
  }

  private failRecvPanel(err: string): void {
    if (this.recvEnded) {
      return;
    }
    this.recvEnded = true;
    this.recvActiveId = -1;
    this.recvActiveName = '';
    this.recvPanelDone = false;
    this.recvPanelError = err.length > 0 ? err : '传输未完成';
    this.recvTitleText = '✕ 接收失败';
    this.recvSubText = this.recvPanelError;
    this.recvSpeedText = '';
    this.recvEtaText = '';
    this.recvAvgText = '请确认手机与电脑在同一 Wi-Fi，或让电脑重新发送';
  }

  private armFileReceiveTimeout(): void {
    this.clearFileReceiveTimeout();
    this.fileReceiveTimer = setTimeout(() => {
      this.fileReceiveTimer = -1;
      if (this.fileOnlyMode && this.running) {
        this.log('未收到电脑发来的文件（请确认电脑端与手机端均为最新版）');
        this.failRecvPanel('等待电脑发送文件超时，请重试');
        this.finishFileReceive();
      }
    }, 15000);
  }

  private clearFileReceiveTimeout(): void {
    if (this.fileReceiveTimer >= 0) {
      clearTimeout(this.fileReceiveTimer);
      this.fileReceiveTimer = -1;
    }
  }

  private finishFileReceive(): void {
    if (!this.fileOnlyMode) {
      return;
    }
    this.clearFileReceiveTimeout();
    this.running = false;
    this.authed = false;
    this.fileOnlyMode = false;
    this.clearReconnectTimer();
    this.reconnectAttempt = 0;
    this.stopKeepAlive();
    const old = this.ws;
    this.ws = null;
    this.secure = null;
    this.e2eeHs = null;
    this.e2eeReady = false;
    this.connected = false;
    if (old !== null) {
      try {
        old.close();
      } catch (e) {
      }
    }
    this.stopCapture();
    this.setStatus('已接收电脑发来的文件');
  }

  private pairKey(): string {
    return 'token_' + this.selectedHost + ':' + this.selectedPort;
  }

  private getPairPref(): preferences.Preferences | null {
    if (this.pairPref !== null) {
      return this.pairPref;
    }
    try {
      const ctx = getContext(this) as common.UIAbilityContext;
      this.pairPref = preferences.getPreferencesSync(ctx, { name: 'lumferry_pair' });
    } catch (e) {
      this.log('配对信息存储不可用：' + JSON.stringify(e));
    }
    return this.pairPref;
  }

  private loadPairToken(): void {
    const pref = this.getPairPref();
    if (pref === null) {
      this.pairToken = '';
      return;
    }
    try {
      const v = pref.getSync(this.pairKey(), '');
      this.pairToken = typeof v === 'string' ? v as string : '';
    } catch (e) {
      this.pairToken = '';
    }
  }

  private savePairToken(tok: string): void {
    this.pairToken = tok;
    const pref = this.getPairPref();
    if (pref === null) {
      return;
    }
    try {
      pref.putSync(this.pairKey(), tok);
      const name = this.selectedPcName();
      if (name.length > 0) {
        pref.putSync('name_' + this.selectedHost + ':' + this.selectedPort, name);
      }
      pref.flush().catch(() => {
      });
      this.loadPairedDevices();
    } catch (e) {
      this.log('保存配对令牌失败');
    }
  }

  private clearPairToken(): void {
    this.pairToken = '';
    const pref = this.getPairPref();
    if (pref === null) {
      return;
    }
    try {
      pref.deleteSync(this.pairKey());
      pref.deleteSync('name_' + this.selectedHost + ':' + this.selectedPort);
      pref.flush().catch(() => {
      });
      this.loadPairedDevices();
    } catch (e) {
    }
  }

  private savePcName(name: string): void {
    if (name.length === 0) {
      return;
    }
    const pref = this.getPairPref();
    if (pref === null) {
      return;
    }
    try {
      pref.putSync('name_' + this.selectedHost + ':' + this.selectedPort, name);
      pref.flush().catch(() => {
      });
      this.loadPairedDevices();
    } catch (e) {
    }
  }

  private selectedPcName(): string {
    const key = this.selectedHost + ':' + this.selectedPort;
    for (let i = 0; i < this.pairedDevices.length; i++) {
      const p = this.pairedDevices[i];
      if (`${p.host}:${p.port}` === key && p.name.length > 0) {
        return p.name;
      }
    }
    for (let i = 0; i < this.devices.length; i++) {
      const d = this.devices[i];
      if (`${d.ip}:${d.port}` === key) {
        return d.name;
      }
    }
    const saved = this.savedNameFor(this.selectedHost, this.selectedPort);
    return saved.length > 0 ? saved : this.selectedHost;
  }

  private loadPairedDevices(): void {
    const pref = this.getPairPref();
    if (pref === null) {
      this.pairedDevices = [];
      return;
    }
    try {
      const all = pref.getAllSync() as Record<string, Object>;
      const keys = Object.keys(all);
      const list: PairedDevice[] = [];
      for (let i = 0; i < keys.length; i++) {
        const k = keys[i];
        if (!k.startsWith('token_')) {
          continue;
        }
        const tok = all[k];
        if (typeof tok !== 'string' || (tok as string).length === 0) {
          continue;
        }
        const addr = k.substring(6);
        const idx = addr.lastIndexOf(':');
        if (idx <= 0) {
          continue;
        }
        const h = addr.substring(0, idx).trim();
        let p = DEFAULT_PORT;
        const parsed = Number.parseInt(addr.substring(idx + 1).trim());
        if (!Number.isNaN(parsed) && parsed > 0) {
          p = parsed;
        }
        const nv = all['name_' + addr];
        const n = (typeof nv === 'string' && (nv as string).length > 0) ? nv as string : h;
        list.push({ name: n, host: h, port: p });
      }
      list.sort((a: PairedDevice, b: PairedDevice) => `${a.name}${a.host}:${a.port}`.localeCompare(`${b.name}${b.host}:${b.port}`));
      this.pairedDevices = list;
    } catch (e) {
      this.pairedDevices = [];
    }
  }

  /** 已配对电脑一键连接：直接使用已保存令牌重新握手，免配对码。 */
  private connectPaired(p: PairedDevice): void {
    if (this.running && this.selectedHost === p.host && this.selectedPort === p.port && this.ws !== null) {
      this.toast(`已连接到「${p.name}」`);
      return;
    }
    if (this.running || this.ws !== null) {
      this.stopCollab();
    }
    this.selectDevice(p.host, p.port, `${p.name} · ${p.host}:${p.port}`);
    this.toast(`正在连接已配对电脑「${p.name}」…`);
    this.startOrStop();
  }

  /* ---------- HarmonyOS 前台服务保活（长时任务）与断线自动重连 ---------- */
  private async startKeepAlive(): Promise<void> {
    if (this.bgRunning) {
      return;
    }
    try {
      const ctx = getContext(this) as common.UIAbilityContext;
      const info: wantAgent.WantAgentInfo = {
        wants: [{
          bundleName: ctx.abilityInfo.bundleName,
          abilityName: ctx.abilityInfo.name
        }],
        actionType: wantAgent.OperationType.START_ABILITY,
        requestCode: 0,
        actionFlags: [wantAgent.WantAgentFlags.UPDATE_PRESENT_FLAG]
      };
      const agent: WantAgent = await wantAgent.getWantAgent(info);
      await backgroundTaskManager.startBackgroundRunning(ctx,
        backgroundTaskManager.BackgroundMode.MULTI_DEVICE_CONNECTION, agent);
      this.bgRunning = true;
      this.log('已开启前台服务保活（多设备互联长时任务）');
    } catch (e) {
      this.log('前台服务保活启动失败：' + JSON.stringify(e));
    }
  }

  private async stopKeepAlive(): Promise<void> {
    if (!this.bgRunning) {
      return;
    }
    this.bgRunning = false;
    try {
      const ctx = getContext(this) as common.UIAbilityContext;
      await backgroundTaskManager.stopBackgroundRunning(ctx);
    } catch (e) {
      this.log('停止前台服务保活失败：' + JSON.stringify(e));
    }
  }

  private clearReconnectTimer(): void {
    if (this.reconnectTimer >= 0) {
      clearTimeout(this.reconnectTimer);
      this.reconnectTimer = -1;
    }
  }

  private scheduleReconnect(reason: string): void {
    if (!this.running || this.ws !== null || this.reconnectTimer >= 0) {
      return;
    }
    const delay = Math.min(15000, 2000 * (1 << Math.min(this.reconnectAttempt, 3)));
    this.reconnectAttempt++;
    const sec = Math.round(delay / 1000);
    this.setStatus(`连接已断开，${sec} 秒后自动重连（已配对免配对、端到端加密）…`);
    this.log('准备自动重连：' + reason);
    this.reconnectTimer = setTimeout(() => {
      this.reconnectTimer = -1;
      if (this.running && this.ws === null) {
        this.connectWebSocket();
      }
    }, delay);
  }

  /* ---------- 低功耗 UDP 协同邀请监听：电脑首页把已配对手机拖到本机时自动回连 ---------- */
  private async startInviteListener(): Promise<void> {
    if (this.inviteRunning) {
      return;
    }
    this.inviteRunning = true;
    try {
      const udp = socket.constructUDPSocketInstance();
      await udp.bind({ address: '0.0.0.0', port: INVITE_PORT, family: 1 });
      this.inviteUdp = udp;
      udp.on('message', (info: socket.SocketMessageInfo) => {
        this.handleInviteMessage(info);
      });
      udp.on('error', (err: BusinessError) => {
        this.log('协同邀请监听 UDP 错误：' + err.message);
      });
    } catch (e) {
      this.inviteRunning = false;
      this.inviteUdp = null;
      this.log('协同邀请监听未启用：' + JSON.stringify(e));
    }
  }

  private stopInviteListener(): void {
    this.inviteRunning = false;
    if (this.inviteUdp !== null) {
      try {
        this.inviteUdp.close();
      } catch (e) {
      }
      this.inviteUdp = null;
    }
  }

  private handleInviteMessage(info: socket.SocketMessageInfo): void {
    if (!this.inviteRunning) {
      return;
    }
    try {
      const text = buffer.from(info.message).toString('utf-8');
      const obj: Record<string, Object> = JSON.parse(text) as Record<string, Object>;
      if (this.str(obj, 't') !== 'lumferry-invite') {
        return;
      }
      const ip = info.remoteInfo.address;
      let port = this.num(obj, 'port');
      if (port <= 0) {
        port = DEFAULT_PORT;
      }
      const addr = `${ip}:${port}`;
      const now = Date.now();
      if (this.lastInviteKey === addr && now - this.lastInviteAt < 4000) {
        return;
      }
      this.lastInviteKey = addr;
      this.lastInviteAt = now;
      const pref = this.getPairPref();
      const tok = pref === null ? '' : pref.getSync('token_' + addr, '');
      if (typeof tok !== 'string' || (tok as string).length === 0) {
        // 未配对的电脑：只有电脑端明确发来 start 邀请（首页点按/拖拽待配对手机圆球）才自动进入配对流程。
        if (!this.flag(obj, 'start') || this.running) {
          return;
        }
        let inviteName = this.str(obj, 'name');
        if (inviteName.length === 0) {
          inviteName = `${ip}:${port}`;
        }
        this.toast(`电脑「${inviteName}」想与你协同，正在建立配对…`);
        this.selectDevice(ip, port, inviteName);
        this.startOrStop();
        return;
      }
      if (this.running && this.selectedHost === ip && this.selectedPort === port) {
        return;
      }
      if (pref === null) {
        return;
      }
      const saved = pref.getSync('name_' + addr, '');
      let showName = typeof saved === 'string' && (saved as string).length > 0 ? saved as string : this.str(obj, 'name');
      if (showName.length === 0) {
        showName = '电脑';
      }
      if (this.str(obj, 'purpose') === 'files') {
        // 电脑拖文件到本机圆球/发送台直发：先弹确认卡片，点「接收」后才静默建立加密通道收文件。
        if (this.running || this.recvAskOpen) {
          return;
        }
        this.recvAskPc = showName;
        this.recvAskHost = ip;
        this.recvAskPort = port;
        this.recvAskCount = this.num(obj, 'count');
        this.recvAskBytes = this.num(obj, 'bytes');
        this.recvAskJob = this.str(obj, 'job');
        this.recvAskOpen = true;
        return;
      }
      this.toast(`电脑「${showName}」发起了协同邀请，正在连接…`);
      this.connectPaired({ name: showName, host: ip, port: port });
    } catch (e) {
    }
  }

  private submitPairCode(): void {
    const code = this.pairCode.trim();
    if (code.length !== 6 || !/^\d{6}$/.test(code)) {
      this.pairError = '请输入 6 位数字配对码';
      return;
    }
    if (!this.connected) {
      this.pairError = '连接已断开，请重新开始协同';
      return;
    }
    if (!this.e2eeReady) {
      this.pairError = '端到端加密仍在协商，请稍候再试';
      return;
    }
    const msg: Record<string, Object> = {
      't': 'pair',
      'rid': this.pairRid,
      'code': code
    };
    this.pairError = '';
    this.sendText(JSON.stringify(msg));
    this.setStatus('已提交配对码，等待电脑确认…');
  }

  private connectWebSocket(): void {
    const host = this.selectedHost;
    const port = this.selectedPort;
    this.loadPairToken();
    this.authed = false;
    this.pairRequired = false;
    this.pairError = '';
    this.pairCode = '';
    this.pairRid = '';
    this.secure = null;
    this.e2eeHs = null;
    this.e2eeReady = false;
    this.setStatus(`正在连接 ${host}:${port}…`);
    const ws = webSocket.createWebSocket();
    this.ws = ws;
    ws.on('open', (err: BusinessError, value: Object) => {
      if (this.ws !== ws) {
        return;
      }
      this.connected = true;
      this.authed = false;
      this.secure = null;
      this.e2eeHs = null;
      this.e2eeReady = false;
      this.log('WebSocket 已连接，开始端到端加密握手：' + JSON.stringify(value));
      this.setStatus('已连接电脑 · 正在协商端到端加密…');
      this.beginE2eeHandshake();
    });
    ws.on('message', (err: BusinessError, value: string | ArrayBuffer) => {
      if (this.ws !== ws) {
        return;
      }
      if (typeof value === 'string') {
        // 建立加密后不再接受任何明文消息（防降级）；握手前只处理 e2ee / reject。
        this.handlePlainText(value);
      } else {
        this.handleIncomingBinary(value as ArrayBuffer);
      }
    });
    ws.on('close', (err: BusinessError, value: webSocket.CloseResult) => {
      if (this.ws !== ws) {
        return;
      }
      this.ws = null;
      this.connected = false;
      this.authed = false;
      this.secure = null;
      this.e2eeHs = null;
      this.e2eeReady = false;
      this.pairRequired = false;
      this.pairError = '';
      this.stopCapture();
      const reason = value ? `${value.code} ${value.reason}` : '连接已断开';
      if (this.running) {
        this.scheduleReconnect(reason);
      } else {
        this.setStatus('连接已断开：' + reason);
      }
    });
    ws.on('error', (err: BusinessError) => {
      if (this.ws !== ws) {
        return;
      }
      this.log('网络错误：' + err.message);
    });
    ws.connect(`ws://${host}:${port}${this.fileOnlyMode ? '/ws/transfer' : '/ws/app'}`).catch((err: BusinessError) => {
      if (this.ws !== ws) {
        return;
      }
      this.ws = null;
      this.connected = false;
      this.authed = false;
      this.e2eeReady = false;
      this.secure = null;
      this.e2eeHs = null;
      this.pairRequired = false;
      this.pairError = '';
      if (this.running) {
        this.scheduleReconnect(err.message);
      } else {
        this.setStatus('连接失败：' + err.message);
      }
    });
  }

  private async beginE2eeHandshake(): Promise<void> {
    const wsRef = this.ws;
    try {
      const hs = await newE2eeHandshake();
      if (this.ws !== wsRef || !this.connected) {
        return;
      }
      this.e2eeHs = hs;
      this.sendHello(hs.pubB64);
    } catch (e) {
      this.log('生成端到端加密密钥失败：' + JSON.stringify(e));
      if (this.ws === wsRef) {
        this.stopCollab();
        this.setStatus('端到端加密初始化失败，连接已终止');
      }
    }
  }

  private async completeE2eeHandshake(pcPubB64: string, pcSas: string, pcAlg: string, pcVer: number): Promise<void> {
    const hs = this.e2eeHs;
    const wsRef = this.ws;
    if (hs === null || wsRef === null || this.e2eeReady) {
      return;
    }
    if (pcVer !== E2EE_VERSION || pcAlg !== E2EE_ALG) {
      this.stopCollab();
      this.setStatus('电脑端加密协议不兼容，请更新电脑端后再试');
      return;
    }
    try {
      const session = await finishE2eeHandshake(hs, pcPubB64);
      if (this.ws !== wsRef) {
        return;
      }
      if (pcSas.length > 0 && pcSas !== session.sas) {
        throw new Error('安全校验码不一致');
      }
      this.secure = session;
      this.e2eeReady = true;
      this.log('端到端加密已建立（' + E2EE_ALG + '，校验码 ' + session.sas + '）');
      const auth: Record<string, Object> = { 't': 'auth' };
      if (this.pairToken.length > 0) {
        auth['token'] = this.pairToken;
      }
      this.sendText(JSON.stringify(auth));
      this.setStatus(this.pairToken.length > 0 ? '已加密连接 · 正在验证已配对设备…' : '已加密连接 · 等待电脑配对确认…');
    } catch (e) {
      this.log('端到端加密握手失败：' + JSON.stringify(e));
      if (this.ws === wsRef) {
        this.stopCollab();
        this.setStatus('端到端加密握手失败，连接已终止');
      }
    }
  }

  // 仅在加密建立前接收服务器明文文本（e2ee 握手响应 / reject）。
  private handlePlainText(text: string): void {
    let obj: Record<string, Object>;
    try {
      obj = JSON.parse(text) as Record<string, Object>;
    } catch (e) {
      return;
    }
    if (this.e2eeReady) {
      return;
    }
    const t = this.str(obj, 't');
    if (t === 'e2ee') {
      this.completeE2eeHandshake(this.str(obj, 'pub'), this.str(obj, 'sas'),
        this.str(obj, 'alg'), this.num(obj, 'v'));
    } else if (t === 'reject') {
      const reason = this.str(obj, 'reason');
      this.stopCollab();
      this.setStatus('电脑拒绝连接：' + reason);
    }
  }

  // 握手前唯一允许的明文发送（hello：设备信息 + 临时 ECDH 公钥，不含令牌或业务数据）。
  private sendPlainText(text: string): void {
    const ws = this.ws;
    if (ws === null || !this.connected) {
      return;
    }
    ws.send(text).catch((err: BusinessError) => {
      this.log('发送失败：' + err.message);
    });
  }

  // 加密通道建立后的所有文本都会装入 AES-256-GCM 信封，以二进制帧发送。
  private sendText(text: string): void {
    const ws = this.ws;
    const sec = this.secure;
    if (ws === null || !this.connected || !this.e2eeReady || sec === null) {
      return;
    }
    try {
      const env = sec.seal(E2EE_KIND_TEXT, utf8Encode(text));
      ws.send(toArrayBuffer(env)).catch((err: BusinessError) => {
        this.log('发送失败：' + err.message);
      });
    } catch (e) {
      this.log('加密发送失败：' + JSON.stringify(e));
    }
  }

  private sendBinary(data: ArrayBuffer): void {
    const ws = this.ws;
    const sec = this.secure;
    if (ws === null || !this.connected || !this.authed || !this.e2eeReady || sec === null) {
      return;
    }
    try {
      const env = sec.seal(E2EE_KIND_BINARY, new Uint8Array(data));
      ws.send(toArrayBuffer(env)).catch((err: BusinessError) => {
        console.warn('send binary failed: ' + err.message);
      });
    } catch (e) {
      this.log('加密发送视频帧失败：' + JSON.stringify(e));
    }
  }

  private sendHello(pubB64: string): void {
    const name = DeviceProfile.displayName();
    const model = DeviceProfile.modelName();
    const real = this.realSize();
    const size = this.scaledSize(real[0], real[1]);
    const hello: Record<string, Object> = {
      't': 'hello',
      'v': this.collabProto,
      'name': name,
      'model': model,
      'platform': 'harmony',
      'w': size[0],
      'h': size[1],
      'fps': 30,
      'codec': 'avc1.42E01E',
      'pub': pubB64
    };
    this.sendPlainText(JSON.stringify(hello));
  }

  private realSize(): number[] {
    try {
      const d = display.getDefaultDisplaySync();
      if (d.width > 0 && d.height > 0) {
        return [d.width, d.height];
      }
    } catch (e) {
    }
    return [720, 1280];
  }

  private scaledSize(w: number, h: number): number[] {
    const scale = 720 / Math.min(w, h);
    const tw = Math.round(w * scale / 2) * 2;
    const th = Math.round(h * scale / 2) * 2;
    if (Math.max(tw, th) > 1600) {
      const s2 = 1600 / Math.max(tw, th);
      return [Math.round(tw * s2 / 2) * 2, Math.round(th * s2 / 2) * 2];
    }
    return [tw, th];
  }

  private startCapture(): void {
    if (this.captureStarted) {
      return;
    }
    try {
      const real = this.realSize();
      const size = this.scaledSize(real[0], real[1]);
      this.captureStarted = true;
      this.log(`启动屏幕采集 ${size[0]}x${size[1]}（系统会弹出录屏授权）`);
      capture.startCapture(size[0], size[1], (frame: ArrayBuffer) => {
        if (this.connected && this.authed && this.e2eeReady) {
          this.sendBinary(frame);
        }
      });
      if (this.clipTimer < 0) {
        this.clipTimer = setInterval(() => {
          this.pushPhoneClipboard();
        }, 3000);
      }
    } catch (e) {
      this.captureStarted = false;
      this.log('启动屏幕采集失败：' + JSON.stringify(e));
      this.toast('启动屏幕采集失败，请检查系统录屏权限');
    }
  }

  private stopCapture(): void {
    if (!this.captureStarted) {
      return;
    }
    this.captureStarted = false;
    try {
      capture.stopCapture();
    } catch (e) {
    }
  }

  /** 电脑端新接入页面 / 重连 / 请求重置视频：native 会先重发缓存的 SPS/PPS 配置帧，再请求 IDR 关键帧。 */
  private requestVideoResync(): void {
    if (!this.captureStarted) {
      return;
    }
    try {
      capture.requestKeyFrame();
    } catch (e) {
    }
  }

  private openRename(): void {
    this.renameInput = this.deviceName;
    this.renameOpen = true;
  }

  /** 保存本机名称：持久化 + 更新界面；正在协同时通过端到端加密通道通知电脑端刷新标题与已配对名称。 */
  private saveDeviceName(): void {
    const name = DeviceProfile.saveName(this.renameInput);
    this.deviceName = name;
    this.renameInput = name;
    this.renameOpen = false;
    this.toast('本机名称已改为「' + name + '」');
    if (this.running && this.connected && this.authed && this.e2eeReady && this.secure !== null) {
      const old = this.ws;
      if (old !== null) {
        try {
          const msg: Record<string, Object> = { 't': 'rename', 'name': name };
          const env = this.secure.seal(E2EE_KIND_TEXT, utf8Encode(JSON.stringify(msg)));
          old.send(toArrayBuffer(env)).catch(() => {
          });
        } catch (e) {
        }
      }
    }
  }

  private num(obj: Record<string, Object>, key: string): number {
    const v = obj[key];
    if (typeof v === 'number') {
      return v as number;
    }
    return 0;
  }

  private str(obj: Record<string, Object>, key: string): string {
    const v = obj[key];
    if (typeof v === 'string') {
      return v as string;
    }
    return '';
  }

  private flag(obj: Record<string, Object>, key: string): boolean {
    const v = obj[key];
    if (typeof v === 'boolean') {
      return v as boolean;
    }
    return false;
  }

  private handleText(text: string): void {
    let obj: Record<string, Object>;
    try {
      obj = JSON.parse(text) as Record<string, Object>;
    } catch (e) {
      return;
    }
    const t = this.str(obj, 't');
    switch (t) {
      case 'pair-required':
        this.authed = false;
        this.pairRid = this.str(obj, 'rid');
        this.pairRequired = true;
        this.pairCode = '';
        this.pairError = '';
        this.setStatus('等待配对：请输入电脑端显示的 6 位配对码');
        this.toast('首次连接请在手机上输入电脑显示的 6 位配对码');
        break;
      case 'pair-result':
        if (!this.flag(obj, 'ok')) {
          const err = this.str(obj, 'error') || '配对码不正确';
          if (this.flag(obj, 'fatal')) {
            this.stopCollab();
            this.setStatus('配对失败：' + err);
          } else {
            this.pairError = err;
            this.pairCode = '';
            this.setStatus(err);
          }
        }
        break;
      case 'paired':
        if (this.flag(obj, 'ok')) {
          const tok = this.str(obj, 'token');
          if (tok.length > 0) {
            this.savePairToken(tok);
          }
          this.pairRid = '';
          this.pairError = '';
          this.setStatus('配对成功 · 正在建立协同…');
        }
        break;
      case 'pair-cancelled':
        this.stopCollab();
        this.setStatus('电脑端已取消配对：' + this.str(obj, 'reason'));
        break;
      case 'unpaired':
        this.clearPairToken();
        this.stopCollab();
        this.setStatus('电脑端已解除配对，请重新开始协同');
        break;
      case 'end': {
        // 电脑端主动断开协同：停止共享屏幕、关闭 WebSocket 与保活，不再自动重连。
        const reason = this.str(obj, 'reason') || this.str(obj, 'msg') || '电脑端已结束协同';
        this.stopCollab();
        this.setStatus('电脑端已断开协同：' + reason);
        break;
      }
      case 'welcome': {
        this.authed = true;
        this.pairRequired = false;
        this.pairError = '';
        this.pairCode = '';
        this.pairRid = '';
        this.reconnectAttempt = 0;
        this.clearReconnectTimer();
        const pcName = this.str(obj, 'name') || '电脑';
        this.savePcName(pcName);
        if (this.fileOnlyMode) {
          this.setStatus(`已连接 ${pcName} · 正在接收电脑发来的文件…`);
          this.startKeepAlive();
          this.armFileReceiveTimeout();
          break;
        }
        this.setStatus(`已连接 ${pcName} · 端到端加密 · 正在共享屏幕`);
        this.startKeepAlive();
        this.startCapture();
        // 自动重连时采集器仍在运行：让 native 先重发缓存的 SPS/PPS，再请求 IDR 关键帧。
        this.requestVideoResync();
        if (this.autoSendAfterPair && this.pendingItems.length > 0) {
          this.autoSendAfterPair = false;
          const tiles = this.deviceTiles();
          let target: DeviceTile | null = null;
          for (let i = 0; i < tiles.length; i++) {
            if (tiles[i].host === this.selectedHost && tiles[i].port === this.selectedPort) {
              target = tiles[i];
              break;
            }
          }
          if (target !== null) {
            const t = target;
            setTimeout(() => {
              this.sendPendingTo(t);
            }, 400);
          }
        }
        break;
      }
      case 'reject':
        this.stopCollab();
        this.setStatus('电脑拒绝连接：' + this.str(obj, 'reason'));
        break;
      case 'touch':
        this.applyTouch(this.str(obj, 'act'), this.num(obj, 'x'), this.num(obj, 'y'), this.num(obj, 'w'), this.num(obj, 'h'));
        break;
      case 'scroll':
        this.onScroll(this.num(obj, 'x'), this.num(obj, 'y'), this.num(obj, 'w'), this.num(obj, 'h'),
          this.num(obj, 'hs'), this.num(obj, 'vs'));
        break;
      case 'key':
        this.onKey(this.str(obj, 'key'));
        break;
      case 'text':
        this.setClipboard(this.str(obj, 'text'), true);
        break;
      case 'clipboard':
        this.setClipboard(this.str(obj, 'text'), this.flag(obj, 'paste'));
        break;
      case 'getclipboard':
        this.pushPhoneClipboard();
        break;
      case 'resetvideo':
        this.requestVideoResync();
        break;
      case 'link':
        this.onIncomingLink(this.str(obj, 'url'), this.str(obj, 'title'), this.str(obj, 'from'));
        break;
      case 'file-begin':
        this.clearFileReceiveTimeout();
        this.beginFile(this.num(obj, 'id'), this.str(obj, 'name'), this.num(obj, 'size'));
        break;
      case 'file-end':
        this.endFile(this.num(obj, 'id'));
        break;
      case 'files-done': {
        if (this.fileOnlyMode) {
          const doneCount = this.num(obj, 'count');
          this.successRecvPanel(doneCount);
          this.toast(`已收到电脑发来的 ${doneCount} 个文件`);
          this.log(`电脑文件已接收完成（${doneCount} 个）`);
          this.finishFileReceive();
        }
        break;
      }
      case 'files-error': {
        if (this.fileOnlyMode) {
          const reason = this.str(obj, 'error') || '未知错误';
          this.failRecvPanel(reason);
          this.toast('电脑发送文件失败：' + reason);
          this.log('电脑发送文件失败：' + reason);
          this.finishFileReceive();
        }
        break;
      }
      default:
        break;
    }
  }

  private requireAccess(): boolean {
    if (AccessBridge.isReady()) {
      return true;
    }
    if (!this.warnedNoAccess) {
      this.warnedNoAccess = true;
      this.log('未开启无障碍，无法注入点击/滑动。请到无障碍中开启「光埠快传 · 电脑远程控制」');
    }
    return false;
  }

  private applyTouch(act: string, x: number, y: number, vw: number, vh: number): void {
    if (vw <= 0 || vh <= 0) {
      return;
    }
    if (!this.requireAccess()) {
      return;
    }
    const real = this.realSize();
    const sx = Math.min(Math.max(x / vw * real[0], 0), real[0] - 1);
    const sy = Math.min(Math.max(y / vh * real[1], 0), real[1] - 1);
    const now = Date.now();
    if (act === 'down') {
      this.touchPoints = [[sx, sy]];
      this.touchStart = now;
    } else if (act === 'move') {
      if (this.touchPoints.length === 0) {
        return;
      }
      const last = this.touchPoints[this.touchPoints.length - 1];
      if (Math.sqrt((sx - last[0]) * (sx - last[0]) + (sy - last[1]) * (sy - last[1])) >= 4) {
        this.touchPoints.push([sx, sy]);
      }
    } else if (act === 'up') {
      if (this.touchPoints.length === 0) {
        return;
      }
      this.touchPoints.push([sx, sy]);
      const pts = this.touchPoints;
      this.touchPoints = [];
      if (pts.length === 1) {
        AccessBridge.injectTap(sx, sy);
      } else {
        let dur = now - this.touchStart;
        if (pts.length === 2 && dur < 120) {
          dur = 60;
        }
        AccessBridge.injectPath(pts, Math.min(900, Math.max(60, dur)));
      }
    }
  }

  private onScroll(x: number, y: number, vw: number, vh: number, hs: number, vs: number): void {
    if (vw <= 0 || vh <= 0 || !this.requireAccess()) {
      return;
    }
    const real = this.realSize();
    const cx = x / vw * real[0];
    const cy = y / vh * real[1];
    let dx = hs * real[0] * 0.28;
    let dy = vs * real[1] * 0.28;
    if (Math.abs(dx) < 8 && Math.abs(dy) < 8) {
      dy = 160;
    }
    AccessBridge.injectSwipe(cx - dx, cy + dy, cx + dx, cy - dy, 260);
  }

  private onKey(key: string): void {
    if (!this.requireAccess()) {
      return;
    }
    const real = this.realSize();
    const w = real[0];
    const h = real[1];
    if (key === 'back' || key === 'collapse') {
      AccessBridge.injectSwipe(2, h * 0.5, w * 0.38, h * 0.5, 220);
    } else if (key === 'home') {
      AccessBridge.injectSwipe(w * 0.5, h * 0.99, w * 0.5, h * 0.55, 260);
    } else if (key === 'recents') {
      AccessBridge.injectSwipe(w * 0.5, h * 0.99, w * 0.5, h * 0.25, 500);
    } else if (key === 'notif') {
      AccessBridge.injectSwipe(w * 0.5, 2, w * 0.5, h * 0.55, 280);
    }
  }

  private async setClipboard(text: string, paste: boolean): Promise<void> {
    if (text.length === 0) {
      return;
    }
    this.lastPcClip = text;
    this.lastPhoneClip = text;
    try {
      const data = pasteboard.createData(pasteboard.MIMETYPE_TEXT_PLAIN, text);
      await pasteboard.getSystemPasteboard().setData(data);
      if (paste) {
        this.toast('电脑文字已复制到手机剪贴板，请在输入框长按粘贴');
      }
    } catch (e) {
      this.log('写入剪贴板失败：' + JSON.stringify(e));
    }
  }

  private async pushPhoneClipboard(): Promise<void> {
    if (!this.connected || !this.authed || !this.e2eeReady) {
      return;
    }
    try {
      const data = await pasteboard.getSystemPasteboard().getData();
      const text = data.getPrimaryText();
      if (text.length === 0 || text === this.lastPhoneClip || text === this.lastPcClip) {
        return;
      }
      this.lastPhoneClip = text;
      const msg: Record<string, Object> = {
        't': 'clipboard',
        'text': text
      };
      this.sendText(JSON.stringify(msg));
    } catch (e) {
      // 后台读取剪贴板可能受限，忽略即可。
    }
  }

  private linkTime(): string {
    const now = new Date();
    const hh = now.getHours().toString().padStart(2, '0');
    const mm = now.getMinutes().toString().padStart(2, '0');
    return `${hh}:${mm}`;
  }

  private extractFirstUrl(text: string): string {
    const trimmed = text.trim();
    const re = /(?:https?:\/\/|www\.)[^\s<>"'，。；！？、）】》」』]+/i;
    const m = re.exec(trimmed);
    if (m === null) {
      return trimmed;
    }
    let u = m[0];
    while (u.length > 0 && (u.endsWith('.') || u.endsWith(',') || u.endsWith(')') || u.endsWith('。')
      || u.endsWith('，') || u.endsWith('；') || u.endsWith('！') || u.endsWith('？'))) {
      u = u.substring(0, u.length - 1);
    }
    if (u.toLowerCase().startsWith('www.')) {
      u = 'https://' + u;
    }
    return u;
  }

  private addLinkItem(url: string, title: string, from: string, incoming: boolean): void {
    const item: LinkItem = {
      url: url,
      title: title,
      from: from.length > 0 ? from : '电脑',
      incoming: incoming,
      time: this.linkTime()
    };
    const list = this.linkItems.slice();
    list.unshift(item);
    this.linkItems = list.slice(0, 30);
  }

  private onIncomingLink(url: string, title: string, from: string): void {
    if (url.length === 0) {
      return;
    }
    this.addLinkItem(url, title, from, true);
    this.toast('收到电脑发来的链接');
    this.log('收到 ' + (from.length > 0 ? from : '电脑') + ' 发来的链接：' + url);
  }

  private sendLinkToPc(): void {
    const text = this.linkInput.trim();
    if (text.length === 0) {
      this.toast('请先粘贴网页或分享链接');
      return;
    }
    if (!this.connected || !this.authed || !this.e2eeReady) {
      this.toast('请先点「开始协同」并完成电脑配对，再发送链接');
      return;
    }
    const url = this.extractFirstUrl(text);
    if (url.length === 0) {
      return;
    }
    const msg: Record<string, Object> = {
      't': 'link',
      'url': url,
      'title': ''
    };
    this.sendText(JSON.stringify(msg));
    this.addLinkItem(url, '', '电脑', false);
    this.linkInput = '';
    this.log('已发送链接：' + url);
  }

  private async pasteLinkFromClipboard(): Promise<void> {
    try {
      const data = await pasteboard.getSystemPasteboard().getData();
      const text = data.getPrimaryText();
      if (text.length === 0) {
        this.toast('剪贴板是空的');
        return;
      }
      this.linkInput = this.extractFirstUrl(text);
      this.toast('已读取剪贴板链接');
    } catch (e) {
      this.toast('读取剪贴板失败，请长按输入框粘贴');
    }
  }

  private openLinkItem(url: string): void {
    try {
      const ctx = getContext(this) as common.UIAbilityContext;
      ctx.startAbility({
        action: 'ohos.want.action.viewData',
        uri: url
      }).catch((err: BusinessError) => {
        this.toast('无法打开链接：' + err.message);
      });
    } catch (e) {
      this.toast('无法打开链接');
    }
  }

  private async copyLinkItem(url: string): Promise<void> {
    try {
      const data = pasteboard.createData(pasteboard.MIMETYPE_TEXT_PLAIN, url);
      await pasteboard.getSystemPasteboard().setData(data);
      this.toast('链接已复制');
    } catch (e) {
      this.toast('复制链接失败');
    }
  }

  private receiveDir(): string {
    const ctx = getContext(this) as common.UIAbilityContext;
    const dir = ctx.filesDir + '/received';
    try {
      if (!fileIo.accessSync(dir)) {
        fileIo.mkdirSync(dir, true);
      }
    } catch (e) {
      try {
        fileIo.mkdirSync(dir, true);
      } catch (e2) {
      }
    }
    return dir;
  }

  private beginFile(id: number, name: string, size: number): void {
    const safe = name.replace(/[\\/:*?"<>|]/g, '_');
    const path = this.receiveDir() + '/' + (safe.length > 0 ? safe : `lumferry_${id}`);
    try {
      const opened: fileIo.File = fileIo.openSync(path, fileIo.OpenMode.READ_WRITE | fileIo.OpenMode.CREATE | fileIo.OpenMode.TRUNC);
      const fd: number = opened.fd;
      const label = safe.length > 0 ? safe : `lumferry_${id}`;
      this.fileFds.set(id, fd);
      this.fileNames.set(id, path);
      this.fileLabels.set(id, label);
      this.fileSizes.set(id, size);
      this.fileGot.set(id, 0);
      this.setStatus('正在接收文件：' + label);
      if (this.fileOnlyMode && !this.recvEnded) {
        this.recvActiveId = id;
        this.recvActiveName = label;
        this.recvActiveDone = 0;
        if (this.recvBatchTotal <= 0 && size > 0) {
          this.recvBatchTotal += size;
        }
        if (this.recvStartedAt === 0) {
          this.recvStartedAt = Date.now();
          this.recvLastAt = 0;
          this.recvLastBytes = 0;
          this.recvBps = 0;
        }
        this.refreshRecvPanel();
      }
    } catch (e) {
      this.log('创建接收文件失败：' + JSON.stringify(e));
    }
  }

  // 所有来自电脑的二进制帧都是端到端加密信封：解密后分派为 JSON 文本或文件分块。
  private handleIncomingBinary(data: ArrayBuffer): void {
    const sec = this.secure;
    if (!this.e2eeReady || sec === null) {
      return;
    }
    let opened: E2eeOpened;
    try {
      opened = sec.open(new Uint8Array(data));
    } catch (e) {
      this.log('加密消息校验失败，已断开连接：' + JSON.stringify(e));
      this.stopCollab();
      this.setStatus('端到端加密校验失败，连接已断开');
      return;
    }
    if (opened.kind === E2EE_KIND_TEXT) {
      this.handleText(utf8Decode(opened.data));
    } else if (opened.kind === E2EE_KIND_BINARY) {
      this.handleFileChunk(opened.data);
    }
  }

  // 处理已解密的文件分块（0x40 开头）。
  private handleFileChunk(data: Uint8Array): void {
    if (data.length < 5) {
      return;
    }
    const view = new DataView(data.buffer, data.byteOffset, data.byteLength);
    if (view.getUint8(0) !== 0x40) {
      return;
    }
    const id = view.getInt32(1, false);
    const fd = this.fileFds.get(id);
    if (fd === undefined) {
      return;
    }
    const addBytes = data.length - 5;
    if (addBytes <= 0) {
      return;
    }
    try {
      fileIo.writeSync(fd, toArrayBuffer(data.slice(5)));
      const got = (this.fileGot.get(id) || 0) + addBytes;
      this.fileGot.set(id, got);
      if (this.fileOnlyMode && !this.recvEnded && id === this.recvActiveId) {
        this.recvActiveDone = got;
        const now = Date.now();
        if (now - this.recvLastUiAt >= 120) {
          this.recvLastUiAt = now;
          this.refreshRecvPanel();
        }
      }
    } catch (e) {
      this.log('写入文件失败：' + JSON.stringify(e));
    }
  }

  private endFile(id: number): void {
    const fd = this.fileFds.get(id);
    const path = this.fileNames.get(id);
    const label = this.fileLabels.get(id);
    if (fd === undefined) {
      return;
    }
    try {
      fileIo.closeSync(fd);
    } catch (e) {
    }
    this.fileFds.delete(id);
    this.fileNames.delete(id);
    this.fileLabels.delete(id);
    if (path !== undefined) {
      let size = 0;
      try {
        size = fileIo.statSync(path).size;
      } catch (e) {
        size = 0;
      }
      const name = label !== undefined && label.length > 0 ? label : ShareInbox.nameFromUri(path);
      this.recordReceivedFile(name, path, size);
      if (this.fileOnlyMode && !this.recvEnded && id === this.recvActiveId) {
        const doneBytes = size > 0 ? size : (this.fileGot.get(id) || this.recvActiveDone);
        this.recvBatchDoneBytes += doneBytes;
        this.recvBatchDoneCount++;
        this.recvActiveId = -1;
        this.recvActiveName = '';
        this.recvActiveDone = 0;
        this.refreshRecvPanel();
      }
      this.fileSizes.delete(id);
      this.fileGot.delete(id);
      this.setStatus('文件已保存：' + name);
      this.toast(`已收到文件「${name}」· 可在接收页打开或查看位置`);
    } else {
      this.fileSizes.delete(id);
      this.fileGot.delete(id);
    }
  }

  /* ==================== 发送台（待发送队列、选文件、剪贴板、设备网格发送） ==================== */

  private copyText(text: string, tip: string): void {
    if (text.length === 0) {
      return;
    }
    try {
      const data = pasteboard.createData(pasteboard.MIMETYPE_TEXT_PLAIN, text);
      pasteboard.getSystemPasteboard().setData(data).then(() => {
        this.toast(tip);
      }).catch((err: BusinessError) => {
        this.toast('复制失败：' + err.message);
      });
    } catch (e) {
      this.toast('复制失败');
    }
  }

  private kindOfPending(kind: string, name: string): string {
    if (kind === 'link') {
      return 'link';
    }
    if (kind === 'text') {
      return 'text';
    }
    const lower = name.toLowerCase();
    if (/\.(png|jpg|jpeg|webp|gif|bmp|heic|avif)$/.test(lower)) {
      return 'image';
    }
    if (/\.(mp4|mov|mkv|avi|webm|3gp|m4v)$/.test(lower)) {
      return 'video';
    }
    if (/\.(mp3|wav|flac|aac|ogg|m4a)$/.test(lower)) {
      return 'audio';
    }
    if (/\.(apk|hap|zip|rar|7z|tar|gz)$/.test(lower)) {
      return 'package';
    }
    return 'file';
  }

  private badgeLabel(kind: string, name: string): string {
    const k = this.kindOfPending(kind, name);
    if (k === 'link') {
      return '链';
    }
    if (k === 'text') {
      return '文';
    }
    if (k === 'image') {
      return '图';
    }
    if (k === 'video') {
      return '视';
    }
    if (k === 'audio') {
      return '音';
    }
    if (k === 'package') {
      return '包';
    }
    return '件';
  }

  private badgeColor(kind: string, name: string): string {
    const k = this.kindOfPending(kind, name);
    if (k === 'link') {
      return '#19B8A0';
    }
    if (k === 'text') {
      return '#6B8AFD';
    }
    if (k === 'image') {
      return '#36B7F0';
    }
    if (k === 'video') {
      return '#7A8CF8';
    }
    if (k === 'audio') {
      return '#F2A93B';
    }
    if (k === 'package') {
      return '#8B7CF6';
    }
    return '#2F7BFF';
  }

  private fmtBytes(v: number): string {
    if (v < 1024) {
      return `${v} B`;
    }
    if (v < 1024 * 1024) {
      return `${(v / 1024).toFixed(1)} KB`;
    }
    if (v < 1024 * 1024 * 1024) {
      return `${(v / (1024 * 1024)).toFixed(1)} MB`;
    }
    return `${(v / (1024 * 1024 * 1024)).toFixed(2)} GB`;
  }

  private fmtTime(ms: number): string {
    const d = new Date(ms);
    const mo = (d.getMonth() + 1).toString().padStart(2, '0');
    const da = d.getDate().toString().padStart(2, '0');
    const hh = d.getHours().toString().padStart(2, '0');
    const mm = d.getMinutes().toString().padStart(2, '0');
    return `${mo}-${da} ${hh}:${mm}`;
  }

  private looksLikeUrlOrContains(text: string): boolean {
    const re = /(?:https?:\/\/|www\.)[^\s<>"'，。；！？、）】》」』]+/i;
    return re.test(text);
  }

  private prettyUrlName(url: string): string {
    try {
      let s = url;
      const scheme = s.indexOf('://');
      if (scheme >= 0) {
        s = s.substring(scheme + 3);
      }
      const slash = s.indexOf('/');
      if (slash >= 0) {
        s = s.substring(0, slash);
      }
      if (s.startsWith('www.')) {
        s = s.substring(4);
      }
      return s.length > 0 ? s : '网页链接';
    } catch (e) {
      return '网页链接';
    }
  }

  private addPendingText(raw: string, fallbackName: string): void {
    const text = raw.trim();
    if (text.length === 0) {
      return;
    }
    const isLink = this.looksLikeUrlOrContains(text);
    const content = isLink ? this.extractFirstUrl(text) : text;
    let name = fallbackName;
    if (isLink) {
      name = this.prettyUrlName(content);
    } else {
      name = text.length > 28 ? text.substring(0, 28) + '…' : text;
    }
    const item: PendingItem = {
      id: ++this.pendingSeq,
      kind: isLink ? 'link' : 'text',
      uri: '',
      name: name,
      content: content,
      size: 0
    };
    this.pendingItems = [...this.pendingItems, item];
  }

  private addPendingUri(uri: string): void {
    if (uri.length === 0) {
      return;
    }
    const name = ShareInbox.nameFromUri(uri);
    let size = 0;
    try {
      const opened: fileIo.File = fileIo.openSync(uri, fileIo.OpenMode.READ_ONLY);
      size = fileIo.statSync(opened.fd).size;
      fileIo.closeSync(opened);
    } catch (e) {
      size = 0;
    }
    const item: PendingItem = {
      id: ++this.pendingSeq,
      kind: 'file',
      uri: uri,
      name: name,
      content: '',
      size: size
    };
    this.pendingItems = [...this.pendingItems, item];
  }

  private pickFilesToSend(): void {
    try {
      const ctx = getContext(this) as common.UIAbilityContext;
      const opt = new picker.DocumentSelectOptions();
      opt.maxSelectNumber = 20;
      const p = new picker.DocumentViewPicker(ctx);
      p.select(opt).then((uris: string[]) => {
        if (uris === undefined || uris === null || uris.length === 0) {
          return;
        }
        for (let i = 0; i < uris.length; i++) {
          this.addPendingUri(uris[i]);
        }
        this.activeTab = 'send';
        this.toast(`已加入 ${uris.length} 个文件到发送台，点击电脑图标即可发送`);
      }).catch((err: BusinessError) => {
        this.toast('选择文件失败：' + err.message);
      });
    } catch (e) {
      this.toast('无法打开系统文件选择器');
    }
  }

  private addLinkFromInput(): void {
    const text = this.linkInput.trim();
    if (text.length === 0) {
      this.toast('请先粘贴链接或文字');
      return;
    }
    this.addPendingText(text, '链接 / 文字');
    this.linkInput = '';
    this.toast('已加入发送台，点击电脑图标即可发送');
  }

  private async pasteClipboardToPending(): Promise<void> {
    try {
      const data = await pasteboard.getSystemPasteboard().getData();
      const text = data.getPrimaryText();
      if (text === undefined || text === null || text.trim().length === 0) {
        this.toast('剪贴板是空的');
        return;
      }
      const raw = text.trim();
      const isLink = this.looksLikeUrlOrContains(raw);
      this.addPendingText(raw, isLink ? '剪贴板链接' : '剪贴板文字');
      this.activeTab = 'send';
      this.toast('已读取剪贴板并加入发送台');
    } catch (e) {
      this.toast('读取剪贴板失败，可在下方输入框长按粘贴');
    }
  }

  private removePending(id: number): void {
    const list: PendingItem[] = [];
    for (let i = 0; i < this.pendingItems.length; i++) {
      if (this.pendingItems[i].id !== id) {
        list.push(this.pendingItems[i]);
      }
    }
    this.pendingItems = list;
  }

  private clearPending(): void {
    if (this.pendingItems.length === 0) {
      this.toast('发送台已经是空的');
      return;
    }
    this.pendingItems = [];
    this.toast('已清空发送台');
  }

  private pendingTotalBytes(): number {
    let total = 0;
    for (let i = 0; i < this.pendingItems.length; i++) {
      const it = this.pendingItems[i];
      if (it.kind === 'file') {
        total += it.size;
      }
    }
    return total;
  }

  private pendingSummary(): string {
    const n = this.pendingItems.length;
    if (n === 0) {
      return '共 0 个，添加文件、链接或剪贴板内容';
    }
    const total = this.pendingTotalBytes();
    if (total > 0) {
      return `共 ${n} 个，总大小 ${this.fmtBytes(total)}`;
    }
    return `共 ${n} 个，点击下方电脑图标即可发送`;
  }

  /* ==================== 统一设备数据（已配对 + 附近，去重） ==================== */

  private savedNameFor(host: string, port: number): string {
    const pref = this.getPairPref();
    if (pref === null) {
      return '';
    }
    try {
      const v = pref.getSync(`name_${host}:${port}`, '');
      return typeof v === 'string' ? v as string : '';
    } catch (e) {
      return '';
    }
  }

  private deviceTiles(): DeviceTile[] {
    const out: DeviceTile[] = [];
    const seenKey: string[] = [];
    const seenPairedName: string[] = [];

    const live = this.running && this.connected && this.authed && this.selectedHost.length > 0;
    if (live) {
      let nm = this.savedNameFor(this.selectedHost, this.selectedPort);
      if (nm.length === 0) {
        nm = this.selectedPcName();
      }
      const key = `${this.selectedHost}:${this.selectedPort}`;
      out.push({
        key: 'live:' + key,
        name: nm,
        host: this.selectedHost,
        port: this.selectedPort,
        paired: true,
        live: true
      });
      seenKey.push(key);
      seenPairedName.push(nm);
    }

    for (let i = 0; i < this.pairedDevices.length; i++) {
      const p = this.pairedDevices[i];
      const key = `${p.host}:${p.port}`;
      if (seenKey.indexOf(key) >= 0 || seenPairedName.indexOf(p.name) >= 0) {
        continue;
      }
      out.push({ key: 'pair:' + key, name: p.name, host: p.host, port: p.port, paired: true, live: false });
      seenKey.push(key);
      seenPairedName.push(p.name);
    }

    for (let i = 0; i < this.devices.length; i++) {
      const d = this.devices[i];
      const key = `${d.ip}:${d.port}`;
      if (seenKey.indexOf(key) >= 0) {
        continue;
      }
      const paired = this.readPairToken(d.ip, d.port).length > 0;
      let nm = paired ? this.savedNameFor(d.ip, d.port) : d.name;
      if (nm.length === 0) {
        nm = d.name;
      }
      if (seenPairedName.indexOf(nm) >= 0) {
        continue;
      }
      out.push({ key: 'near:' + key, name: nm, host: d.ip, port: d.port, paired: paired, live: false });
      seenKey.push(key);
      if (paired) {
        seenPairedName.push(nm);
      }
    }

    // 附近安装光埠快传的手机 / 平板：匿名发现后可点一下头像直接端到端加密发送。
    for (let i = 0; i < this.peerDevices.length; i++) {
      const p = this.peerDevices[i];
      out.push({
        key: p.key,
        name: p.name,
        host: p.ip,
        port: 0,
        paired: false,
        live: false,
        peer: true,
        kind: p.kind,
        via: p.via,
        tag: p.tag
      });
    }
    return out;
  }

  private tileSub(t: DeviceTile): string {
    if (t.peer) {
      const label = t.kind === 'tablet' ? '平板' : '手机';
      return `附近${label} · 点一下发送`;
    }
    if (t.live) {
      return '协同中';
    }
    return t.paired ? '已配对 · 点击发送' : '附近 · 点击配对';
  }

  private onDeviceTileTap(t: DeviceTile): void {
    if (t.peer) {
      if (this.pendingItems.length > 0) {
        this.sendPendingToPeer(t);
        return;
      }
      const label = t.kind === 'tablet' ? '平板' : '手机';
      const tagShort = t.tag !== undefined && t.tag.length >= 4 ? t.tag.substring(0, 4).toUpperCase() : '????';
      this.log(`附近${label}：${t.name}（${t.host}，匿名标签 ${tagShort}…）`);
      this.toast(`附近${label}「${t.name}」：在发送台添加内容后，点一下头像即可端到端加密直传`);
      return;
    }
    if (this.pendingItems.length > 0) {
      if (t.paired) {
        this.sendPendingTo(t);
      } else {
        this.pairThenSend(t);
      }
      return;
    }
    if (t.paired) {
      if (t.live) {
        this.activeTab = 'collab';
        this.toast(`已连接到「${t.name}」`);
        return;
      }
      this.activeTab = 'collab';
      this.connectPaired({ name: t.name, host: t.host, port: t.port });
      return;
    }
    this.selectDevice(t.host, t.port, `${t.name} · ${t.host}:${t.port}`);
    this.activeTab = 'collab';
    this.toast(`首次使用「${t.name}」：请点开始协同并输入电脑上的 6 位配对码`);
  }

  private pairThenSend(t: DeviceTile): void {
    this.autoSendAfterPair = true;
    this.selectDevice(t.host, t.port, `${t.name} · ${t.host}:${t.port}`);
    this.activeTab = 'collab';
    this.log(`首次向 ${t.name} 发送：先配对并建立加密连接`);
    this.toast(`首次发送需要先配对「${t.name}」：请点「开始协同」，配对后自动发送`);
  }

  private async sendPendingTo(t: DeviceTile): Promise<void> {
    if (this.sendingPending) {
      this.toast('正在发送中，请稍候…');
      return;
    }
    if (this.pendingItems.length === 0) {
      this.toast('发送台是空的：先添加文件、链接或读取剪贴板');
      this.activeTab = 'send';
      return;
    }
    const token = this.readPairToken(t.host, t.port);
    if (token.length === 0) {
      this.pairThenSend(t);
      return;
    }
    const snapshot = this.pendingItems.slice();
    const payloads: SharedPayload[] = [];
    for (let i = 0; i < snapshot.length; i++) {
      const it = snapshot[i];
      payloads.push({
        id: it.id,
        kind: it.kind,
        uri: it.uri,
        name: it.name,
        utd: '',
        content: it.content,
        size: it.size
      });
    }
    if (this.sendResetTimer >= 0) {
      clearTimeout(this.sendResetTimer);
      this.sendResetTimer = -1;
    }
    this.sendingPending = true;
    this.sendDone = false;
    this.sendError = false;
    this.sendProgress = 0;
    this.sendMessage = `正在连接「${t.name}」…`;
    const seq = ++this.pendingSeq;
    const sender = new ShareSender(t.host, t.port, t.name, token);
    this.pendingSender = sender;
    this.log(`发送台开始发送 ${payloads.length} 项到 ${t.name}（${t.host}:${t.port}）`);
    try {
      await sender.sendAll(payloads, (pct: number, msg: string) => {
        if (this.pendingSender !== sender) {
          return;
        }
        this.sendProgress = pct;
        this.sendMessage = msg;
      });
      if (this.pendingSender !== sender) {
        return;
      }
      this.pendingSender = null;
      this.sendingPending = false;
      this.sendDone = true;
      this.sendError = false;
      this.sendProgress = 100;
      this.sendMessage = `✓ 已发送到「${t.name}」· 端到端加密`;
      const remain: PendingItem[] = [];
      for (let i = 0; i < this.pendingItems.length; i++) {
        if (snapshot.indexOf(this.pendingItems[i]) < 0) {
          remain.push(this.pendingItems[i]);
        }
      }
      this.pendingItems = remain;
      for (let i = 0; i < snapshot.length; i++) {
        if (snapshot[i].kind === 'link') {
          this.addLinkItem(snapshot[i].content, snapshot[i].name, t.name, false);
        }
      }
      this.toast(`已发送到「${t.name}」· 端到端加密`);
      this.log(`发送台已发送 ${snapshot.length} 项到 ${t.name}`);
      this.sendResetTimer = setTimeout(() => {
        this.sendResetTimer = -1;
        if (!this.sendingPending && this.sendDone) {
          this.sendMessage = '';
          this.sendProgress = 0;
        }
      }, 3200);
    } catch (e) {
      if (this.pendingSender !== sender) {
        return;
      }
      this.pendingSender = null;
      this.sendingPending = false;
      this.sendDone = false;
      this.sendError = true;
      const err = e as Error;
      const msg = (err !== undefined && err !== null && err.message !== undefined && err.message.length > 0)
        ? err.message : '发送失败';
      this.sendMessage = '发送失败：' + msg;
      this.toast(`发送到「${t.name}」失败：${msg}`);
      this.log(`发送失败（${t.name}）：${msg}`);
    }
  }

  /* ==================== 手机 / 平板直连互传（附近设备点头像即发） ==================== */

  private async startPeerServer(): Promise<void> {
    if (this.peerStarting || this.peerNet.isRunning()) {
      return;
    }
    this.peerStarting = true;
    try {
      const ctx = getContext(this) as common.Context;
      const saveDir = ctx.filesDir + '/received';
      await this.peerNet.startServer(saveDir, DeviceProfile.displayName(), this.nearbyKind(), this.buildPeerCallbacks());
    } finally {
      this.peerStarting = false;
    }
  }

  private stopPeerServer(): void {
    this.peerNet.stopServer();
  }

  private buildPeerCallbacks(): PeerCallbacks {
    const cb: PeerCallbacks = {
      onLog: (msg: string) => {
        this.log(msg);
      },
      onSeen: (ip: string, name: string, kind: string) => {
        this.onPeerSeen(ip, name, kind);
      },
      onOffer: (offer: PeerOffer): Promise<boolean> => {
        return this.onPeerOffer(offer);
      },
      onReceiveStart: (sender: string, count: number, bytes: number) => {
        this.onPeerReceiveStart(sender, count, bytes);
      },
      onReceiveProgress: (id: number, name: string, done: number, total: number) => {
        this.onPeerReceiveProgress(id, name, done, total);
      },
      onReceiveDone: (id: number, name: string, size: number, path: string) => {
        this.onPeerReceiveDone(id, name, size, path);
      },
      onReceiveFailed: (id: number, name: string, error: string) => {
        this.onPeerReceiveFailed(id, name, error);
      },
      onBatchDone: (sender: string, count: number, bytes: number) => {
        this.onPeerBatchDone(sender, count, bytes);
      },
      onBatchFailed: (sender: string, error: string) => {
        this.onPeerBatchFailed(sender, error);
      },
      onText: (sender: string, text: string) => {
        this.onPeerText(sender, text);
      },
      onLink: (sender: string, url: string, title: string) => {
        this.addLinkItem(url, title, sender, true);
        this.toast(`收到「${sender}」发来的链接`);
        this.log(`收到附近设备「${sender}」发来的链接：${title}`);
      }
    };
    return cb;
  }

  private onPeerSeen(ip: string, name: string, kind: string): void {
    if (ip.length === 0 || name.length === 0) {
      return;
    }
    let changed = false;
    const next: NearbyPeer[] = [];
    for (let i = 0; i < this.nearbyPeers.length; i++) {
      const p = this.nearbyPeers[i];
      if (p.ip === ip && (p.name !== name || p.kind !== kind)) {
        next.push({
          key: p.key, name: name, ip: p.ip, tag: p.tag, kind: kind, via: p.via, seenAt: p.seenAt
        });
        changed = true;
      } else {
        next.push(p);
      }
    }
    if (changed) {
      this.nearbyPeers = next;
      this.peerDevices = next.slice();
    }
  }

  private onPeerOffer(offer: PeerOffer): Promise<boolean> {
    if (this.peerAskOpen) {
      this.toast('正在处理另一个附近的发送请求，请稍候再试');
      return Promise.resolve(false);
    }
    this.peerAskName = offer.senderName;
    this.peerAskKind = offer.senderKind;
    this.peerAskSas = offer.sas;
    this.peerAskSummary = peerOfferSummary(offer);
    this.peerAskCount = offer.items.length;
    let bytes = 0;
    for (let i = 0; i < offer.items.length; i++) {
      bytes += Math.max(0, offer.items[i].size);
    }
    this.peerAskBytes = bytes;
    this.peerAskOpen = true;
    this.log(`附近设备「${offer.senderName}」请求发送 ${offer.items.length} 项内容（端到端加密）`);
    return new Promise<boolean>((resolve: (ok: boolean) => void) => {
      this.peerAskResolver = resolve;
    });
  }

  private resolvePeerAsk(ok: boolean): void {
    const r = this.peerAskResolver;
    this.peerAskResolver = null;
    this.peerAskOpen = false;
    if (r !== null) {
      r(ok);
    }
  }

  private acceptPeerAsk(): void {
    const name = this.peerAskName;
    this.resolvePeerAsk(true);
    this.toast(`已接受「${name}」的发送请求`);
    this.log(`已接受附近设备「${name}」的发送请求`);
  }

  private declinePeerAsk(): void {
    const name = this.peerAskName;
    this.resolvePeerAsk(false);
    this.toast(`已忽略「${name}」发来的内容`);
    this.log(`已忽略附近设备「${name}」发来的内容`);
  }

  private onPeerReceiveStart(sender: string, count: number, bytes: number): void {
    this.recvBatchExpected = Math.max(0, count);
    this.recvBatchTotal = Math.max(0, bytes);
    this.recvBatchDoneBytes = 0;
    this.recvBatchDoneCount = 0;
    this.recvActiveId = -1;
    this.recvActiveName = '';
    this.recvActiveDone = 0;
    this.recvStartedAt = 0;
    this.recvLastAt = 0;
    this.recvLastBytes = 0;
    this.recvBps = 0;
    this.recvLastUiAt = 0;
    this.recvEnded = false;
    this.recvPanelDone = false;
    this.recvPanelError = '';
    this.recvAvgText = '';
    this.recvPct = 0;
    this.recvTitleText = `正在接收「${sender}」…`;
    this.recvSubText = '端到端加密通道已建立，正在等待对方发送…';
    this.recvSpeedText = '正在接收附近设备发来的内容…';
    this.recvEtaText = '';
    this.recvPanelOpen = true;
    this.peerRecvActiveId = -1;
    this.peerRecvSizes.clear();
    this.log(`正在接收附近设备「${sender}」的 ${count} 项内容（端到端加密）`);
  }

  private onPeerReceiveProgress(id: number, name: string, done: number, total: number): void {
    if (this.recvEnded) {
      return;
    }
    if (this.peerRecvActiveId !== id) {
      this.peerRecvActiveId = id;
      this.recvActiveId = id;
      this.recvActiveName = name;
      this.recvActiveDone = 0;
      this.peerRecvSizes.set(id, Math.max(0, total));
      if (this.recvStartedAt === 0) {
        this.recvStartedAt = Date.now();
      }
    }
    this.recvActiveDone = Math.max(0, done);
    const prevSize = this.peerRecvSizes.get(id);
    const knownSize = prevSize !== undefined ? prevSize : 0;
    this.peerRecvSizes.set(id, Math.max(knownSize, total));
    this.refreshRecvPanel();
  }

  private onPeerReceiveDone(id: number, name: string, size: number, path: string): void {
    let fileSize = Math.max(0, size);
    const known = this.peerRecvSizes.get(id);
    if (known !== undefined && known > 0) {
      fileSize = known;
    }
    if (this.peerRecvActiveId === id) {
      this.recvBatchDoneBytes += fileSize;
      this.recvBatchDoneCount++;
      this.recvActiveId = -1;
      this.recvActiveName = '';
      this.recvActiveDone = 0;
      this.peerRecvActiveId = -1;
    }
    this.recordReceivedFile(name, path, fileSize);
    this.toast(`已收到文件：${name}（端到端加密）`);
    this.log(`附近设备直连接收文件：${name}（${this.fmtBytes(fileSize)}）`);
    if (!this.recvEnded) {
      this.recvTitleText = '正在接收文件';
      this.recvPct = this.recvBatchTotal > 0
        ? Math.min(100, Math.floor(this.recvBatchDoneBytes * 100 / this.recvBatchTotal)) : 0;
      this.recvSubText = `已收到 ${this.recvBatchDoneCount} 个文件 · ${this.fmtBytes(this.recvBatchDoneBytes)}`;
    }
  }

  private onPeerReceiveFailed(id: number, name: string, error: string): void {
    this.toast(`接收「${name}」失败：${error}`);
    this.log(`附近设备接收失败（${name}）：${error}`);
    if (!this.recvEnded) {
      this.failRecvPanel(error);
      this.recvAvgText = '请确认两台设备在同一 Wi-Fi，或让对方重新发送';
    }
  }

  private onPeerBatchDone(sender: string, count: number, bytes: number): void {
    this.successRecvPanel(count);
    if (count > 0) {
      this.recvBatchDoneCount = count;
      this.recvSubText = `已收到 ${count} 项内容 · 端到端加密`;
    }
    this.toast(`已收到「${sender}」发来的 ${count} 项内容 · 端到端加密`);
    this.log(`附近设备直连接收完成：${sender} · ${count} 项 · ${this.fmtBytes(bytes)}`);
  }

  private onPeerBatchFailed(sender: string, error: string): void {
    if (!this.recvEnded) {
      this.failRecvPanel(error);
      this.recvAvgText = '请确认两台设备在同一 Wi-Fi，或让对方重新发送';
    }
    this.toast(`接收「${sender}」失败：${error}`);
    this.log(`附近设备接收失败（${sender}）：${error}`);
  }

  private onPeerText(sender: string, text: string): void {
    try {
      const data = pasteboard.createData(pasteboard.MIMETYPE_TEXT_PLAIN, text);
      pasteboard.getSystemPasteboard().setData(data).then(() => {
      }).catch(() => {
      });
    } catch (e) {
    }
    this.toast(`收到「${sender}」发来的文字，已复制到剪贴板`);
    this.log(`收到附近设备「${sender}」发来的文字`);
  }

  private async sendPendingToPeer(t: DeviceTile): Promise<void> {
    if (this.sendingPending) {
      this.toast('正在发送中，请稍候…');
      return;
    }
    if (this.pendingItems.length === 0) {
      this.toast('发送台是空的：先添加文件、链接或读取剪贴板');
      this.activeTab = 'send';
      return;
    }
    if (t.host.length === 0) {
      this.toast('已通过蓝牙发现这台设备；请把两台设备连接到同一 Wi-Fi 后再直传');
      return;
    }
    const snapshot = this.pendingItems.slice();
    const items: PeerSendItem[] = [];
    for (let i = 0; i < snapshot.length; i++) {
      const it = snapshot[i];
      items.push({
        kind: it.kind,
        uri: it.uri,
        name: it.name,
        content: it.content,
        size: it.size
      });
    }
    if (this.sendResetTimer >= 0) {
      clearTimeout(this.sendResetTimer);
      this.sendResetTimer = -1;
    }
    this.sendingPending = true;
    this.sendDone = false;
    this.sendError = false;
    this.sendProgress = 0;
    this.sendMessage = `正在连接「${t.name}」…`;
    const seq = ++this.pendingSeq;
    this.log(`手机/平板直连发送 ${items.length} 项到「${t.name}」（${t.host}:${PEER_PORT}，端到端加密）`);
    try {
      await this.peerNet.send(t.host, t.name, items, (pct: number, msg: string) => {
        if (this.pendingSeq !== seq || !this.sendingPending) {
          return;
        }
        this.sendProgress = pct;
        this.sendMessage = msg;
      });
      if (this.pendingSeq !== seq) {
        return;
      }
      this.sendingPending = false;
      this.sendDone = true;
      this.sendError = false;
      this.sendProgress = 100;
      this.sendMessage = `✓ 已发送到「${t.name}」· 端到端加密`;
      const remain: PendingItem[] = [];
      for (let i = 0; i < this.pendingItems.length; i++) {
        if (snapshot.indexOf(this.pendingItems[i]) < 0) {
          remain.push(this.pendingItems[i]);
        }
      }
      this.pendingItems = remain;
      for (let i = 0; i < snapshot.length; i++) {
        if (snapshot[i].kind === 'link') {
          this.addLinkItem(snapshot[i].content, snapshot[i].name, t.name, false);
        }
      }
      this.toast(`已发送到「${t.name}」· 端到端加密`);
      this.log(`手机/平板直连发送完成：${t.name} · ${snapshot.length} 项`);
      this.sendResetTimer = setTimeout(() => {
        this.sendResetTimer = -1;
        if (!this.sendingPending && this.sendDone) {
          this.sendMessage = '';
          this.sendProgress = 0;
        }
      }, 3200);
    } catch (e) {
      if (this.pendingSeq !== seq) {
        return;
      }
      this.sendingPending = false;
      this.sendDone = false;
      this.sendError = true;
      const err = e as Error;
      const msg = (err !== undefined && err !== null && err.message !== undefined && err.message.length > 0)
        ? err.message : '发送失败';
      this.sendMessage = '发送失败：' + msg;
      this.toast(`发送到「${t.name}」失败：${msg}`);
      this.log(`发送失败（${t.name}）：${msg}`);
    }
  }

  /* ==================== 已收到文件：记录、打开与打开所在位置 ==================== */

  private getFilePref(): preferences.Preferences | null {
    if (this.filePref !== null) {
      return this.filePref;
    }
    try {
      const ctx = getContext(this) as common.Context;
      this.filePref = preferences.getPreferencesSync(ctx, { name: 'lumferry_files' });
      return this.filePref;
    } catch (e) {
      return null;
    }
  }

  private loadReceivedFiles(): void {
    const pref = this.getFilePref();
    if (pref === null) {
      return;
    }
    try {
      const raw = pref.getSync('history', '');
      if (typeof raw !== 'string' || (raw as string).length === 0) {
        return;
      }
      const arr = JSON.parse(raw as string) as ReceivedFile[];
      if (arr === null || arr === undefined) {
        return;
      }
      const list: ReceivedFile[] = [];
      for (let i = 0; i < arr.length && i < 80; i++) {
        const f = arr[i];
        if (f !== null && f !== undefined && typeof f.path === 'string') {
          list.push({
            name: typeof f.name === 'string' && f.name.length > 0 ? f.name : ShareInbox.nameFromUri(f.path),
            path: f.path,
            size: typeof f.size === 'number' ? f.size : 0,
            time: typeof f.time === 'number' ? f.time : 0
          });
        }
      }
      this.receivedFiles = list;
    } catch (e) {
      this.receivedFiles = [];
    }
  }

  private saveReceivedFiles(): void {
    const pref = this.getFilePref();
    if (pref === null) {
      return;
    }
    try {
      pref.putSync('history', JSON.stringify(this.receivedFiles.slice(0, 80)));
      pref.flush().catch(() => {
      });
    } catch (e) {
      this.log('保存接收记录失败');
    }
  }

  private recordReceivedFile(name: string, path: string, size: number): void {
    const now = Date.now();
    // 2 秒内同路径同大小视为重复回调，避免一次接收记录两条。
    if (this.receivedFiles.length > 0) {
      const top = this.receivedFiles[0];
      if (top.path === path && top.size === size && now - top.time < 2000) {
        return;
      }
    }
    const item: ReceivedFile = { name: name, path: path, size: size, time: now };
    const list: ReceivedFile[] = [item];
    for (let i = 0; i < this.receivedFiles.length && list.length < 80; i++) {
      list.push(this.receivedFiles[i]);
    }
    this.receivedFiles = list;
    this.saveReceivedFiles();
  }

  private receivedSummary(): string {
    const n = this.receivedFiles.length;
    if (n === 0) {
      return '共 0 个 · 保存在应用接收目录';
    }
    let total = 0;
    for (let i = 0; i < this.receivedFiles.length; i++) {
      total += Math.max(0, this.receivedFiles[i].size);
    }
    if (total > 0) {
      return `共 ${n} 个 · 总大小 ${this.fmtBytes(total)}`;
    }
    return `共 ${n} 个 · 保存在应用接收目录`;
  }

  private clearReceivedFiles(): void {
    if (this.receivedFiles.length === 0) {
      this.toast('还没有收到文件记录');
      return;
    }
    this.receivedFiles = [];
    this.saveReceivedFiles();
    this.toast('已清空接收记录，文件仍保留在应用接收目录 received');
  }

  private openReceivedFile(f: ReceivedFile): void {
    try {
      const ctx = getContext(this) as common.UIAbilityContext;
      const uri = fileUri.getUriFromPath(f.path);
      const flags = wantConstant.Flags.FLAG_AUTH_READ_URI_PERMISSION | wantConstant.Flags.FLAG_AUTH_WRITE_URI_PERMISSION;
      ctx.startAbility({
        action: 'ohos.want.action.viewData',
        uri: uri,
        flags: flags
      }).catch((err: BusinessError) => {
        this.toast('没有可打开此文件的应用，可点「打开位置」查看');
        this.log('打开文件失败：' + err.message);
      });
    } catch (e) {
      this.toast('没有可打开此文件的应用，可点「打开位置」查看');
    }
  }

  private openReceivedLocation(f: ReceivedFile): void {
    try {
      const ctx = getContext(this) as common.UIAbilityContext;
      const uri = fileUri.getUriFromPath(f.path);
      ctx.openLink('filemanager://openDirectory', {
        parameters: {
          'fileUri': uri
        }
      }).catch((err: BusinessError) => {
        this.log('文件管理打开目录失败：' + err.message);
        this.showPathFallback(f);
      });
    } catch (e) {
      this.showPathFallback(f);
    }
  }

  private showPathFallback(f: ReceivedFile): void {
    try {
      promptAction.showDialog({
        title: '文件所在位置',
        message: f.path,
        buttons: [
          { text: '复制路径', color: '#2F7BFF' },
          { text: '打开文件', color: '#1F5FBF' },
          { text: '关闭', color: '#5E7696' }
        ]
      }).then((res: promptAction.ShowDialogSuccessResponse) => {
        if (res.index === 0) {
          this.copyText(f.path, '路径已复制');
        } else if (res.index === 1) {
          this.openReceivedFile(f);
        }
      }).catch(() => {
      });
    } catch (e) {
      this.copyText(f.path, '路径已复制');
    }
  }

  private heroDotColor(): string {
    if (this.connected && this.authed) {
      return '#22C55E';
    }
    if (this.running) {
      return '#F59E0B';
    }
    return '#2F7BFF';
  }

  private heroPillText(): string {
    if (this.connected && this.authed) {
      return '协同中';
    }
    if (this.running) {
      return '连接中';
    }
    return this.pairedDevices.length > 0 ? '待连接' : '未连接';
  }

  private heroPillTextColor(): string {
    if (this.connected && this.authed) {
      return '#137A43';
    }
    if (this.running) {
      return '#B54708';
    }
    return '#1F5FBF';
  }

  private heroPillBg(): string {
    if (this.connected && this.authed) {
      return '#E7F8EF';
    }
    if (this.running) {
      return '#FFF4E5';
    }
    return '#EAF4FF';
  }

  private startButtonText(): string {
    if (this.running) {
      if (this.connected) {
        return this.authed ? '停止协同（正在共享屏幕）' : '停止协同（等待配对…）';
      }
      return '停止协同（正在连接…）';
    }
    return '开始协同（共享屏幕）';
  }

  private isConnectedTo(p: PairedDevice): boolean {
    return this.running && this.selectedHost === p.host && this.selectedPort === p.port && this.ws !== null;
  }

  @Builder
  RenameCard() {
    Column({ space: 10 }) {
      Row({ space: 8 }) {
        Text('修改本机名称')
          .fontSize(16)
          .fontWeight(FontWeight.Bold)
          .fontColor('#0F2A4D')
          .layoutWeight(1)
        Text('取消')
          .fontSize(12)
          .fontColor('#5E7696')
          .padding({ left: 12, right: 12, top: 6, bottom: 6 })
          .backgroundColor('#F2F8FF')
          .borderRadius(999)
          .onClick(() => {
            this.renameOpen = false;
          })
      }
      .width('100%')
      .alignItems(VerticalAlign.Center)

      Text('改名后电脑端雷达圆球、协同窗口和已配对列表都会同步显示新名称；留空保存可恢复默认名称。')
        .fontSize(11)
        .fontColor('#6B82A0')
        .lineHeight(17)
        .width('100%')

      Row({ space: 8 }) {
        TextInput({ text: this.renameInput, placeholder: '例如：我的 Mate 70 Pro' })
          .maxLength(24)
          .fontSize(14)
          .fontColor('#14315C')
          .placeholderColor('#93A7C2')
          .backgroundColor('#F5F9FF')
          .borderRadius(12)
          .height(42)
          .layoutWeight(1)
          .onChange((v: string) => {
            this.renameInput = v;
          })
        Button('保存')
          .height(42)
          .fontSize(13)
          .fontWeight(FontWeight.Medium)
          .fontColor('#FFFFFF')
          .backgroundColor('#2F7BFF')
          .borderRadius(12)
          .padding({ left: 16, right: 16 })
          .onClick(() => {
            this.saveDeviceName();
          })
      }
      .width('100%')
      .alignItems(VerticalAlign.Center)
    }
    .width('100%')
    .padding(14)
    .backgroundColor('#FFFFFF')
    .borderRadius(20)
    .border({ width: 1, color: '#D5E6FF' })
    .shadow({ radius: 14, color: '#1A2F7BFF', offsetX: 0, offsetY: 6 })
  }

  @Builder
  HeaderBar() {
    Row({ space: 10 }) {
      Column({ space: 3 }) {
        Text('LUMFERRY')
          .fontSize(10)
          .fontWeight(FontWeight.Bold)
          .fontColor('#2F7BFF')
          .letterSpacing(1.6)
        Text('光埠快传')
          .fontSize(28)
          .fontWeight(FontWeight.Bold)
          .fontColor('#0F2A4D')
        Text('近场互传 · 多屏协同 · 端到端加密')
          .fontSize(12)
          .fontColor('#5E7696')
      }
      .alignItems(HorizontalAlign.Start)
      .layoutWeight(1)

      Text('✎ ' + this.deviceName)
        .fontSize(12)
        .fontWeight(FontWeight.Medium)
        .fontColor('#1F5FBF')
        .maxLines(1)
        .textOverflow({ overflow: TextOverflow.Ellipsis })
        .constraintSize({ maxWidth: 148 })
        .padding({ left: 12, right: 12, top: 7, bottom: 7 })
        .backgroundColor('#E6FFFFFF')
        .borderRadius(999)
        .border({ width: 1, color: '#D3E7FF' })
        .onClick(() => {
          this.openRename();
        })
    }
    .width('100%')
    .padding({ left: 4, right: 4, top: 2, bottom: 2 })
    .alignItems(VerticalAlign.Center)
  }

  @Builder
  TabBar() {
    Row() {
      Row() {
        Text('发送')
          .fontSize(15)
          .fontWeight(this.activeTab === 'send' ? FontWeight.Bold : FontWeight.Normal)
          .fontColor(this.activeTab === 'send' ? '#FFFFFF' : '#5E7696')
          .animation({ duration: 200, curve: Curve.EaseOut })
      }
      .height(42)
      .layoutWeight(1)
      .justifyContent(FlexAlign.Center)
      .backgroundColor(this.activeTab === 'send' ? '#2F7BFF' : Color.Transparent)
      .borderRadius(21)
      .scale({ x: this.activeTab === 'send' ? 1.03 : 1, y: this.activeTab === 'send' ? 1.03 : 1 })
      .animation({ duration: 240, curve: Curve.EaseOut })
      .onClick(() => {
        this.activeTab = 'send';
      })

      Row() {
        Text('接收')
          .fontSize(15)
          .fontWeight(this.activeTab === 'receive' ? FontWeight.Bold : FontWeight.Normal)
          .fontColor(this.activeTab === 'receive' ? '#FFFFFF' : '#5E7696')
          .animation({ duration: 200, curve: Curve.EaseOut })
      }
      .height(42)
      .layoutWeight(1)
      .justifyContent(FlexAlign.Center)
      .backgroundColor(this.activeTab === 'receive' ? '#2F7BFF' : Color.Transparent)
      .borderRadius(21)
      .scale({ x: this.activeTab === 'receive' ? 1.03 : 1, y: this.activeTab === 'receive' ? 1.03 : 1 })
      .animation({ duration: 240, curve: Curve.EaseOut })
      .onClick(() => {
        this.activeTab = 'receive';
      })

      Row() {
        Text('协同')
          .fontSize(15)
          .fontWeight(this.activeTab === 'collab' ? FontWeight.Bold : FontWeight.Normal)
          .fontColor(this.activeTab === 'collab' ? '#FFFFFF' : '#5E7696')
          .animation({ duration: 200, curve: Curve.EaseOut })
      }
      .height(42)
      .layoutWeight(1)
      .justifyContent(FlexAlign.Center)
      .backgroundColor(this.activeTab === 'collab' ? '#2F7BFF' : Color.Transparent)
      .borderRadius(21)
      .scale({ x: this.activeTab === 'collab' ? 1.03 : 1, y: this.activeTab === 'collab' ? 1.03 : 1 })
      .animation({ duration: 240, curve: Curve.EaseOut })
      .onClick(() => {
        this.activeTab = 'collab';
      })
    }
    .width('100%')
    .padding(4)
    .backgroundColor('#F5FFFFFF')
    .borderRadius(25)
    .border({ width: 1, color: '#D3E7FF' })
    .alignItems(VerticalAlign.Center)
  }

  @Builder
  PendingCard() {
    Column({ space: 12 }) {
      Row({ space: 8 }) {
        Column({ space: 3 }) {
          Text('待发送')
            .fontSize(21)
            .fontWeight(FontWeight.Bold)
            .fontColor('#0F2A4D')
          Text(this.pendingSummary())
            .fontSize(12)
            .fontColor('#5E7696')
            .width('100%')
        }
        .alignItems(HorizontalAlign.Start)
        .layoutWeight(1)

        Text('清空')
          .fontSize(12)
          .fontWeight(FontWeight.Medium)
          .fontColor('#6B82A0')
          .padding({ left: 14, right: 14, top: 7, bottom: 7 })
          .backgroundColor('#F4F9FF')
          .borderRadius(999)
          .opacity(this.pendingItems.length === 0 ? 0.45 : 1)
          .onClick(() => {
            this.clearPending();
          })
      }
      .width('100%')
      .alignItems(VerticalAlign.Top)

      if (this.pendingItems.length === 0) {
        Column({ space: 4 }) {
          Text('发送台是空的')
            .fontSize(14)
            .fontColor('#5E7696')
            .textAlign(TextAlign.Center)
          Text('选择文件、粘贴链接或读取剪贴板，再点下方电脑图标即可发送')
            .fontSize(12)
            .fontColor('#7A90AD')
            .lineHeight(18)
            .textAlign(TextAlign.Center)
        }
        .width('100%')
        .padding({ left: 12, right: 12, top: 20, bottom: 20 })
        .backgroundColor('#F5F9FF')
        .borderRadius(16)
        .alignItems(HorizontalAlign.Center)
      } else {
        Column({ space: 8 }) {
          ForEach(this.pendingItems, (it: PendingItem) => {
            Row({ space: 10 }) {
              Stack() {
                Text(this.badgeLabel(it.kind, it.name))
                  .fontSize(12)
                  .fontWeight(FontWeight.Bold)
                  .fontColor('#FFFFFF')
              }
              .width(38)
              .height(38)
              .backgroundColor(this.badgeColor(it.kind, it.name))
              .borderRadius(19)

              Column({ space: 2 }) {
                Text(it.name)
                  .fontSize(14)
                  .fontWeight(FontWeight.Bold)
                  .fontColor('#0F2A4D')
                  .maxLines(1)
                  .textOverflow({ overflow: TextOverflow.Ellipsis })
                  .width('100%')
                Text(it.kind === 'file'
                  ? `文件${it.size > 0 ? ' · ' + this.fmtBytes(it.size) : ''} · 端到端加密`
                  : (it.kind === 'link' ? `链接 · ${it.content}` : '文字 · 端到端加密发送'))
                  .fontSize(11)
                  .fontColor('#6B82A0')
                  .maxLines(1)
                  .textOverflow({ overflow: TextOverflow.Ellipsis })
                  .width('100%')
              }
              .alignItems(HorizontalAlign.Start)
              .layoutWeight(1)

              Text('×')
                .fontSize(16)
                .fontColor('#6B82A0')
                .width(30)
                .height(30)
                .textAlign(TextAlign.Center)
                .backgroundColor('#EAF4FF')
                .borderRadius(15)
                .onClick(() => {
                  this.removePending(it.id);
                })
            }
            .width('100%')
            .padding(10)
            .backgroundColor('#F4FAFF')
            .borderRadius(14)
            .alignItems(VerticalAlign.Center)
          }, (it: PendingItem) => `${it.id}`)
        }
        .width('100%')
      }

      Button('＋ 添加文件')
        .width('100%')
        .height(46)
        .fontSize(15)
        .fontWeight(FontWeight.Medium)
        .fontColor('#FFFFFF')
        .backgroundColor('#2F7BFF')
        .borderRadius(23)
        .onClick(() => {
          this.pickFilesToSend();
        })

      Button('读取剪贴板并加入发送台')
        .width('100%')
        .height(44)
        .fontSize(14)
        .fontWeight(FontWeight.Medium)
        .fontColor('#1F5FBF')
        .backgroundColor('#EAF4FF')
        .borderRadius(22)
        .onClick(() => {
          this.pasteClipboardToPending();
        })

      Row({ space: 8 }) {
        TextInput({ text: this.linkInput, placeholder: '粘贴链接或文字' })
          .layoutWeight(1)
          .height(44)
          .fontSize(13)
          .fontColor('#0F2A4D')
          .placeholderColor('#9AAFC8')
          .backgroundColor('#F5F9FF')
          .borderRadius(14)
          .border({ width: 1, color: '#DCEBFF' })
          .padding({ left: 12, right: 12 })
          .onChange((value: string) => {
            this.linkInput = value;
          })
        Button('加入')
          .height(44)
          .fontSize(14)
          .fontWeight(FontWeight.Medium)
          .fontColor('#1F5FBF')
          .backgroundColor('#EAF4FF')
          .borderRadius(14)
          .padding({ left: 16, right: 16 })
          .onClick(() => {
            this.addLinkFromInput();
          })
      }
      .width('100%')
      .alignItems(VerticalAlign.Center)

      Text('链接、文字和文件会一起端到端加密发送；不会录制屏幕')
        .fontSize(11)
        .fontColor('#6B82A0')
        .width('100%')
    }
    .width('100%')
    .padding(16)
    .backgroundColor('#F7FFFFFF')
    .borderRadius(24)
    .border({ width: 1, color: '#D3E7FF' })
    .shadow({ radius: 24, color: '#142F6BFF', offsetX: 0, offsetY: 8 })
    .alignItems(HorizontalAlign.Start)
  }

  @Builder
  DeviceGrid(title: string, subtitle: string) {
    Column({ space: 6 }) {
      Row({ space: 8 }) {
        Column({ space: 3 }) {
          Text(title)
            .fontSize(21)
            .fontWeight(FontWeight.Bold)
            .fontColor('#0F2A4D')
          Text(subtitle)
            .fontSize(12)
            .fontColor('#5E7696')
            .width('100%')
        }
        .alignItems(HorizontalAlign.Start)
        .layoutWeight(1)

        Text(`${this.deviceTiles().length} 台`)
          .fontSize(12)
          .fontWeight(FontWeight.Medium)
          .fontColor('#1F5FBF')
          .padding({ left: 12, right: 12, top: 6, bottom: 6 })
          .backgroundColor('#EAF4FF')
          .borderRadius(999)
      }
      .width('100%')
      .alignItems(VerticalAlign.Top)

      if (this.deviceTiles().length === 0) {
        Text('暂未发现电脑\n请确认电脑端光埠快传已打开且在同一 Wi-Fi，匹配后会自动出现；也可到「协同」页搜索或手动输入 IP')
          .fontSize(12)
          .fontColor('#7A90AD')
          .lineHeight(19)
          .textAlign(TextAlign.Center)
          .width('100%')
          .padding({ left: 8, right: 8, top: 20, bottom: 12 })
      } else {
        Flex({ wrap: FlexWrap.Wrap }) {
          ForEach(this.deviceTiles(), (t: DeviceTile) => {
            Column({ space: 4 }) {
              Stack({ alignContent: Alignment.BottomEnd }) {
                Stack() {
                  Text(t.peer ? (t.kind === 'tablet' ? '平板' : '手机') : 'PC')
                    .fontSize(t.peer ? 12 : 14)
                    .fontWeight(FontWeight.Bold)
                    .fontColor(t.peer ? '#4F6FA5' : (t.paired ? '#FFFFFF' : '#1F5FBF'))
                }
                .width(56)
                .height(56)
                .backgroundColor(t.peer ? '#F1F6FF' : (t.paired ? (t.live ? '#10B981' : '#2F7BFF') : '#EAF4FF'))
                .borderRadius(28)
                .border({ width: t.peer || !t.paired ? 1 : 0, color: t.peer ? '#C9DCF8' : '#9FC7FF' })

                if (t.paired) {
                  Circle()
                    .width(12)
                    .height(12)
                    .backgroundColor(t.live ? '#22C55E' : '#2F7BFF')
                    .border({ width: 2, color: '#FFFFFF' })
                    .margin({ right: 2, bottom: 2 })
                }
              }
              .width(60)
              .height(60)

              Text(t.name)
                .fontSize(t.name.length > 15 ? 10 : 11)
                .fontWeight(FontWeight.Bold)
                .fontColor('#0F2A4D')
                .maxLines(2)
                .textAlign(TextAlign.Center)
                .textOverflow({ overflow: TextOverflow.Ellipsis })
                .width('100%')
              Text(this.tileSub(t))
                .fontSize(9)
                .fontColor(t.paired ? '#2F7BFF' : '#6B82A0')
                .maxLines(1)
                .textAlign(TextAlign.Center)
                .textOverflow({ overflow: TextOverflow.Ellipsis })
                .width('100%')
            }
            .width('25%')
            .padding({ left: 4, right: 4, top: 10, bottom: 6 })
            .alignItems(HorizontalAlign.Center)
            .onClick(() => {
              this.onDeviceTileTap(t);
            })
          }, (t: DeviceTile) => t.key)
        }
        .width('100%')
        .margin({ top: 4 })
      }
    }
    .width('100%')
    .padding(16)
    .backgroundColor('#F7FFFFFF')
    .borderRadius(24)
    .border({ width: 1, color: '#D3E7FF' })
    .shadow({ radius: 20, color: '#0F2F6BFF', offsetX: 0, offsetY: 6 })
    .alignItems(HorizontalAlign.Start)
  }

  @Builder
  SendPage() {
    Column({ space: 14 }) {
      if (this.shareOpen) {
        this.ShareSheetCard()
      }
      this.PendingCard()
      if (this.sendingPending || this.sendMessage.length > 0) {
        Column({ space: 8 }) {
          Text(this.sendMessage)
            .fontSize(13)
            .fontWeight(FontWeight.Bold)
            .fontColor(this.sendError ? '#B42318' : (this.sendDone ? '#0E8F55' : '#1F5FBF'))
            .width('100%')
          Progress({ value: this.sendProgress, total: 100, type: ProgressType.Linear })
            .width('100%')
            .height(6)
            .color(this.sendError ? '#E05656' : (this.sendDone ? '#12B76A' : '#2F7BFF'))
            .backgroundColor('#DCEBFF')
        }
        .width('100%')
        .padding(14)
        .backgroundColor(this.sendError ? '#FFF5F5' : '#F4F9FF')
        .borderRadius(18)
        .border({ width: 1, color: this.sendError ? '#F3C1C1' : '#DCEBFF' })
        .alignItems(HorizontalAlign.Start)
      }
      this.DeviceGrid('附近的设备', '点一下电脑或附近的手机 / 平板头像即可发送；手机与平板之间端到端加密直传')
    }
    .width('100%')
  }

  @Builder
  ReceivedFilesCard() {
    Column({ space: 12 }) {
      Row({ space: 8 }) {
        Column({ space: 3 }) {
          Text('收到的文件')
            .fontSize(21)
            .fontWeight(FontWeight.Bold)
            .fontColor('#0F2A4D')
          Text(this.receivedSummary())
            .fontSize(12)
            .fontColor('#5E7696')
            .width('100%')
        }
        .alignItems(HorizontalAlign.Start)
        .layoutWeight(1)

        Text('清空记录')
          .fontSize(12)
          .fontWeight(FontWeight.Medium)
          .fontColor('#6B82A0')
          .padding({ left: 14, right: 14, top: 7, bottom: 7 })
          .backgroundColor('#F4F9FF')
          .borderRadius(999)
          .opacity(this.receivedFiles.length === 0 ? 0.45 : 1)
          .onClick(() => {
            this.clearReceivedFiles();
          })
      }
      .width('100%')
      .alignItems(VerticalAlign.Top)

      if (this.receivedFiles.length === 0) {
        Column({ space: 4 }) {
          Text('还没有收到文件')
            .fontSize(14)
            .fontColor('#5E7696')
            .textAlign(TextAlign.Center)
          Text('电脑端发来文件后，会自动保存在应用接收目录并显示在这里')
            .fontSize(12)
            .fontColor('#7A90AD')
            .lineHeight(18)
            .textAlign(TextAlign.Center)
        }
        .width('100%')
        .padding({ left: 12, right: 12, top: 20, bottom: 20 })
        .backgroundColor('#F5F9FF')
        .borderRadius(16)
        .alignItems(HorizontalAlign.Center)
      } else {
        Column({ space: 8 }) {
          ForEach(this.receivedFiles, (f: ReceivedFile) => {
            Row({ space: 10 }) {
              Stack() {
                Text(this.badgeLabel('file', f.name))
                  .fontSize(12)
                  .fontWeight(FontWeight.Bold)
                  .fontColor('#FFFFFF')
              }
              .width(40)
              .height(40)
              .backgroundColor(this.badgeColor('file', f.name))
              .borderRadius(20)

              Column({ space: 2 }) {
                Text(f.name)
                  .fontSize(14)
                  .fontWeight(FontWeight.Bold)
                  .fontColor('#0F2A4D')
                  .maxLines(1)
                  .textOverflow({ overflow: TextOverflow.Ellipsis })
                  .width('100%')
                Text(`${f.time > 0 ? this.fmtTime(f.time) + ' · ' : ''}${f.size > 0 ? this.fmtBytes(f.size) + ' · ' : ''}应用接收目录`)
                  .fontSize(11)
                  .fontColor('#6B82A0')
                  .maxLines(1)
                  .textOverflow({ overflow: TextOverflow.Ellipsis })
                  .width('100%')
              }
              .alignItems(HorizontalAlign.Start)
              .layoutWeight(1)

              Column({ space: 5 }) {
                Text('打开')
                  .fontSize(11)
                  .fontWeight(FontWeight.Bold)
                  .fontColor('#FFFFFF')
                  .padding({ left: 12, right: 12, top: 7, bottom: 7 })
                  .backgroundColor('#2F7BFF')
                  .borderRadius(999)
                  .onClick(() => {
                    this.openReceivedFile(f);
                  })
                Text('打开位置')
                  .fontSize(11)
                  .fontWeight(FontWeight.Medium)
                  .fontColor('#1F5FBF')
                  .padding({ left: 10, right: 10, top: 6, bottom: 6 })
                  .backgroundColor('#EAF4FF')
                  .borderRadius(999)
                  .onClick(() => {
                    this.openReceivedLocation(f);
                  })
              }
              .alignItems(HorizontalAlign.Center)
            }
            .width('100%')
            .padding(10)
            .backgroundColor('#F7FBFF')
            .borderRadius(14)
            .border({ width: 1, color: '#E0EDFF' })
            .alignItems(VerticalAlign.Center)
          }, (f: ReceivedFile) => `${f.path}-${f.time}`)
        }
        .width('100%')
      }
    }
    .width('100%')
    .padding(16)
    .backgroundColor('#F7FFFFFF')
    .borderRadius(24)
    .border({ width: 1, color: '#D3E7FF' })
    .shadow({ radius: 20, color: '#0F2F6BFF', offsetX: 0, offsetY: 6 })
    .alignItems(HorizontalAlign.Start)
  }

  @Builder
  LinkRecordsCard() {
    Column({ space: 10 }) {
      Column({ space: 3 }) {
        Text('链接记录')
          .fontSize(21)
          .fontWeight(FontWeight.Bold)
          .fontColor('#0F2A4D')
        Text(this.linkItems.length === 0 ? '电脑发来的网页与分享链接会显示在这里' : `共 ${this.linkItems.length} 条链接 · 可打开或复制`)
          .fontSize(12)
          .fontColor('#5E7696')
          .width('100%')
      }
      .alignItems(HorizontalAlign.Start)
      .width('100%')

      if (this.linkItems.length > 0) {
        Column({ space: 8 }) {
          ForEach(this.linkItems, (it: LinkItem, idx: number) => {
            Column({ space: 6 }) {
              Row({ space: 6 }) {
                Text(it.incoming ? '收到' : '已发送')
                  .fontSize(10)
                  .fontWeight(FontWeight.Bold)
                  .fontColor(it.incoming ? '#137A43' : '#1F5FBF')
                  .padding({ left: 8, right: 8, top: 3, bottom: 3 })
                  .backgroundColor(it.incoming ? '#E7F8EF' : '#EAF4FF')
                  .borderRadius(999)
                Text(it.incoming ? `来自 ${it.from}` : `发往 ${it.from}`)
                  .fontSize(11)
                  .fontColor('#6B82A0')
                  .maxLines(1)
                  .textOverflow({ overflow: TextOverflow.Ellipsis })
                  .layoutWeight(1)
                Text(it.time)
                  .fontSize(10)
                  .fontColor('#8FA4BE')
              }
              .width('100%')
              .alignItems(VerticalAlign.Center)

              Text(it.title.length > 0 && it.title !== it.url ? it.title : it.url)
                .fontSize(14)
                .fontWeight(FontWeight.Bold)
                .fontColor('#0F2A4D')
                .maxLines(1)
                .textOverflow({ overflow: TextOverflow.Ellipsis })
                .width('100%')
              if (it.title.length > 0 && it.title !== it.url) {
                Text(it.url)
                  .fontSize(11)
                  .fontColor('#6B82A0')
                  .maxLines(1)
                  .textOverflow({ overflow: TextOverflow.Ellipsis })
                  .width('100%')
              }
              Row({ space: 8 }) {
                Blank()
                Text('复制')
                  .fontSize(12)
                  .fontWeight(FontWeight.Medium)
                  .fontColor('#1F5FBF')
                  .padding({ left: 14, right: 14, top: 6, bottom: 6 })
                  .backgroundColor('#EAF4FF')
                  .borderRadius(999)
                  .onClick(() => {
                    this.copyLinkItem(it.url);
                  })
                Text('打开')
                  .fontSize(12)
                  .fontWeight(FontWeight.Medium)
                  .fontColor('#FFFFFF')
                  .padding({ left: 14, right: 14, top: 6, bottom: 6 })
                  .backgroundColor('#2F7BFF')
                  .borderRadius(999)
                  .onClick(() => {
                    this.openLinkItem(it.url);
                  })
              }
              .width('100%')
            }
            .width('100%')
            .padding(12)
            .backgroundColor(it.incoming ? '#F1FBF6' : '#F4F9FF')
            .borderRadius(14)
            .border({ width: 1, color: it.incoming ? '#BFE8CF' : '#DCEBFF' })
          }, (it: LinkItem, idx: number) => `${it.time}-${idx}-${it.url}`)
        }
        .width('100%')
      }
    }
    .width('100%')
    .padding(16)
    .backgroundColor('#F7FFFFFF')
    .borderRadius(24)
    .border({ width: 1, color: '#D3E7FF' })
    .shadow({ radius: 20, color: '#0F2F6BFF', offsetX: 0, offsetY: 6 })
    .alignItems(HorizontalAlign.Start)
  }

  @Builder
  ReceivePage() {
    Column({ space: 14 }) {
      Column({ space: 10 }) {
        Row({ space: 10 }) {
          Column({ space: 3 }) {
            Text('接收台')
              .fontSize(21)
              .fontWeight(FontWeight.Bold)
              .fontColor('#0F2A4D')
            Text('等待电脑发送文件 · 自动加密接收')
              .fontSize(12)
              .fontColor('#5E7696')
              .width('100%')
          }
          .alignItems(HorizontalAlign.Start)
          .layoutWeight(1)

          Text('端到端加密')
            .fontSize(11)
            .fontWeight(FontWeight.Medium)
            .fontColor('#1F5FBF')
            .padding({ left: 12, right: 12, top: 6, bottom: 6 })
            .backgroundColor('#EAF4FF')
            .borderRadius(999)
        }
        .width('100%')
        .alignItems(VerticalAlign.Center)

        Text(this.status)
          .fontSize(12)
          .fontColor('#33557F')
          .width('100%')
          .lineHeight(18)
          .padding({ left: 12, right: 12, top: 9, bottom: 9 })
          .backgroundColor('#F2F8FF')
          .borderRadius(12)
      }
      .width('100%')
      .padding(16)
      .backgroundColor('#F7FFFFFF')
      .borderRadius(24)
      .border({ width: 1, color: '#D3E7FF' })
      .shadow({ radius: 20, color: '#0F2F6BFF', offsetX: 0, offsetY: 6 })
      .alignItems(HorizontalAlign.Start)

      this.ReceivedFilesCard()
      this.LinkRecordsCard()
      this.DeviceGrid('继续发送', '点击已配对电脑发送待发送内容')
    }
    .width('100%')
  }

  @Builder
  CollabPage() {
    Column({ space: 14 }) {
      if (this.pairRequired) {
        this.PairCard()
      }
      this.HeroCard()
      this.LogCard()
    }
    .width('100%')
  }

  @Builder
  ShareSheetCard() {
    Column({ space: 12 }) {
      Row({ space: 10 }) {
        Stack() {
          Image($r('app.media.ic_share')).width(22).height(22)
        }
        .width(42)
        .height(42)
        .backgroundColor('#EAF4FF')
        .borderRadius(14)

        Column({ space: 2 }) {
          Text('分享到电脑')
            .fontSize(18)
            .fontWeight(FontWeight.Bold)
            .fontColor('#0F2A4D')
          Text('来自系统分享 · 端到端加密直传，不录屏')
            .fontSize(11)
            .fontColor('#5E7696')
        }
        .alignItems(HorizontalAlign.Start)
        .layoutWeight(1)

        if (!this.shareSending) {
          Text(this.shareDone ? '完成' : '关闭')
            .fontSize(12)
            .fontWeight(FontWeight.Medium)
            .fontColor('#2F7BFF')
            .padding({ left: 10, right: 10, top: 6, bottom: 6 })
            .backgroundColor('#EAF4FF')
            .borderRadius(999)
            .onClick(() => {
              this.closeShareSheet();
            })
        }
      }
      .width('100%')
      .alignItems(VerticalAlign.Center)

      Column({ space: 8 }) {
        ForEach(this.shareItems, (it: SharedPayload) => {
          Row({ space: 10 }) {
            Stack() {
              Text(ShareInbox.kindLabel(it))
                .fontSize(11)
                .fontWeight(FontWeight.Bold)
                .fontColor('#1F5FBF')
            }
            .width(40)
            .height(40)
            .backgroundColor('#EAF4FF')
            .borderRadius(12)

            Column({ space: 3 }) {
              Text(it.name.length > 0 ? it.name : ShareInbox.kindLabel(it))
                .fontSize(14)
                .fontWeight(FontWeight.Medium)
                .fontColor('#0F2A4D')
                .maxLines(1)
                .textOverflow({ overflow: TextOverflow.Ellipsis })
                .width('100%')
              Text(it.kind === 'file' ? '将保存到电脑的接收目录' : it.content)
                .fontSize(11)
                .fontColor('#6B82A0')
                .maxLines(1)
                .textOverflow({ overflow: TextOverflow.Ellipsis })
                .width('100%')
            }
            .alignItems(HorizontalAlign.Start)
            .layoutWeight(1)
          }
          .width('100%')
          .padding(10)
          .backgroundColor('#F5F9FF')
          .borderRadius(14)
          .border({ width: 1, color: '#DCEBFF' })
        }, (it: SharedPayload) => `${it.id}`)
      }
      .width('100%')

      if (this.pairedDevices.length === 0) {
        Text('还没有已配对电脑。先在下方「协同电脑」里连接电脑并输入一次 6 位配对码，之后在任意 App 分享时选「光埠快传」就能直接发送。')
          .fontSize(12)
          .lineHeight(18)
          .fontColor('#5E7696')
          .width('100%')
      } else {
        Text('发送到')
          .fontSize(11)
          .fontWeight(FontWeight.Medium)
          .fontColor('#5E7696')
          .width('100%')
        Scroll() {
          Row({ space: 8 }) {
            ForEach(this.pairedDevices, (p: PairedDevice) => {
              Row({ space: 6 }) {
                Circle()
                  .width(7)
                  .height(7)
                  .backgroundColor(this.shareTarget === `${p.host}:${p.port}` ? '#FFFFFF' : '#2F7BFF')
                Text(p.name)
                  .fontSize(13)
                  .fontWeight(FontWeight.Medium)
                  .fontColor(this.shareTarget === `${p.host}:${p.port}` ? '#FFFFFF' : '#1F4C85')
                  .maxLines(1)
              }
              .padding({ left: 12, right: 14, top: 9, bottom: 9 })
              .backgroundColor(this.shareTarget === `${p.host}:${p.port}` ? '#2F7BFF' : '#F2F8FF')
              .borderRadius(999)
              .border({
                width: 1,
                color: this.shareTarget === `${p.host}:${p.port}` ? '#2F7BFF' : '#BFD9FF'
              })
              .onClick(() => {
                if (!this.shareSending) {
                  this.shareTarget = `${p.host}:${p.port}`;
                }
              })
            }, (p: PairedDevice) => `${p.host}:${p.port}`)
          }
        }
        .scrollable(ScrollDirection.Horizontal)
        .scrollBar(BarState.Off)
        .width('100%')
      }

      if (this.shareSending) {
        Column({ space: 6 }) {
          Progress({ value: this.shareProgress, total: 100, type: ProgressType.Linear })
            .width('100%')
            .height(6)
            .color('#2F7BFF')
            .backgroundColor('#DCEBFF')
          Text(this.shareMessage)
            .fontSize(12)
            .fontColor('#1F5FBF')
            .width('100%')
        }
        .width('100%')
      } else if (this.shareMessage.length > 0) {
        Text(this.shareMessage)
          .fontSize(12)
          .fontColor(this.shareError ? '#B42318' : '#137A43')
          .width('100%')
          .lineHeight(18)
          .padding(10)
          .backgroundColor(this.shareError ? '#FEF3F2' : '#ECFDF3')
          .borderRadius(12)
      }

      if (this.pairedDevices.length > 0) {
        Button(this.shareDone ? '已发送 · 完成' : (this.shareSending ? '正在发送…' : '发送到电脑'))
          .width('100%')
          .height(50)
          .fontSize(15)
          .fontWeight(FontWeight.Medium)
          .fontColor('#FFFFFF')
          .backgroundColor(this.shareSending ? '#8FB8FF' : '#2F7BFF')
          .borderRadius(16)
          .enabled(!this.shareSending)
          .onClick(() => {
            this.sendSharedItems();
          })
      }
    }
    .width('100%')
    .padding(16)
    .backgroundColor('#F7FFFFFF')
    .borderRadius(26)
    .border({ width: 1.5, color: '#8FBEFF' })
    .shadow({ radius: 26, color: '#332F7BFF', offsetX: 0, offsetY: 10 })
    .alignItems(HorizontalAlign.Start)
  }

  @Builder
  PairCard() {
    Column({ space: 12 }) {
      Row({ space: 8 }) {
        Stack() {
          Image($r('app.media.ic_shield')).width(20).height(20)
        }
        .width(36)
        .height(36)
        .backgroundColor('#EAF4FF')
        .borderRadius(12)

        Column({ space: 2 }) {
          Text('输入配对码')
            .fontSize(18)
            .fontWeight(FontWeight.Bold)
            .fontColor('#0F2A4D')
            .width('100%')
          Text('输入电脑屏幕上的 6 位配对码，完成后自动记住这台电脑')
            .fontSize(11)
            .fontColor('#6B82A0')
            .width('100%')
        }
        .alignItems(HorizontalAlign.Start)
        .layoutWeight(1)
      }
      .width('100%')
      .alignItems(VerticalAlign.Center)

      Stack() {
        Row({ space: 6 }) {
          ForEach(PAIR_CELLS, (i: number) => {
            Text(this.pairCode.length > i ? this.pairCode.substring(i, i + 1) : '')
              .width(40)
              .height(54)
              .textAlign(TextAlign.Center)
              .fontSize(25)
              .fontWeight(FontWeight.Bold)
              .fontColor('#0F2A4D')
              .backgroundColor(this.pairCode.length === i ? '#FFFFFF' : '#EEF6FF')
              .borderRadius(13)
              .border({
                width: this.pairCode.length === i ? 2 : 1,
                color: this.pairCode.length === i ? '#2F7BFF' : '#CFE3FF'
              })
          }, (i: number) => `${i}`)
        }

        TextInput({ text: this.pairCode })
          .width('100%')
          .height(56)
          .opacity(0.01)
          .caretColor(Color.Transparent)
          .backgroundColor(Color.Transparent)
          .fontSize(1)
          .type(InputType.Number)
          .maxLength(6)
          .onChange((value: string) => {
            const digits = value.replace(/[^0-9]/g, '').slice(0, 6);
            this.pairCode = digits;
            this.pairError = '';
          })
      }
      .width('100%')
      .height(56)

      if (this.pairError.length > 0) {
        Text(this.pairError)
          .fontSize(12)
          .fontWeight(FontWeight.Medium)
          .fontColor('#B42318')
          .textAlign(TextAlign.Center)
          .width('100%')
      }

      Button('确认配对')
        .width('100%')
        .height(48)
        .fontSize(15)
        .fontWeight(FontWeight.Medium)
        .fontColor('#FFFFFF')
        .backgroundColor('#2F7BFF')
        .borderRadius(15)
        .onClick(() => {
          this.submitPairCode();
        })
    }
    .width('100%')
    .padding(16)
    .backgroundColor('#F7FFFFFF')
    .borderRadius(26)
    .border({ width: 1.5, color: '#8FBEFF' })
    .shadow({ radius: 26, color: '#262F7BFF', offsetX: 0, offsetY: 10 })
    .alignItems(HorizontalAlign.Start)
  }

  @Builder
  HeroCard() {
    Column({ space: 14 }) {
      Row({ space: 12 }) {
        Stack() {
          Image($r('app.media.ic_device')).width(24).height(24)
        }
        .width(46)
        .height(46)
        .backgroundColor('#EAF4FF')
        .borderRadius(15)

        Column({ space: 3 }) {
          Text('协同电脑')
            .fontSize(19)
            .fontWeight(FontWeight.Bold)
            .fontColor('#0F2A4D')
          Text('镜像屏幕 · 电脑操控 · 剪贴板同步')
            .fontSize(11)
            .fontColor('#6B82A0')
        }
        .alignItems(HorizontalAlign.Start)
        .layoutWeight(1)

        Row({ space: 5 }) {
          Circle().width(7).height(7).backgroundColor(this.heroDotColor())
          Text(this.heroPillText())
            .fontSize(11)
            .fontWeight(FontWeight.Medium)
            .fontColor(this.heroPillTextColor())
        }
        .padding({ left: 10, right: 10, top: 6, bottom: 6 })
        .backgroundColor(this.heroPillBg())
        .borderRadius(999)
      }
      .width('100%')
      .alignItems(VerticalAlign.Center)

      Row({ space: 8 }) {
        Circle()
          .width(7)
          .height(7)
          .backgroundColor(this.connected && this.authed ? '#22C55E' : '#2F7BFF')
        Text(this.status)
          .fontSize(13)
          .fontWeight(FontWeight.Medium)
          .fontColor('#33557F')
          .layoutWeight(1)
          .lineHeight(19)
      }
      .width('100%')
      .padding({ left: 12, right: 12, top: 10, bottom: 10 })
      .backgroundColor('#F2F8FF')
      .borderRadius(14)

      Button(this.startButtonText())
        .width('100%')
        .height(52)
        .fontSize(16)
        .fontWeight(FontWeight.Medium)
        .fontColor('#FFFFFF')
        .backgroundColor(this.running ? '#E5484D' : '#2F7BFF')
        .borderRadius(16)
        .shadow({ radius: 16, color: this.running ? '#33E5484D' : '#332F7BFF', offsetX: 0, offsetY: 8 })
        .onClick(() => {
          this.startOrStop();
        })

      if (this.pairedDevices.length === 0) {
        Column({ space: 4 }) {
          Text('还没有已配对电脑')
            .fontSize(13)
            .fontWeight(FontWeight.Medium)
            .fontColor('#33557F')
            .width('100%')
          Text('首次连接时在电脑屏幕上查看 6 位配对码并在手机输入；成功后自动记住，下次免配对直连。')
            .fontSize(11)
            .fontColor('#7A90AD')
            .lineHeight(17)
            .width('100%')
        }
        .width('100%')
        .padding({ top: 2, bottom: 2 })
      } else {
        Column({ space: 8 }) {
          Text('已配对电脑 · 一键连接')
            .fontSize(12)
            .fontWeight(FontWeight.Medium)
            .fontColor('#5E7696')
            .width('100%')

          ForEach(this.pairedDevices, (p: PairedDevice) => {
            Row({ space: 10 }) {
              Stack() {
                Text(p.name.length > 0 ? p.name.substring(0, 1).toUpperCase() : 'PC')
                  .fontSize(16)
                  .fontWeight(FontWeight.Bold)
                  .fontColor('#2F7BFF')
              }
              .width(38)
              .height(38)
              .backgroundColor('#EAF4FF')
              .borderRadius(12)

              Column({ space: 2 }) {
                Text(p.name)
                  .fontSize(15)
                  .fontWeight(FontWeight.Medium)
                  .fontColor('#0F2A4D')
                  .maxLines(1)
                  .textOverflow({ overflow: TextOverflow.Ellipsis })
                  .width('100%')
                Text(`${p.host}:${p.port} · 免配对`)
                  .fontSize(11)
                  .fontColor('#6B82A0')
                  .width('100%')
              }
              .alignItems(HorizontalAlign.Start)
              .layoutWeight(1)

              Button(this.isConnectedTo(p) ? '已连接' : '连接')
                .height(36)
                .fontSize(13)
                .fontWeight(FontWeight.Medium)
                .fontColor(this.isConnectedTo(p) ? '#1F5FBF' : '#FFFFFF')
                .backgroundColor(this.isConnectedTo(p) ? '#EAF4FF' : '#2F7BFF')
                .borderRadius(12)
                .onClick(() => {
                  this.connectPaired(p);
                })
            }
            .width('100%')
            .padding(12)
            .backgroundColor('#F7FBFF')
            .borderRadius(16)
            .border({ width: 1, color: this.isConnectedTo(p) ? '#9FC7FF' : '#DCEBFF' })
          }, (p: PairedDevice) => `${p.host}:${p.port}`)
        }
        .width('100%')
      }

      Button(this.scanningView ? '正在查找附近电脑…' : (this.devices.length > 0 ? '重新扫描附近电脑' : '查找同一局域网内的电脑'))
        .width('100%')
        .height(46)
        .fontSize(14)
        .fontWeight(FontWeight.Medium)
        .fontColor('#1F5FBF')
        .backgroundColor('#EAF4FF')
        .borderRadius(14)
        .enabled(!this.scanningView && !this.connected)
        .onClick(() => {
          this.startScan();
        })

      if (this.devices.length > 0) {
        Column({ space: 8 }) {
          ForEach(this.devices, (d: DeviceInfo) => {
            Row({ space: 10 }) {
              Stack() {
                Image($r('app.media.ic_device')).width(20).height(20)
              }
              .width(34)
              .height(34)
              .backgroundColor('#EAF4FF')
              .borderRadius(11)

              Column({ space: 2 }) {
                Text(d.name)
                  .fontSize(14)
                  .fontWeight(FontWeight.Medium)
                  .fontColor('#0F2A4D')
                  .maxLines(1)
                  .textOverflow({ overflow: TextOverflow.Ellipsis })
                  .width('100%')
                Text(`${d.ip}:${d.port}`)
                  .fontSize(11)
                  .fontColor('#6B82A0')
                  .width('100%')
              }
              .alignItems(HorizontalAlign.Start)
              .layoutWeight(1)

              Text(this.selectedKey === `${d.ip}:${d.port}` ? '已选择' : '选择')
                .fontSize(12)
                .fontWeight(FontWeight.Medium)
                .fontColor(this.selectedKey === `${d.ip}:${d.port}` ? '#FFFFFF' : '#1F5FBF')
                .padding({ left: 12, right: 12, top: 7, bottom: 7 })
                .backgroundColor(this.selectedKey === `${d.ip}:${d.port}` ? '#2F7BFF' : '#EAF4FF')
                .borderRadius(999)
            }
            .width('100%')
            .padding(11)
            .backgroundColor(this.selectedKey === `${d.ip}:${d.port}` ? '#EEF6FF' : '#FFFFFF')
            .borderRadius(14)
            .border({ width: 1, color: this.selectedKey === `${d.ip}:${d.port}` ? '#8FBEFF' : '#E0EDFF' })
            .onClick(() => {
              this.selectDevice(d.ip, d.port, `${d.name} · ${d.ip}:${d.port}`);
            })
          }, (d: DeviceInfo) => `${d.ip}:${d.port}`)
        }
        .width('100%')
      }

      if (this.peerDevices.length > 0) {
        Column({ space: 8 }) {
          Text(`附近的手机 / 平板 · ${this.peerDevices.length} 台（点一下头像直传）`)
            .fontSize(12)
            .fontWeight(FontWeight.Medium)
            .fontColor('#5E7696')
            .width('100%')
          ForEach(this.peerDevices, (p: NearbyPeer) => {
            Row({ space: 10 }) {
              Stack() {
                Text(p.kind === 'tablet' ? '平板' : '手机')
                  .fontSize(11)
                  .fontWeight(FontWeight.Bold)
                  .fontColor('#4F6FA5')
              }
              .width(34)
              .height(34)
              .backgroundColor('#F1F6FF')
              .borderRadius(11)
              .border({ width: 1, color: '#C9DCF8' })

              Column({ space: 2 }) {
                Text(p.name)
                  .fontSize(14)
                  .fontWeight(FontWeight.Medium)
                  .fontColor('#0F2A4D')
                  .maxLines(1)
                  .textOverflow({ overflow: TextOverflow.Ellipsis })
                  .width('100%')
                Text(`${p.ip} · 匿名标签 ${p.tag.substring(0, 4).toUpperCase()}… · 同一局域网`)
                  .fontSize(11)
                  .fontColor('#6B82A0')
                  .width('100%')
              }
              .alignItems(HorizontalAlign.Start)
              .layoutWeight(1)
            }
            .width('100%')
            .padding(11)
            .backgroundColor('#F8FBFF')
            .borderRadius(14)
            .border({ width: 1, color: '#DCEBFF' })
            .onClick(() => {
              const tile: DeviceTile = {
                key: p.key, name: p.name, host: p.ip, port: 0, paired: false, live: false,
                peer: true, kind: p.kind, via: p.via, tag: p.tag
              };
              this.onDeviceTileTap(tile);
            })
          }, (p: NearbyPeer) => p.key)
        }
        .width('100%')
      }

      Row() {
        Text('找不到电脑？手动输入 IP')
          .fontSize(12)
          .fontWeight(FontWeight.Medium)
          .fontColor('#2F7BFF')
        Blank()
        Text(this.manualOpen ? '收起 ▴' : '展开 ▾')
          .fontSize(12)
          .fontColor('#5E7696')
      }
      .width('100%')
      .padding({ top: 2, bottom: 2 })
      .onClick(() => {
        this.manualOpen = !this.manualOpen;
      })

      if (this.manualOpen) {
        Row({ space: 8 }) {
          TextInput({ placeholder: '电脑 IP:端口，如 192.168.3.39:53319', text: this.manualInput })
            .layoutWeight(1)
            .height(46)
            .fontSize(13)
            .fontColor('#0F2A4D')
            .placeholderColor('#9AAFC8')
            .backgroundColor('#F5F9FF')
            .borderRadius(14)
            .border({ width: 1, color: '#DCEBFF' })
            .padding({ left: 12, right: 12 })
            .onChange((value: string) => {
              this.manualInput = value;
            })
          Button('使用')
            .height(46)
            .fontSize(14)
            .fontWeight(FontWeight.Medium)
            .fontColor('#FFFFFF')
            .backgroundColor('#2F7BFF')
            .borderRadius(14)
            .onClick(() => {
              this.useManual();
            })
        }
        .width('100%')
      }

      Divider().color('#E6EFFB')

      Row({ space: 10 }) {
        Stack() {
          Image($r('app.media.ic_shield')).width(20).height(20)
        }
        .width(36)
        .height(36)
        .backgroundColor('#EAF4FF')
        .borderRadius(12)

        Column({ space: 2 }) {
          Text('电脑控制手机')
            .fontSize(13)
            .fontWeight(FontWeight.Medium)
            .fontColor('#0F2A4D')
            .width('100%')
          Text(AccessBridge.isReady() ? '已开启无障碍，可在电脑上点击与滑动' : '开启无障碍后，可在电脑上点击与滑动手机')
            .fontSize(11)
            .fontColor('#6B82A0')
            .width('100%')
            .lineHeight(16)
        }
        .alignItems(HorizontalAlign.Start)
        .layoutWeight(1)

        Text(AccessBridge.isReady() ? '已开启' : '去开启')
          .fontSize(12)
          .fontWeight(FontWeight.Medium)
          .fontColor(AccessBridge.isReady() ? '#137A43' : '#1F5FBF')
          .padding({ left: 10, right: 10, top: 6, bottom: 6 })
          .backgroundColor(AccessBridge.isReady() ? '#E7F8EF' : '#EAF4FF')
          .borderRadius(999)
      }
      .width('100%')
      .padding(11)
      .backgroundColor('#F7FBFF')
      .borderRadius(14)
      .onClick(() => {
        this.openAccessibilitySettings();
      })

      Text('配对后自动记住并免配对重连，断线自动重连，全程端到端加密。')
        .fontSize(11)
        .fontColor('#8FA4BE')
        .lineHeight(16)
        .width('100%')
        .textAlign(TextAlign.Center)
    }
    .width('100%')
    .padding(16)
    .backgroundColor('#F7FFFFFF')
    .borderRadius(26)
    .border({ width: 1, color: '#FFFFFF' })
    .shadow({ radius: 28, color: '#142F6BFF', offsetX: 0, offsetY: 10 })
    .alignItems(HorizontalAlign.Start)
  }

  @Builder
  SendHintCard() {
    Row({ space: 12 }) {
      Stack() {
        Image($r('app.media.ic_share')).width(22).height(22)
      }
      .width(42)
      .height(42)
      .backgroundColor('#EAF4FF')
      .borderRadius(14)

      Column({ space: 3 }) {
        Row({ space: 6 }) {
          Text('系统分享已接入')
            .fontSize(14)
            .fontWeight(FontWeight.Bold)
            .fontColor('#0F2A4D')
          Text('新')
            .fontSize(10)
            .fontWeight(FontWeight.Bold)
            .fontColor('#FFFFFF')
            .padding({ left: 6, right: 6, top: 2, bottom: 2 })
            .backgroundColor('#2F7BFF')
            .borderRadius(999)
        }
        .alignItems(VerticalAlign.Center)

        Text('在相册、文件管理或其他 App 点「分享」，选择「光埠快传」，就能把文件、图片、链接直接发到电脑。')
          .fontSize(11)
          .fontColor('#5E7696')
          .lineHeight(17)
          .width('100%')
      }
      .alignItems(HorizontalAlign.Start)
      .layoutWeight(1)
    }
    .width('100%')
    .padding(14)
    .backgroundColor('#E6FFFFFF')
    .borderRadius(22)
    .border({ width: 1, color: '#D6E8FF' })
    .shadow({ radius: 18, color: '#0F2F6BFF', offsetX: 0, offsetY: 6 })
  }

  @Builder
  LinkCard() {
    Column({ space: 12 }) {
      Row({ space: 10 }) {
        Stack() {
          Image($r('app.media.ic_link')).width(22).height(22)
        }
        .width(42)
        .height(42)
        .backgroundColor('#EAF4FF')
        .borderRadius(14)

        Column({ space: 2 }) {
          Text('链接互传')
            .fontSize(18)
            .fontWeight(FontWeight.Bold)
            .fontColor('#0F2A4D')
          Text('发送网页或 App 分享链接到电脑，也能接收电脑发来的链接')
            .fontSize(11)
            .fontColor('#6B82A0')
            .lineHeight(16)
            .width('100%')
        }
        .alignItems(HorizontalAlign.Start)
        .layoutWeight(1)
      }
      .width('100%')
      .alignItems(VerticalAlign.Center)

      TextInput({ placeholder: '粘贴网页或分享链接，例如 https://example.com', text: this.linkInput })
        .width('100%')
        .height(46)
        .fontSize(13)
        .fontColor('#0F2A4D')
        .placeholderColor('#9AAFC8')
        .backgroundColor('#F5F9FF')
        .borderRadius(14)
        .border({ width: 1, color: '#DCEBFF' })
        .padding({ left: 12, right: 12 })
        .onChange((value: string) => {
          this.linkInput = value;
        })

      Row({ space: 8 }) {
        Button('读取剪贴板')
          .layoutWeight(1)
          .height(44)
          .fontSize(13)
          .fontWeight(FontWeight.Medium)
          .fontColor('#1F5FBF')
          .backgroundColor('#EAF4FF')
          .borderRadius(13)
          .onClick(() => {
            this.pasteLinkFromClipboard();
          })
        Button('发送到电脑')
          .layoutWeight(1.25)
          .height(44)
          .fontSize(13)
          .fontWeight(FontWeight.Medium)
          .fontColor('#FFFFFF')
          .backgroundColor('#2F7BFF')
          .borderRadius(13)
          .onClick(() => {
            this.sendLinkToPc();
          })
      }
      .width('100%')

      if (this.linkItems.length === 0) {
        Text('还没有互传链接 · 连接电脑后发送，或在电脑端点「链接互传」发来')
          .fontSize(11)
          .fontColor('#8FA4BE')
          .lineHeight(17)
          .width('100%')
      } else {
        Column({ space: 8 }) {
          ForEach(this.linkItems, (it: LinkItem, idx: number) => {
            Column({ space: 8 }) {
              Row({ space: 6 }) {
                Text(it.incoming ? '收到' : '已发送')
                  .fontSize(10)
                  .fontWeight(FontWeight.Bold)
                  .fontColor(it.incoming ? '#137A43' : '#1F5FBF')
                  .padding({ left: 8, right: 8, top: 3, bottom: 3 })
                  .backgroundColor(it.incoming ? '#E7F8EF' : '#EAF4FF')
                  .borderRadius(999)
                Text(it.incoming ? `来自 ${it.from}` : '发往电脑')
                  .fontSize(11)
                  .fontColor('#6B82A0')
                  .maxLines(1)
                  .textOverflow({ overflow: TextOverflow.Ellipsis })
                  .layoutWeight(1)
                Text(it.time)
                  .fontSize(10)
                  .fontColor('#8FA4BE')
              }
              .width('100%')
              .alignItems(VerticalAlign.Center)

              if (it.title.length > 0 && it.title !== it.url) {
                Text(it.title)
                  .fontSize(14)
                  .fontWeight(FontWeight.Medium)
                  .fontColor('#0F2A4D')
                  .maxLines(1)
                  .textOverflow({ overflow: TextOverflow.Ellipsis })
                  .width('100%')
              }
              Text(it.url)
                .fontSize(11)
                .fontColor('#5E7696')
                .maxLines(2)
                .textOverflow({ overflow: TextOverflow.Ellipsis })
                .width('100%')
              Row({ space: 8 }) {
                Blank()
                Text('复制')
                  .fontSize(12)
                  .fontWeight(FontWeight.Medium)
                  .fontColor('#1F5FBF')
                  .padding({ left: 14, right: 14, top: 7, bottom: 7 })
                  .backgroundColor('#EAF4FF')
                  .borderRadius(999)
                  .onClick(() => {
                    this.copyLinkItem(it.url);
                  })
                Text('打开')
                  .fontSize(12)
                  .fontWeight(FontWeight.Medium)
                  .fontColor('#FFFFFF')
                  .padding({ left: 14, right: 14, top: 7, bottom: 7 })
                  .backgroundColor('#2F7BFF')
                  .borderRadius(999)
                  .onClick(() => {
                    this.openLinkItem(it.url);
                  })
              }
              .width('100%')
            }
            .width('100%')
            .padding(12)
            .backgroundColor('#F7FBFF')
            .borderRadius(16)
            .border({ width: 1, color: it.incoming ? '#CDEFE0' : '#DCEBFF' })
          }, (it: LinkItem, idx: number) => `${it.time}-${idx}-${it.url}`)
        }
        .width('100%')
      }
    }
    .width('100%')
    .padding(16)
    .backgroundColor('#F7FFFFFF')
    .borderRadius(26)
    .border({ width: 1, color: '#FFFFFF' })
    .shadow({ radius: 22, color: '#0F2F6BFF', offsetX: 0, offsetY: 8 })
    .alignItems(HorizontalAlign.Start)
  }

  @Builder
  LogCard() {
    Column() {
      Row() {
        Row({ space: 6 }) {
          Text('运行日志')
            .fontSize(12)
            .fontWeight(FontWeight.Medium)
            .fontColor('#3C5C85')
          Text(this.logExpanded ? '收起 ▴' : '展开 ▾')
            .fontSize(11)
            .fontColor('#7A90AD')
        }
        Blank()
        if (this.running) {
          Row({ space: 5 }) {
            Circle().width(6).height(6).backgroundColor('#22C55E')
            Text('前台保活 · 断线重连')
              .fontSize(10)
              .fontColor('#1F5FBF')
          }
          .alignItems(VerticalAlign.Center)
        }
      }
      .width('100%')
      .padding(14)
      .onClick(() => {
        this.logExpanded = !this.logExpanded;
      })

      if (this.logExpanded) {
        Text(this.logText.length > 0 ? this.logText : '日志会显示在这里')
          .width('100%')
          .padding({ left: 14, right: 14, bottom: 14 })
          .fontSize(11)
          .fontColor('#3C5C85')
          .lineHeight(17)
      }
    }
    .width('100%')
    .backgroundColor('#B8FFFFFF')
    .borderRadius(20)
    .border({ width: 1, color: '#E0EDFF' })
  }

  @Builder
  RecvAskOverlay() {
    Column() {
      Column({ space: 12 }) {
        Text(`电脑「${this.recvAskPc}」想发送文件`)
          .fontSize(19)
          .fontWeight(FontWeight.Bold)
          .fontColor('#0F2A4D')
          .width('100%')
        Text(`共 ${this.recvAskCount} 个文件${this.recvAskBytes > 0 ? ' · 总大小 ' + this.fmtBytes(this.recvAskBytes) : ''}`)
          .fontSize(14)
          .fontWeight(FontWeight.Medium)
          .fontColor('#1F5FBF')
          .width('100%')
        Text('端到端加密传输，接收后保存到应用接收目录。')
          .fontSize(12)
          .fontColor('#5E7696')
          .lineHeight(18)
          .width('100%')
        Row({ space: 10 }) {
          Button('忽略')
            .layoutWeight(1)
            .height(44)
            .fontSize(15)
            .fontWeight(FontWeight.Medium)
            .fontColor('#1F5FBF')
            .backgroundColor('#EAF4FF')
            .borderRadius(14)
            .onClick(() => {
              this.declineRecvAsk();
            })
          Button('接收')
            .layoutWeight(1)
            .height(44)
            .fontSize(15)
            .fontWeight(FontWeight.Medium)
            .fontColor('#FFFFFF')
            .backgroundColor('#2F7BFF')
            .borderRadius(14)
            .onClick(() => {
              this.acceptRecvAsk();
            })
        }
        .width('100%')
        .margin({ top: 4 })
      }
      .width('86%')
      .padding(20)
      .backgroundColor('#FFFFFF')
      .borderRadius(24)
      .border({ width: 1, color: '#D3E7FF' })
      .shadow({ radius: 30, color: '#260F2F6B', offsetX: 0, offsetY: 10 })
      .alignItems(HorizontalAlign.Start)
    }
    .width('100%')
    .height('100%')
    .justifyContent(FlexAlign.Center)
    .alignItems(HorizontalAlign.Center)
    .backgroundColor('#660B2A55')
  }

  @Builder
  PeerAskOverlay() {
    Column() {
      Column({ space: 12 }) {
        Text(`「${this.peerAskName}」想发送`)
          .fontSize(19)
          .fontWeight(FontWeight.Bold)
          .fontColor('#0F2A4D')
          .width('100%')
        Text(`附近${this.peerAskKind === 'tablet' ? '平板' : '手机'} · ${this.peerAskCount} 项内容${this.peerAskBytes > 0 ? ' · 总大小 ' + this.fmtBytes(this.peerAskBytes) : ''}`)
          .fontSize(14)
          .fontWeight(FontWeight.Medium)
          .fontColor('#1F5FBF')
          .width('100%')
        Text(this.peerAskSummary)
          .fontSize(13)
          .fontColor('#3C5C85')
          .lineHeight(20)
          .width('100%')
        if (this.peerAskSas.length > 0) {
          Text(`端到端加密 · 校验码 ${this.peerAskSas}（两台设备一致）`)
            .fontSize(12)
            .fontWeight(FontWeight.Medium)
            .fontColor('#1F5FBF')
            .width('100%')
        }
        Text('接收后保存到应用接收目录，全程端到端加密。')
          .fontSize(12)
          .fontColor('#5E7696')
          .lineHeight(18)
          .width('100%')
        Row({ space: 10 }) {
          Button('忽略')
            .layoutWeight(1)
            .height(44)
            .fontSize(15)
            .fontWeight(FontWeight.Medium)
            .fontColor('#1F5FBF')
            .backgroundColor('#EAF4FF')
            .borderRadius(14)
            .onClick(() => {
              this.declinePeerAsk();
            })
          Button('接收')
            .layoutWeight(1)
            .height(44)
            .fontSize(15)
            .fontWeight(FontWeight.Medium)
            .fontColor('#FFFFFF')
            .backgroundColor('#2F7BFF')
            .borderRadius(14)
            .onClick(() => {
              this.acceptPeerAsk();
            })
        }
        .width('100%')
        .margin({ top: 4 })
      }
      .width('86%')
      .padding(20)
      .backgroundColor('#FFFFFF')
      .borderRadius(24)
      .border({ width: 1, color: '#D3E7FF' })
      .shadow({ radius: 30, color: '#260F2F6B', offsetX: 0, offsetY: 10 })
      .alignItems(HorizontalAlign.Start)
    }
    .width('100%')
    .height('100%')
    .justifyContent(FlexAlign.Center)
    .alignItems(HorizontalAlign.Center)
    .backgroundColor('#660B2A55')
  }

  @Builder
  RecvProgressOverlay() {
    Column() {
      Column({ space: 10 }) {
        Text(this.recvTitleText)
          .fontSize(19)
          .fontWeight(FontWeight.Bold)
          .fontColor('#0F2A4D')
          .width('100%')
        Text(this.recvSubText)
          .fontSize(13)
          .fontColor('#4B6587')
          .lineHeight(19)
          .width('100%')
        Progress({ value: this.recvPct, total: 100, type: ProgressType.Linear })
          .width('100%')
          .height(8)
          .color(this.recvPanelError.length > 0 ? '#E05656' : (this.recvPanelDone ? '#12B76A' : '#2F7BFF'))
          .backgroundColor('#DCEBFF')
          .margin({ top: 4, bottom: 2 })
        if (this.recvPanelDone || this.recvPanelError.length > 0) {
          Text(this.recvAvgText)
            .fontSize(12)
            .fontColor('#6B82A0')
            .lineHeight(18)
            .width('100%')
        } else {
          Row() {
            Text(this.recvSpeedText)
              .fontSize(13)
              .fontWeight(FontWeight.Medium)
              .fontColor('#1F5FBF')
            Text(this.recvEtaText)
              .fontSize(13)
              .fontWeight(FontWeight.Medium)
              .fontColor('#1F5FBF')
          }
          .width('100%')
          .justifyContent(FlexAlign.SpaceBetween)
        }
        Button(this.recvPanelDone ? '完成' : (this.recvPanelError.length > 0 ? '关闭' : '后台接收'))
          .width('100%')
          .height(44)
          .fontSize(15)
          .fontWeight(FontWeight.Medium)
          .fontColor(this.recvPanelDone || this.recvPanelError.length > 0 ? '#FFFFFF' : '#1F5FBF')
          .backgroundColor(this.recvPanelDone || this.recvPanelError.length > 0 ? '#2F7BFF' : '#EAF4FF')
          .borderRadius(14)
          .margin({ top: 6 })
          .onClick(() => {
            this.recvPanelOpen = false;
          })
      }
      .width('86%')
      .padding(20)
      .backgroundColor('#FFFFFF')
      .borderRadius(24)
      .border({ width: 1, color: '#D3E7FF' })
      .shadow({ radius: 30, color: '#260F2F6B', offsetX: 0, offsetY: 10 })
      .alignItems(HorizontalAlign.Start)
    }
    .width('100%')
    .height('100%')
    .justifyContent(FlexAlign.Center)
    .alignItems(HorizontalAlign.Center)
    .backgroundColor('#520B2A55')
  }

  build() {
    Stack() {
      Column()
        .width('100%')
        .height('100%')
        .linearGradient({
          angle: 180,
          colors: [['#E1F3FF', 0.0], ['#F3FAFF', 0.45], ['#FFFFFF', 1.0]]
        })

      Scroll() {
        Column({ space: 14 }) {
          this.HeaderBar()
          if (this.renameOpen) {
            this.RenameCard()
          }
          this.TabBar()
          if (this.activeTab === 'send') {
            this.SendPage()
          } else if (this.activeTab === 'receive') {
            this.ReceivePage()
          } else {
            this.CollabPage()
          }
        }
        .width('100%')
        .padding({ left: 16, right: 16, top: 16, bottom: 34 })
      }
      .width('100%')
      .height('100%')
      .scrollBar(BarState.Off)
      .edgeEffect(EdgeEffect.Spring)

      if (this.recvAskOpen) {
        this.RecvAskOverlay()
      }
      if (this.peerAskOpen) {
        this.PeerAskOverlay()
      }
      if (this.recvPanelOpen) {
        this.RecvProgressOverlay()
      }
    }
    .width('100%')
    .height('100%')
  }
}
