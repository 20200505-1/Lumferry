// 光埠快传 · 系统分享面板内的「分享详情页」（由官方 ShareExtensionAbility 加载）。
// 相册 / 文件管理 / 浏览器等 App 分享时选中「光埠快传」后，在分享面板内直接选择已配对电脑，
// 一键通过 /ws/transfer 端到端加密发送文件、链接或文字，完成后调用官方 session.terminateSelf 收起。
import { common, Want } from '@kit.AbilityKit';
import { BusinessError } from '@kit.BasicServicesKit';
import { preferences } from '@kit.ArkData';
import { ShareHost, ShareInbox, SharedPayload } from '../common/ShareInbox';
import { ShareSender } from '../common/ShareSender';

interface PairedDevice {
  name: string;
  host: string;
  port: number;
}

const DEFAULT_PORT: number = 53319;

@Entry
@Component
struct ShareTarget {
  @State inboxReady: boolean = false;
  @State loadError: string = '';
  @State shareItems: SharedPayload[] = [];
  @State pairedDevices: PairedDevice[] = [];
  @State shareTarget: string = '';
  @State shareSending: boolean = false;
  @State shareDone: boolean = false;
  @State shareError: boolean = false;
  @State shareProgress: number = 0;
  @State shareMessage: string = '';

  private sender: ShareSender | null = null;
  private closeTimer: number = -1;
  private destroyed: boolean = false;
  private pairPref: preferences.Preferences | null = null;

  aboutToAppear(): void {
    this.loadPairedDevices();
    ShareInbox.onPush = () => {
      this.pullSharedItems();
    };
    this.pullSharedItems();
  }

  aboutToDisappear(): void {
    this.destroyed = true;
    if (ShareInbox.onPush !== null) {
      ShareInbox.onPush = null;
    }
    if (this.closeTimer >= 0) {
      clearTimeout(this.closeTimer);
      this.closeTimer = -1;
    }
    if (this.sender !== null) {
      this.sender.close();
      this.sender = null;
    }
  }

  private pullSharedItems(): void {
    if (!ShareInbox.ready) {
      return;
    }
    const items = ShareInbox.drain();
    this.inboxReady = true;
    this.loadError = ShareInbox.errorText;
    if (items.length > 0) {
      this.shareItems = items;
      this.shareDone = false;
      this.shareError = false;
      this.shareProgress = 0;
      this.shareMessage = '';
      this.loadPairedDevices();
      if (this.pairedDevices.length > 0 && !this.hasTarget()) {
        const first = this.pairedDevices[0];
        this.shareTarget = `${first.host}:${first.port}`;
      }
    }
  }

  private hasTarget(): boolean {
    for (let i = 0; i < this.pairedDevices.length; i++) {
      const p = this.pairedDevices[i];
      if (`${p.host}:${p.port}` === this.shareTarget) {
        return true;
      }
    }
    return false;
  }

  private targetDevice(): PairedDevice | null {
    for (let i = 0; i < this.pairedDevices.length; i++) {
      const p = this.pairedDevices[i];
      if (`${p.host}:${p.port}` === this.shareTarget) {
        return p;
      }
    }
    return null;
  }

  private getPairPref(): preferences.Preferences | null {
    if (this.pairPref !== null) {
      return this.pairPref;
    }
    try {
      const ctx = getContext(this) as common.UIExtensionContext;
      this.pairPref = preferences.getPreferencesSync(ctx, { name: 'lumferry_pair' });
    } catch (e) {
      this.pairPref = null;
    }
    return this.pairPref;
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

  private closeSelf(): void {
    if (this.closeTimer >= 0) {
      clearTimeout(this.closeTimer);
      this.closeTimer = -1;
    }
    if (this.sender !== null) {
      this.sender.close();
      this.sender = null;
    }
    ShareHost.close();
  }

  private openMainApp(): void {
    try {
      const ctx = getContext(this) as common.UIExtensionContext;
      const want: Want = {
        bundleName: 'com.lumferry.harmony',
        abilityName: 'EntryAbility'
      };
      ctx.startAbility(want).then(() => {
        ShareHost.close();
      }).catch((err: BusinessError) => {
        this.shareError = true;
        this.shareMessage = '无法打开光埠快传：' + (err.message !== undefined && err.message.length > 0 ? err.message : '请手动打开应用');
      });
    } catch (e) {
      this.shareError = true;
      this.shareMessage = '无法打开光埠快传，请手动打开应用完成配对';
    }
  }

  private async sendSharedItems(): Promise<void> {
    if (this.shareSending) {
      return;
    }
    if (this.shareDone) {
      this.closeSelf();
      return;
    }
    if (this.shareItems.length === 0) {
      return;
    }
    const target = this.targetDevice();
    if (target === null) {
      this.shareError = true;
      this.shareMessage = '请先选择一台已配对的电脑';
      return;
    }
    const token = this.readPairToken(target.host, target.port);
    if (token.length === 0) {
      this.shareError = true;
      this.shareMessage = '这台电脑的配对信息已失效，请打开光埠快传重新配对';
      return;
    }
    this.shareSending = true;
    this.shareDone = false;
    this.shareError = false;
    this.shareProgress = 0;
    this.shareMessage = `正在连接「${target.name}」…`;
    const sender = new ShareSender(target.host, target.port, target.name, token);
    this.sender = sender;
    try {
      await sender.sendAll(this.shareItems, (pct: number, msg: string) => {
        if (this.destroyed) {
          return;
        }
        this.shareProgress = pct;
        this.shareMessage = msg;
      });
      if (this.destroyed) {
        return;
      }
      this.sender = null;
      this.shareSending = false;
      this.shareDone = true;
      this.shareError = false;
      this.shareProgress = 100;
      this.shareMessage = `已发送到「${target.name}」`;
      this.closeTimer = setTimeout(() => {
        this.closeTimer = -1;
        if (this.shareDone) {
          ShareHost.close();
        }
      }, 1600);
    } catch (e) {
      if (this.destroyed) {
        return;
      }
      this.sender = null;
      this.shareSending = false;
      this.shareDone = false;
      this.shareError = true;
      const err = e as Error;
      const msg = (err !== undefined && err !== null && err.message !== undefined && err.message.length > 0)
        ? err.message : '发送失败，请确认电脑端光埠快传正在运行后重试';
      this.shareMessage = msg;
    }
  }

  @Builder
  AppIconBadge() {
    Stack() {
      Image($r('app.media.icon'))
        .width(42)
        .height(42)
        .borderRadius(13)
    }
    .shadow({ radius: 12, color: '#332F7BFF', offsetX: 0, offsetY: 4 })
  }

  @Builder
  HeaderBar() {
    Row({ space: 11 }) {
      this.AppIconBadge()
      Column({ space: 2 }) {
        Text('光埠快传')
          .fontSize(17)
          .fontWeight(FontWeight.Bold)
          .fontColor('#0F2A4D')
          .width('100%')
        Text(this.shareDone ? '发送完成 · 端到端加密' : '分享到电脑 · 端到端加密')
          .fontSize(11)
          .fontColor('#5E7696')
          .width('100%')
      }
      .alignItems(HorizontalAlign.Start)
      .layoutWeight(1)

      Text(this.shareSending ? '发送中' : '关闭')
        .fontSize(12)
        .fontWeight(FontWeight.Medium)
        .fontColor(this.shareSending ? '#8FA6C4' : '#1F5FBF')
        .padding({ left: 14, right: 14, top: 8, bottom: 8 })
        .backgroundColor('#EAF4FF')
        .borderRadius(999)
        .onClick(() => {
          if (!this.shareSending) {
            this.closeSelf();
          }
        })
    }
    .width('100%')
    .alignItems(VerticalAlign.Center)
  }

  @Builder
  LoadingCard() {
    Column({ space: 12 }) {
      LoadingProgress()
        .width(30)
        .height(30)
        .color('#2F7BFF')
      Text('正在读取分享内容…')
        .fontSize(13)
        .fontColor('#5E7696')
    }
    .width('100%')
    .padding({ top: 28, bottom: 28 })
    .backgroundColor('#F7FFFFFF')
    .borderRadius(22)
    .border({ width: 1, color: '#BFD9FF' })
    .alignItems(HorizontalAlign.Center)
  }

  @Builder
  EmptyCard() {
    Column({ space: 10 }) {
      Stack() {
        Image($r('app.media.ic_share')).width(26).height(26)
      }
      .width(52)
      .height(52)
      .backgroundColor('#EAF4FF')
      .borderRadius(18)

      Text(this.loadError.length > 0 ? '未能读取分享内容' : '没有可分享的内容')
        .fontSize(15)
        .fontWeight(FontWeight.Bold)
        .fontColor('#0F2A4D')
      Text(this.loadError.length > 0 ? this.loadError : '请返回刚才的 App，重新选择内容后分享到「光埠快传」')
        .fontSize(12)
        .lineHeight(18)
        .fontColor('#5E7696')
        .textAlign(TextAlign.Center)
        .width('100%')
      Button('返回')
        .height(42)
        .fontSize(14)
        .fontWeight(FontWeight.Medium)
        .fontColor('#FFFFFF')
        .backgroundColor('#2F7BFF')
        .borderRadius(14)
        .padding({ left: 28, right: 28 })
        .onClick(() => {
          this.closeSelf();
        })
    }
    .width('100%')
    .padding({ left: 18, right: 18, top: 22, bottom: 20 })
    .backgroundColor('#F7FFFFFF')
    .borderRadius(22)
    .border({ width: 1, color: '#BFD9FF' })
    .alignItems(HorizontalAlign.Center)
  }

  @Builder
  ItemCard(it: SharedPayload) {
    Row({ space: 10 }) {
      Stack() {
        Text(ShareInbox.kindLabel(it))
          .fontSize(11)
          .fontWeight(FontWeight.Bold)
          .fontColor('#1F5FBF')
      }
      .width(42)
      .height(42)
      .backgroundColor('#EAF4FF')
      .borderRadius(13)

      Column({ space: 3 }) {
        Text(it.name.length > 0 ? it.name : ShareInbox.kindLabel(it))
          .fontSize(14)
          .fontWeight(FontWeight.Medium)
          .fontColor('#0F2A4D')
          .maxLines(1)
          .textOverflow({ overflow: TextOverflow.Ellipsis })
          .width('100%')
        Text(it.kind === 'file' ? '将加密保存到电脑的接收目录' : it.content)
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
    .borderRadius(15)
    .border({ width: 1, color: '#DCEBFF' })
  }

  @Builder
  ItemsCard() {
    Column({ space: 8 }) {
      Row({ space: 6 }) {
        Text('分享内容')
          .fontSize(12)
          .fontWeight(FontWeight.Bold)
          .fontColor('#1F4C85')
        Text(`${this.shareItems.length} 项`)
          .fontSize(11)
          .fontColor('#6B82A0')
          .padding({ left: 8, right: 8, top: 2, bottom: 2 })
          .backgroundColor('#EAF4FF')
          .borderRadius(999)
      }
      .width('100%')
      .alignItems(VerticalAlign.Center)

      ForEach(this.shareItems, (it: SharedPayload) => {
        this.ItemCard(it)
      }, (it: SharedPayload) => `${it.id}`)
    }
    .width('100%')
    .padding(12)
    .backgroundColor('#F7FFFFFF')
    .borderRadius(22)
    .border({ width: 1, color: '#BFD9FF' })
    .alignItems(HorizontalAlign.Start)
  }

  @Builder
  NoPairCard() {
    Column({ space: 10 }) {
      Row({ space: 11 }) {
        Stack() {
          Image($r('app.media.ic_shield')).width(22).height(22)
        }
        .width(44)
        .height(44)
        .backgroundColor('#EAF4FF')
        .borderRadius(15)

        Column({ space: 2 }) {
          Text('还没有配对电脑')
            .fontSize(15)
            .fontWeight(FontWeight.Bold)
            .fontColor('#0F2A4D')
            .width('100%')
          Text('首次使用只需配对一次，之后分享免配对码直连')
            .fontSize(11)
            .fontColor('#6B82A0')
            .width('100%')
        }
        .alignItems(HorizontalAlign.Start)
        .layoutWeight(1)
      }
      .width('100%')
      .alignItems(VerticalAlign.Center)

      Text('打开光埠快传 App，在首页把电脑圆球拖入本机并输入 6 位配对码；完成后回到任意 App 分享，选择「光埠快传」即可一键发送到电脑。')
        .fontSize(12)
        .lineHeight(18)
        .fontColor('#5E7696')
        .width('100%')

      Button('打开光埠快传 · 配对电脑')
        .width('100%')
        .height(46)
        .fontSize(14)
        .fontWeight(FontWeight.Medium)
        .fontColor('#FFFFFF')
        .backgroundColor('#2F7BFF')
        .borderRadius(15)
        .onClick(() => {
          this.openMainApp();
        })
    }
    .width('100%')
    .padding(14)
    .backgroundColor('#F7FFFFFF')
    .borderRadius(22)
    .border({ width: 1, color: '#BFD9FF' })
    .alignItems(HorizontalAlign.Start)
  }

  @Builder
  TargetSection() {
    Column({ space: 8 }) {
      Row({ space: 6 }) {
        Text('发送到')
          .fontSize(12)
          .fontWeight(FontWeight.Bold)
          .fontColor('#1F4C85')
        Text('已配对电脑')
          .fontSize(11)
          .fontColor('#6B82A0')
      }
      .width('100%')
      .alignItems(VerticalAlign.Center)

      Scroll() {
        Row({ space: 8 }) {
          ForEach(this.pairedDevices, (p: PairedDevice) => {
            Row({ space: 7 }) {
              Stack() {
                Image($r('app.media.ic_device'))
                  .width(15)
                  .height(15)
                  .fillColor(this.shareTarget === `${p.host}:${p.port}` ? '#FFFFFF' : '#2F7BFF')
              }
              .width(26)
              .height(26)
              .backgroundColor(this.shareTarget === `${p.host}:${p.port}` ? '#4F94FF' : '#EAF4FF')
              .borderRadius(9)

              Column({ space: 1 }) {
                Text(p.name)
                  .fontSize(13)
                  .fontWeight(FontWeight.Medium)
                  .fontColor(this.shareTarget === `${p.host}:${p.port}` ? '#FFFFFF' : '#1F4C85')
                  .maxLines(1)
                Text(this.shareTarget === `${p.host}:${p.port}` ? '已选择 · 点击发送' : '点击选择')
                  .fontSize(9)
                  .fontColor(this.shareTarget === `${p.host}:${p.port}` ? '#DCEBFF' : '#7C93B0')
                  .maxLines(1)
              }
              .alignItems(HorizontalAlign.Start)
            }
            .padding({ left: 7, right: 13, top: 7, bottom: 7 })
            .backgroundColor(this.shareTarget === `${p.host}:${p.port}` ? '#2F7BFF' : '#F2F8FF')
            .borderRadius(16)
            .border({
              width: 1,
              color: this.shareTarget === `${p.host}:${p.port}` ? '#2F7BFF' : '#BFD9FF'
            })
            .onClick(() => {
              if (!this.shareSending) {
                this.shareTarget = `${p.host}:${p.port}`;
                this.shareError = false;
                this.shareMessage = '';
              }
            })
          }, (p: PairedDevice) => `${p.host}:${p.port}`)
        }
      }
      .scrollable(ScrollDirection.Horizontal)
      .scrollBar(BarState.Off)
      .width('100%')
    }
    .width('100%')
    .alignItems(HorizontalAlign.Start)
  }

  @Builder
  StatusCard() {
    if (this.shareSending) {
      Column({ space: 7 }) {
        Row({ space: 8 }) {
          Text(this.shareMessage)
            .fontSize(12)
            .fontColor('#1F5FBF')
            .maxLines(1)
            .textOverflow({ overflow: TextOverflow.Ellipsis })
            .layoutWeight(1)
          Text(`${Math.round(this.shareProgress)}%`)
            .fontSize(12)
            .fontWeight(FontWeight.Bold)
            .fontColor('#2F7BFF')
        }
        .width('100%')
        .alignItems(VerticalAlign.Center)

        Progress({ value: this.shareProgress, total: 100, type: ProgressType.Linear })
          .width('100%')
          .height(6)
          .color('#2F7BFF')
          .backgroundColor('#DCEBFF')
      }
      .width('100%')
      .padding(12)
      .backgroundColor('#F2F8FF')
      .borderRadius(16)
      .border({ width: 1, color: '#CFE3FF' })
    } else if (this.shareDone) {
      Row({ space: 11 }) {
        Stack() {
          Text('✓')
            .fontSize(18)
            .fontWeight(FontWeight.Bold)
            .fontColor('#FFFFFF')
        }
        .width(38)
        .height(38)
        .backgroundColor('#12B76A')
        .borderRadius(19)

        Column({ space: 2 }) {
          Text(this.shareMessage)
            .fontSize(14)
            .fontWeight(FontWeight.Bold)
            .fontColor('#0B6B3F')
            .width('100%')
          Text('已保存到电脑接收目录 · 端到端加密传输')
            .fontSize(11)
            .fontColor('#3E8E68')
            .width('100%')
        }
        .alignItems(HorizontalAlign.Start)
        .layoutWeight(1)
      }
      .width('100%')
      .padding(12)
      .backgroundColor('#ECFDF3')
      .borderRadius(16)
      .border({ width: 1, color: '#A6E3C2' })
      .alignItems(VerticalAlign.Center)
    } else if (this.shareMessage.length > 0) {
      Row({ space: 8 }) {
        Text(this.shareError ? '!' : 'i')
          .fontSize(12)
          .fontWeight(FontWeight.Bold)
          .fontColor(this.shareError ? '#B42318' : '#1F5FBF')
          .width(20)
          .height(20)
          .textAlign(TextAlign.Center)
          .backgroundColor(this.shareError ? '#FEE4E2' : '#DCEBFF')
          .borderRadius(10)
        Text(this.shareMessage)
          .fontSize(12)
          .lineHeight(17)
          .fontColor(this.shareError ? '#B42318' : '#1F5FBF')
          .layoutWeight(1)
      }
      .width('100%')
      .padding(11)
      .backgroundColor(this.shareError ? '#FEF3F2' : '#F2F8FF')
      .borderRadius(16)
      .border({ width: 1, color: this.shareError ? '#F7C6C2' : '#CFE3FF' })
      .alignItems(VerticalAlign.Center)
    }
  }

  @Builder
  SendButton() {
    Button(this.shareDone ? '完成' : (this.shareSending ? '正在加密发送…' : '端到端加密发送'))
      .width('100%')
      .height(50)
      .fontSize(15)
      .fontWeight(FontWeight.Medium)
      .fontColor('#FFFFFF')
      .backgroundColor(this.shareSending ? '#8FB8FF' : (this.shareDone ? '#12B76A' : '#2F7BFF'))
      .borderRadius(16)
      .enabled(!this.shareSending)
      .onClick(() => {
        this.sendSharedItems();
      })
  }

  @Builder
  FooterNote() {
    Row({ space: 6 }) {
      Image($r('app.media.ic_shield'))
        .width(13)
        .height(13)
      Text('不经过云端 · 仅已配对电脑可接收 · 端到端加密')
        .fontSize(10)
        .fontColor('#7C93B0')
    }
    .width('100%')
    .justifyContent(FlexAlign.Center)
    .alignItems(VerticalAlign.Center)
  }

  build() {
    Stack() {
      Column()
        .width('100%')
        .height('100%')
        .linearGradient({
          angle: 165,
          colors: [['#EAF4FF', 0.0], ['#F7FBFF', 0.55], ['#FFFFFF', 1.0]]
        })

      Scroll() {
        Column({ space: 12 }) {
          this.HeaderBar()

          if (!this.inboxReady) {
            this.LoadingCard()
          } else if (this.shareItems.length === 0) {
            this.EmptyCard()
          } else {
            this.ItemsCard()

            if (this.pairedDevices.length === 0) {
              this.NoPairCard()
            } else {
              Column({ space: 12 }) {
                this.TargetSection()
                this.StatusCard()
                this.SendButton()
                this.FooterNote()
              }
              .width('100%')
              .padding(12)
              .backgroundColor('#F7FFFFFF')
              .borderRadius(22)
              .border({ width: 1, color: '#BFD9FF' })
              .shadow({ radius: 20, color: '#222F7BFF', offsetX: 0, offsetY: 8 })
              .alignItems(HorizontalAlign.Start)
            }
          }
        }
        .width('100%')
        .padding({ left: 16, right: 16, top: 14, bottom: 18 })
        .constraintSize({ minHeight: '100%' })
      }
      .scrollBar(BarState.Off)
      .width('100%')
      .height('100%')
    }
    .width('100%')
    .height('100%')
  }
}
