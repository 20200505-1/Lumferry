// 系统分享面板（Share Kit 分享详情页）→ 光埠快传分享页面的轻量数据中转。
// LumferryShareAbility（ShareExtensionAbility）在 onSessionCreate 中读取
// systemShare.getSharedData(want) 的分享记录后写入这里，pages/ShareTarget 消费后
// 通过 /ws/transfer 端到端加密直传电脑。
import { UIExtensionContentSession } from '@kit.AbilityKit';
import { systemShare } from '@kit.ShareKit';

export interface SharedPayload {
  id: number;
  kind: string; // file | link | text
  uri: string;
  name: string;
  utd: string;
  content: string;
  size: number;
}

export class ShareInbox {
  private static seq: number = 0;
  static pending: SharedPayload[] = [];
  static onPush: (() => void) | null = null;
  static ready: boolean = false;
  static errorText: string = '';

  static nextId(): number {
    ShareInbox.seq++;
    return ShareInbox.seq;
  }

  static reset(): void {
    ShareInbox.pending = [];
    ShareInbox.ready = false;
    ShareInbox.errorText = '';
  }

  // ShareExtensionAbility 解析完官方 SharedData 后通知页面（无论成功或失败）。
  static finishLoad(items: SharedPayload[], errorText: string): void {
    ShareInbox.pending = items;
    ShareInbox.errorText = errorText;
    ShareInbox.ready = true;
    const cb = ShareInbox.onPush;
    if (cb !== null) {
      cb();
    }
  }

  static push(items: SharedPayload[]): void {
    for (let i = 0; i < items.length; i++) {
      ShareInbox.pending.push(items[i]);
    }
    const cb = ShareInbox.onPush;
    if (cb !== null) {
      cb();
    }
  }

  static drain(): SharedPayload[] {
    const out: SharedPayload[] = ShareInbox.pending;
    ShareInbox.pending = [];
    return out;
  }

  static hasPending(): boolean {
    return ShareInbox.pending.length > 0;
  }

  // 官方 Share Kit 的 SharedData.getRecords() 结果 → 页面展示用的分享条目。
  static fromRecords(records: Array<systemShare.SharedRecord>): SharedPayload[] {
    const items: SharedPayload[] = [];
    for (let i = 0; i < records.length; i++) {
      const r = records[i];
      const utd: string = r.utd ? r.utd : '';
      const title: string = r.title ? r.title : '';
      const content: string = r.content ? r.content : '';
      const uri: string = r.uri ? r.uri : '';
      if (uri.length > 0) {
        items.push({
          id: ShareInbox.nextId(),
          kind: 'file',
          uri: uri,
          name: title.length > 0 ? title : ShareInbox.nameFromUri(uri),
          utd: utd,
          content: '',
          size: 0
        });
      } else if (content.length > 0) {
        const isLink = ShareInbox.looksLikeUrl(content);
        items.push({
          id: ShareInbox.nextId(),
          kind: isLink ? 'link' : 'text',
          uri: '',
          name: title.length > 0 ? title : (isLink ? '分享的链接' : '分享的文字'),
          utd: utd,
          content: content,
          size: 0
        });
      }
    }
    return items;
  }

  static nameFromUri(uri: string): string {
    let s = uri;
    const q = s.indexOf('?');
    if (q >= 0) {
      s = s.substring(0, q);
    }
    const slash = s.lastIndexOf('/');
    if (slash >= 0 && slash + 1 < s.length) {
      s = s.substring(slash + 1);
    }
    try {
      s = decodeURIComponent(s);
    } catch (e) {
    }
    return s.length > 0 ? s : '分享的文件';
  }

  static looksLikeUrl(text: string): boolean {
    const s = text.trim().toLowerCase();
    return s.indexOf('http://') >= 0 || s.indexOf('https://') >= 0;
  }

  static kindLabel(it: SharedPayload): string {
    if (it.kind === 'file') {
      const u = it.utd.toLowerCase();
      if (u.indexOf('image') >= 0 || u.indexOf('jpeg') >= 0 || u.indexOf('png') >= 0) {
        return '图片';
      }
      if (u.indexOf('video') >= 0) {
        return '视频';
      }
      if (u.indexOf('audio') >= 0) {
        return '音频';
      }
      return '文件';
    }
    if (it.kind === 'link') {
      return '链接';
    }
    return '文字';
  }
}

// ShareExtensionAbility 官方提供的 UIExtensionContentSession 句柄：
// 分享详情页（pages/ShareTarget）完成发送或点击关闭时调用官方 terminateSelf 收起面板。
export class ShareHost {
  static session: UIExtensionContentSession | null = null;

  static close(): void {
    const s = ShareHost.session;
    ShareHost.session = null;
    if (s !== null) {
      try {
        s.terminateSelf().catch(() => {
        });
      } catch (e) {
      }
    }
  }
}
