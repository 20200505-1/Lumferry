import { common } from '@kit.AbilityKit';
import { deviceInfo } from '@kit.BasicServicesKit';
import { preferences } from '@kit.ArkData';

/**
 * 本机名称偏好：首页「本机：xxx · 点击改名」胶囊修改后持久化到 lumferry_device，
 * 协同 hello、局域网 Presence 广播、系统分享发送器统一读取这里。
 */
export class DeviceProfile {
  static readonly MAX_NAME_LEN: number = 24;
  private static readonly STORE: string = 'lumferry_device';
  private static readonly KEY: string = 'phone_name';
  private static context: common.Context | null = null;
  private static pref: preferences.Preferences | null = null;

  static init(ctx: common.Context): void {
    if (ctx === null || ctx === undefined) {
      return;
    }
    DeviceProfile.context = ctx;
    DeviceProfile.pref = null;
    try {
      DeviceProfile.pref = preferences.getPreferencesSync(ctx, { name: DeviceProfile.STORE });
    } catch (e) {
      DeviceProfile.pref = null;
    }
  }

  /** 默认名称：系统市场名（如 HUAWEI Mate 70 Pro），取不到时用 productModel 或 HarmonyOS 手机。 */
  static defaultName(): string {
    let name = '';
    try {
      const mn: string = deviceInfo.marketName;
      const pm: string = deviceInfo.productModel;
      if (mn !== undefined && mn !== null && mn.length > 0) {
        name = mn;
      } else if (pm !== undefined && pm !== null && pm.length > 0) {
        name = pm;
      }
    } catch (e) {
    }
    if (name.length === 0) {
      name = 'HarmonyOS 手机';
    }
    return DeviceProfile.clamp(name);
  }

  static modelName(): string {
    try {
      const pm: string = deviceInfo.productModel;
      if (pm !== undefined && pm !== null && pm.length > 0) {
        return pm;
      }
    } catch (e) {
    }
    return 'HarmonyOS';
  }

  private static prefStore(): preferences.Preferences | null {
    if (DeviceProfile.pref !== null) {
      return DeviceProfile.pref;
    }
    const ctx = DeviceProfile.context;
    if (ctx === null) {
      return null;
    }
    try {
      DeviceProfile.pref = preferences.getPreferencesSync(ctx, { name: DeviceProfile.STORE });
    } catch (e) {
      return null;
    }
    return DeviceProfile.pref;
  }

  static displayName(): string {
    const pref = DeviceProfile.prefStore();
    if (pref !== null) {
      try {
        const v = pref.getSync(DeviceProfile.KEY, '');
        if (typeof v === 'string' && (v as string).trim().length > 0) {
          return DeviceProfile.clamp(v as string);
        }
      } catch (e) {
      }
    }
    return DeviceProfile.defaultName();
  }

  /** 保存名称（清洗后最长 24 字）；空字符串表示恢复默认名称。返回最终生效名称。 */
  static saveName(raw: string): string {
    const name = DeviceProfile.clamp(raw);
    const pref = DeviceProfile.prefStore();
    if (pref !== null) {
      try {
        if (name.length === 0) {
          pref.deleteSync(DeviceProfile.KEY);
        } else {
          pref.putSync(DeviceProfile.KEY, name);
        }
        pref.flush().catch(() => {
        });
      } catch (e) {
      }
    }
    return name.length > 0 ? name : DeviceProfile.defaultName();
  }

  static clamp(raw: string): string {
    if (raw === null || raw === undefined) {
      return '';
    }
    let s = raw.replace(/[\r\n\t]+/g, ' ').trim();
    if (s.length > DeviceProfile.MAX_NAME_LEN) {
      s = s.substring(0, DeviceProfile.MAX_NAME_LEN).trim();
    }
    return s;
  }
}
