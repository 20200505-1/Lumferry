import { AccessibilityExtensionContext, GesturePath, GesturePoint } from '@kit.AccessibilityKit';

/**
 * UIAbility（协同页面）与 AccessibilityExtensionAbility（电脑控制）之间的桥。
 * 无障碍扩展与主界面默认同进程，直接共享静态上下文；未开启无障碍时 context 为空。
 */
export class AccessBridge {
  static context: AccessibilityExtensionContext | null = null;

  static isReady(): boolean {
    return AccessBridge.context !== null;
  }

  static injectPath(points: number[][], duration: number): void {
    const ctx = AccessBridge.context;
    if (ctx === null || points.length === 0) {
      return;
    }
    try {
      const path: GesturePath = new GesturePath(Math.max(20, Math.round(duration)));
      for (let i = 0; i < points.length; i++) {
        const p = points[i];
        path.points.push(new GesturePoint(p[0], p[1]));
      }
      ctx.injectGesture(path).catch((err: Object) => {
        console.error('Lumferry injectGesture failed: ' + JSON.stringify(err));
      });
    } catch (e) {
      console.error('Lumferry injectGesture error: ' + JSON.stringify(e));
    }
  }

  static injectTap(x: number, y: number): void {
    AccessBridge.injectPath([[x, y], [x + 0.5, y + 0.5]], 60);
  }

  static injectSwipe(x1: number, y1: number, x2: number, y2: number, duration: number): void {
    const pts: number[][] = [];
    const steps = 8;
    for (let i = 0; i <= steps; i++) {
      const r = i / steps;
      pts.push([x1 + (x2 - x1) * r, y1 + (y2 - y1) * r]);
    }
    AccessBridge.injectPath(pts, duration);
  }
}