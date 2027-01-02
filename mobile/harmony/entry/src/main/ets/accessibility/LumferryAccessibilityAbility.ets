import { AccessibilityEvent, AccessibilityExtensionAbility } from '@kit.AccessibilityKit';
import { AccessBridge } from '../common/AccessBridge';

/**
 * 光埠快传的无障碍扩展：把电脑端注入的手势交给系统执行。
 * 用户在「设置 → 辅助功能 → 无障碍」中开启本服务后，电脑即可点击/滑动/返回/主页/多任务。
 */
export default class LumferryAccessibilityAbility extends AccessibilityExtensionAbility {
  onConnect(): void {
    AccessBridge.context = this.context;
    console.info('Lumferry accessibility connected');
  }

  onDisconnect(): void {
    AccessBridge.context = null;
    console.info('Lumferry accessibility disconnected');
  }

  onAccessibilityEvent(event: AccessibilityEvent): void {
  }
}