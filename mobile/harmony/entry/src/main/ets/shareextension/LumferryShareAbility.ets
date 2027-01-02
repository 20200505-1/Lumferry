// 光埠快传 · 官方 Share Kit 分享详情页（ShareExtensionAbility）。
// 系统分享面板点选「光埠快传」后不进入主界面，而是由系统把本 Ability 的分享详情页
// 嵌入分享面板：官方 onSessionCreate 注入 UIExtensionContentSession，
// systemShare.getSharedData(want) 解析图片/视频/文档/链接/文本，页面内选择已配对电脑
// 一键端到端加密发送。
import { ShareExtensionAbility, UIExtensionContentSession, Want } from '@kit.AbilityKit';
import { BusinessError } from '@kit.BasicServicesKit';
import { hilog } from '@kit.PerformanceAnalysisKit';
import { systemShare } from '@kit.ShareKit';
import { ShareHost, ShareInbox } from '../common/ShareInbox';
import { DeviceProfile } from '../common/DeviceProfile';

const TAG: string = 'LumferryShare';
const DOMAIN: number = 0x0001;

export default class LumferryShareAbility extends ShareExtensionAbility {
  onSessionCreate(want: Want, session: UIExtensionContentSession): void {
    hilog.info(DOMAIN, TAG, 'LumferryShareAbility onSessionCreate');
    try {
      DeviceProfile.init(this.context);
    } catch (e) {
    }
    ShareInbox.reset();
    ShareInbox.onPush = null;
    ShareHost.session = session;
    // 先加载官方分享详情页（展示读取中状态），再异步解析 Want 中的分享数据。
    session.loadContent('pages/ShareTarget');
    systemShare.getSharedData(want).then((data: systemShare.SharedData) => {
      const items = ShareInbox.fromRecords(data.getRecords());
      hilog.info(DOMAIN, TAG, 'shared records parsed: %{public}d', items.length);
      ShareInbox.finishLoad(items, '');
    }).catch((err: BusinessError) => {
      hilog.error(DOMAIN, TAG, 'getSharedData failed: %{public}d %{public}s', err.code, err.message);
      ShareInbox.finishLoad([], '没有读取到可分享的内容，请返回重试');
    });
  }

  onSessionDestroy(session: UIExtensionContentSession): void {
    hilog.info(DOMAIN, TAG, 'LumferryShareAbility onSessionDestroy');
    if (ShareHost.session === session) {
      ShareHost.session = null;
    }
    ShareInbox.onPush = null;
  }
}
