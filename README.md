# 光埠快传 · Lumferry

<p>
  <img src="docs/assets/icon.png" width="76" align="left" alt="Lumferry icon" style="margin-right:16px" />
  <strong>Windows 局域网互传、扫码网页互传、跨品牌设备发现与手机投屏工具。</strong><br/>
  浅色液态玻璃界面 · 免安装单文件 · 本地直连 · 端到端加密网页互传 · 增量自更新
</p>

<br clear="left"/>

[![Version](https://img.shields.io/badge/version-0.1.11-5b6cf6?style=flat-square)](https://github.com/20200505-1/Lumferry/releases/tag/v0.1.11)
[![License](https://img.shields.io/badge/license-GPL--3.0--only-2f7de1?style=flat-square)](LICENSE)
[![Platform](https://img.shields.io/badge/platform-Windows%2010%20%2F%2011%20x64-2ea44f?style=flat-square)](#下载与安装)
[![Language](https://img.shields.io/badge/language-Go%20%7C%20HTML%2FCSS%2FJS-00add8?style=flat-square)](#语言成分)

**光埠快传（Lumferry）** 把电脑与手机之间的近场互传集中在一个桌面窗口里：隔空互传（鸿蒙 6/7 华为分享直连、鸿蒙 4.0 共享至电脑、LocalSend 兼容、浏览器扫码网页互传）、跨品牌设备雷达、手机投屏与鼠标反向控制、剪贴板同步、文件拖拽互传全部本地完成，不经过云端，不需要注册账号。

**官方入口：** [光埠快传 Lumferry 官网](https://20200505-1.github.io/Lumferry/) · [v0.1.11 发布与下载](https://github.com/20200505-1/Lumferry/releases/tag/v0.1.11) · [Gitee 开源镜像](https://gitee.com/MrZhaoik/Lumferry) · 搜索关键词：**光埠快传**、**Lumferry**、Windows 局域网互传

> 当前版本 **0.1.11**。仅发布软件本体与对应源码；仓库不包含任何个人设备信息、个人文件、测试笔记或未授权素材。
>
> 仓库与官网已统一为 **Lumferry**（`github.com/20200505-1/Lumferry` · `gitee.com/MrZhaoik/Lumferry` · `20200505-1.github.io/Lumferry/`）；旧 `LinkBeam` GitHub 仓库、Release 与 raw 链接自动跳转，旧官网路径已停用；安装文件名 `LinkBeam.exe` 继续保留以兼容旧版升级；配置目录已更名为 `%LOCALAPPDATA%\Lumferry`，旧目录数据在首次启动时自动迁移，旧目录保留不删除。

---

## 目录

- [下载与安装](#下载与安装)
- [核心能力](#核心能力)
- [隐私与传输安全](#隐私与传输安全)
- [界面与交互](#界面与交互)
- [语言成分](#语言成分)
- [引用方案与开源许可](#引用方案与开源许可)
- [更新机制](#更新机制)
- [从源码构建](#从源码构建)
- [常见问题](#常见问题)
- [免责声明](#免责声明)
- [特别感谢](#特别感谢)
- [相关链接](#相关链接)

---

## 下载与安装

**不需要安装，下载后直接运行。**

| 文件 | 适用场景 | 下载 |
| --- | --- | --- |
| `Lumferry-0.1.11.exe` | 首次使用 / 全新安装（免安装绿色版，约 15.7 MB） | [GitHub Releases v0.1.11](https://github.com/20200505-1/Lumferry/releases/tag/v0.1.11) |
| `Lumferry-0.1.10-to-0.1.11.patch` | 已在使用 0.1.10 时手动增量升级（约 3.10 MB） | [GitHub Releases v0.1.11](https://github.com/20200505-1/Lumferry/releases/tag/v0.1.11) |
| `Lumferry-0.1.9-to-0.1.11.patch` | 已在使用 0.1.9 时手动增量升级（约 3.11 MB） | [GitHub Releases v0.1.11](https://github.com/20200505-1/Lumferry/releases/tag/v0.1.11) |
| `Lumferry-0.1.11.exe`（Gitee 镜像） | 国内访问更稳定，完整包与增量补丁同步发布 | [Gitee 发行版 v0.1.11](https://gitee.com/MrZhaoik/Lumferry/releases/tag/v0.1.11) |
| `latest.json` | 软件内「设置 → 关于与更新 → 检查更新」的更新清单 | [latest.json](latest.json) |

**使用步骤**

1. 从 [Releases](https://github.com/20200505-1/Lumferry/releases/tag/v0.1.11) 下载 `Lumferry-0.1.11.exe`，放到任意文件夹（例如 `D:\Software\Lumferry\`）；国内也可从 [Gitee 发行版](https://gitee.com/MrZhaoik/Lumferry/releases/tag/v0.1.11) 下载。
2. 双击运行。程序是单个原生窗口应用，会在托盘常驻，不弹出命令行窗口。
3. 首次运行如出现 Windows SmartScreen 提示，点击「更多信息 → 仍要运行」即可（开源程序未购买商业代码签名证书）。
4. 手机与电脑连接同一局域网，打开手机「华为分享 / 共享至电脑」，或在电脑上开启「扫描」；也可以点击「网页互传」用手机相机 / 微信 / 浏览器扫码。
5. 收到需要确认的传输请求时，桌面会弹出独立置顶的玻璃提醒窗（主窗口收进托盘或被遮挡也能看到），可直接点「接收 / 拒绝」。
6. 点击主界面右上角本机名称胶囊可直接改名并立即重新广播；雷达区「扫描」旁可一键重新扫描；首次点右上角 × 会询问是收进托盘后台运行还是彻底退出，并可勾选「下次不再提醒」；也可在「设置」里修改保存位置、主题色、自定义背景、关闭按钮行为与 Gitee 镜像入口，并查看「关于与更新」。

**运行要求**

- Windows 10 / 11 x64。
- 界面依赖系统自带的 **Microsoft Edge WebView2 Runtime**（Windows 11 与大多数已更新的 Windows 10 已内置；若缺失可安装微软官方运行时）。
- 投屏需要手机开启开发者选项与 USB / 无线调试，且设备为 Android 或鸿蒙 4.0（鸿蒙 6/7 新设备暂不支持投屏）。
- 不需要管理员权限；不写入系统服务；配置保存在当前用户的 `%LOCALAPPDATA%\Lumferry`。默认在软件所在盘符的 `Lumferry\光埠快传` 建立接收文件夹，可在设置里自定义并记忆。

---

## 核心能力

### 1. 隔空互传：一个界面，多路协议

| 通道 | 说明 |
| --- | --- |
| 华为分享直连（鸿蒙 6 / 7） | 基于局域网 UDP 5684 发现、RSA 身份交换、AES-GCM 握手与 DFile 传输，与手机「华为分享」互相发现并直传。 |
| 共享至电脑（鸿蒙 4.0 旧设备） | 兼容旧版华为分享 SMB1 接收，手机在「共享至电脑」里能看到本机并发送文件。 |
| LocalSend 协议 v2 | 与「闪传联盟」兼容设备互相发现，使用 HTTPS 传输文件与文本。 |
| 网页互传 | 电脑展示二维码与短链，手机用系统相机、微信、浏览器扫码即可打开网页传输；使用 **LB-E2E v1** 端到端加密。 |

支持 **多网卡并行**：Wi-Fi、有线、电脑移动热点、虚拟网卡可以同时启用；也可以只绑定某一张网卡。

### 2. 雷达发现与跨品牌识别

- 雷达扫描可以发现局域网内的华为分享设备、LocalSend 设备，并通过 mDNS / BLE 广播识别 **小米、OPPO、vivo、荣耀** 等品牌设备，展示品牌徽标与可用操作提示。
- 对仅做品牌识别、尚未实现官方私有协议互传的设备，界面会明确标注能力边界，不伪装成官方客户端，也不会诱导安装来源不明的组件。
- 运行 BLE 辅助扫描时仅读取广播中的设备名与厂商信息，用于品牌识别；不连接未知外设。

### 3. 投屏、反向控制与剪贴板

- 自研 Go 端 scrcpy 协议客户端，配合浏览器 WebCodecs 解码，在电脑上实时显示手机画面。
- 支持鼠标点击、滑动、返回、主页等操作，窗口自适应；支持把电脑文件直接拖进投屏画面传到手机。
- 提供剪贴板面板：可读取手机剪贴板内容并复制到电脑，也可把电脑文字发送到手机粘贴；支持一键粘贴到电脑当前应用。
- 依赖 ADB（platform-tools）与 `scrcpy-server.jar`，均为 Apache-2.0 原版组件，首次投屏时解压到本机数据目录。

### 4. 发送台与接收台

- 拖拽 / 点选多个文件发送，也可以粘贴本机文件路径回车。
- 接收目录可自定义、立即生效并持久记忆；接收台支持一键「打开文件夹」直达本次保存目录，传输列表支持「打开文件所在位置」。
- 传输过程展示 **传输速度、当前速率、剩余时间（ETA）、传输方式（华为分享直传 / 网页互传端到端加密 / LocalSend HTTPS / 共享至电脑 SMB1）以及本机保存提示**；速度显示平滑不跳动，手机端与华为设备端同步回传进度与状态。
- **临时专属通道 · 热点直连**：接收台可一键开启电脑临时热点并展示 Wi-Fi 二维码，手机扫码直连电脑（单跳、不经路由器中转），大文件更快更稳；10 分钟无传输自动关闭，传输中自动延长，退出软件自动恢复系统原热点设置（Windows 10/11，网卡需为「自动」）。
- **全局置顶传输确认**：需要确认的传输请求使用独立桌面置顶提醒窗，不依赖主窗口是否可见，支持接收 / 拒绝，连续请求复用同一提醒窗。
- 接收完成后文件只保留在本机，不上传任何服务器。

### 5. 外观与更新

- 白色浅色液态玻璃视觉、统一圆角与光影层级；主题色可换、自定义背景可上传并内置裁剪器（按窗口比例自动裁剪，也可手动调整）。
- 全局一致动效：顶栏 / 视图入场、卡片渐显、弹层弹性展开、按钮与开关反馈、页面切换过渡，并遵守系统「减少动态效果」偏好。
- 顶栏导航对称居中并加入线性图标；本机名称胶囊整合头像、在线徽标与编辑入口；设置按钮与窗口最小化 / 最大化 / 关闭统一收进玻璃胶囊。
- 设置页加宽为双栏布局，新增 **「关于与更新」**：版本信息、语言成分、引用方案与许可证、优势、免责声明、特别感谢，以及检查更新 / 增量更新 / 重启安装与 Gitee 镜像入口。

---

## 隐私与传输安全

- **只在局域网内直连**：本软件不提供云中转、账号体系、统计上报或远程服务；传输目标只允许本机所在局域网网段，拒绝陌生来源地址。
- **网页互传端到端加密（LB-E2E v1）**：浏览器端使用 X25519 + XSalsa20-Poly1305（TweetNaCl.js），密钥仅存在于浏览器与电脑内存，网页传输不经云端，也不落盘明文密钥。
- **LocalSend HTTPS**：与 LocalSend 兼容设备启用 HTTPS。
- **华为分享直传 / 共享至电脑（SMB1）**：文件在本机与手机之间的局域网直传，属于上述协议自身的局域网传输，不经过第三方服务器；由于协议局限，此通道**不额外叠加本软件的端到端加密**，界面会如实提示。
- **保存位置可控**：收到的文件只写入用户指定的保存目录（默认在软件所在位置新建「光埠快传」文件夹），可随时更改并记忆；支持打开所在文件夹。
- **没有隐私遥测**：更新检查只请求公开的 `latest.json` 清单，不携带设备名、文件列表、MAC、IP 等任何身份信息；更新日志同样不包含设备与个人文件信息。
- **最小权限**：免安装，不写系统服务，不主动申请管理员权限；只在需要投屏时于本机数据目录解压 ADB / scrcpy 组件。

---

## 界面与交互

- **隔空互传**：左侧雷达与协议开关，右侧发送台 / 接收台双卡；在 1280×860、1160 宽与 780 矮窗等尺寸下均验证底部图例、隐私提示、传输动态 Dock 不遮挡。
- **共享至电脑**：SMB 文件浏览器，支持拖拽上传、目录浏览与下载。
- **投屏**：左侧画面舞台，右侧控制与剪贴板，支持拖拽文件上传。
- **设置**：加宽弹层，包含设备名称、网络网卡、开机自启、保存位置、外观主题、蓝牙发现、关于与更新。

界面截图（已脱敏，仅示意）：

![光埠快传主界面示意](docs/assets/app-main.png)

---

## 语言成分

按随软件交付的源码字节数估算（统计于 2026-12-26，排除测试文件；内嵌网页模板与 TweetNaCl.js 计入对应项）：

| 语言 | 占比（取整） | 实测字节 | 说明 |
| --- | ---: | ---: | --- |
| Go | 62% | 659,816 B（61.6%） | 核心服务、协议、发现、传输、投屏客户端、更新与本地 HTTP API |
| HTML / CSS / JavaScript | 37% | 399,768 B（37.3%） | 内嵌桌面界面、手机网页互传页与全局交互动效（含 TweetNaCl.js 18,456 B） |
| C# | 1% | 7,116 B（0.7%） | Windows BLE 广播扫描辅助工具 `blewatch`（.NET Framework，编译后内嵌） |
| PowerShell / 其他 | 0% | 1,207 B（0.1%） | 构建、打包、测试与发行脚本 |

合计约 1,067,907 B。语言占比按四舍五入取整展示，合计 100%。

---

## 引用方案与开源许可

本项目整体以 **GNU General Public License v3.0 only（GPL-3.0-only）** 发布，完整条款见 [LICENSE](LICENSE)。由于参考并改写了 GPL-3.0-only 的华为分享协议实现，本项目同样采用 GPL-3.0-only；分发二进制时须同时提供对应源码与许可声明（本仓库即对应源码）。

完整逐项声明、修改说明、对应源码位置与许可证全文索引见 **[THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)** 与 [`LICENSES/`](LICENSES/)。

| 引用方案 / 组件 | 用途 | 许可证 | 上游 |
| --- | --- | --- | --- |
| anDrop | 华为分享局域网协议研究依据（发现、RSA 身份、AES-GCM 握手、DFile），改写为 Go 实现 | GPL-3.0-only | <https://github.com/TakeruF/androp> |
| NekoDrop · `nekodrop-huaweishare` / `win_compat.py` | Rust 参考实现与 Windows 适配思路；仅使用 GPL-3.0-only 组件，未使用主项目 GPL-2.0 代码 | GPL-3.0-only | <https://github.com/zheznanohana/nekodrop> |
| LocalSend 协议 v2 | 局域网「闪传联盟」HTTPS 发现与传输兼容（依据公开协议实现，未内嵌客户端源码） | Apache-2.0 | <https://github.com/localsend/localsend> |
| Genymobile scrcpy（`scrcpy-server.jar` v3.1） | 投屏设备端服务；原版 jar 未经修改，gzip 内嵌 | Apache-2.0 | <https://github.com/Genymobile/scrcpy> |
| Android Debug Bridge（platform-tools 37.0.3） | USB / Wi-Fi 调试与设备通信；原版二进制未经修改，gzip 内嵌 | Apache-2.0 | <https://developer.android.com/tools/releases/platform-tools> |
| go-webview2 | Win32 原生窗口与 WebView2 宿主 | MIT | <https://github.com/jchv/go-webview2> |
| go-winloader | 动态库与内嵌资源加载 | ISC | <https://github.com/jchv/go-winloader> |
| go-qrcode | 本地生成网页互传二维码 | MIT | <https://github.com/skip2/go-qrcode> |
| Go 编程语言与标准库 | 运行时与标准库 | BSD-3-Clause | <https://go.dev/> |
| golang.org/x/crypto · sys · net · term · text | 密码学与系统调用基础库 | BSD-3-Clause | <https://cs.opensource.google/go/x> |
| TweetNaCl.js v1.0.3 | 网页互传端到端加密（LB-E2E v1） | Unlicense | <https://github.com/dchest/tweetnacl-js> |
| Microsoft Edge WebView2 Runtime | 桌面界面渲染（系统组件，不随软件分发） | Microsoft 专有许可 | <https://developer.microsoft.com/microsoft-edge/webview2/> |
| winres v0.3.1（仅构建期） | 生成 Windows 版本资源 `rsrc_windows_amd64.syso`，不随 exe 分发 | ISC / 0BSD 风格 | <https://github.com/tc-hib/winres> |

**说明**

- 上表中仅 `winres` 为构建期工具；其余库 / 组件按实际使用情况链接进 exe 或以 gzip 资源内嵌，或仅作为协议参考。
- `go/assets/mirror/` 与 `go/assets/ble/` 内为对应上游原版二进制的 gzip 封装；其许可证全文位于 `LICENSES/Apache-2.0.txt`。
- `go/webshare_nacl.js` 为 TweetNaCl.js v1.0.3 官方压缩版，算法未修改，许可证为 Unlicense。
- 本项目与华为、荣耀、小米、OPPO、vivo、苹果、Google 等公司无隶属、合作或背书关系；文中品牌与商标归各自权利人所有，仅用于说明兼容性。

---

## 更新机制

软件内「设置 → 关于与更新」提供 **检查更新**、**下载增量更新**、**重启并安装**：

1. 检查更新并发请求以下清单地址，任一成功即使用：
   - `https://raw.githubusercontent.com/20200505-1/Lumferry/main/latest.json`
   - `https://20200505-1.github.io/Lumferry/latest.json`
   - `https://gitee.com/MrZhaoik/Lumferry/raw/main/latest.json`（Gitee 镜像兜底）
   - 开发 / 测试时可用环境变量 `LINKBEAM_UPDATE_URL` 指向本地清单。
2. 若清单中存在与当前版本匹配的 **LBPATCH1 增量补丁**（`patches[].from == 当前版本`），优先下载补丁（0.1.10 / 0.1.9 → 0.1.11 约 3.10–3.11 MB，约为完整包的 19.7%–19.8%）；否则下载完整包。
3. 下载后校验 SHA-256；补丁采用内容定义分块（CDC）+ deflate 压缩的二进制差异操作流，应用后再次校验目标文件 SHA-256，任何校验失败自动回退下载完整包一次。
4. 更新包准备就绪后，重启脚本等待旧进程退出，**备份旧 exe 到更新目录，仅覆盖原安装路径的 `Lumferry.exe`，然后重新启动**。
5. 更新不会触碰用户配置、保存位置、身份密钥、已收到的文件、工具缓存或安装目录结构；升级后原保存位置与设置保持原样。

更新清单格式（`latest.json`）示例见仓库根目录文件；`docs/latest.json` 为 GitHub Pages 镜像副本。

---

## 从源码构建

环境：Windows 10/11 x64、Go 1.26 及以上工具链（开发使用 Go 1.27.4）、`gcc` 不需要（`CGO_ENABLED=0`）。

```powershell
cd go
$env:GOPROXY = 'https://goproxy.cn,direct'
$env:CGO_ENABLED = '0'
go build -trimpath -ldflags '-s -w -H=windowsgui' -o Lumferry.exe .
```

或直接运行仓库脚本：

```powershell
pwsh -File scripts/build.ps1
```

- `go/assets/` 内嵌资源由 `go:embed` 打包，构建时无需联网下载 ADB / scrcpy。
- `go/rsrc_windows_amd64.syso` 已提交，包含新图标与版本资源；如需重建，使用 `tools/verinfo`（参数：图标路径、输出 syso 路径）。
- `tools/blewatch/blewatch.cs` 为 BLE 辅助工具源码，使用 .NET Framework `csc` 编译并 gzip 后放入 `go/assets/ble/`（仓库已包含编译产物）。
- 单元测试：`cd go; go test ./...`（部分测试使用 RFC 1918 私有测试网段与临时目录，不会上传数据）。
- 生成 / 应用增量补丁 CLI：

```powershell
.\Lumferry.exe patch 旧版.exe 新版.exe 输出.patch
.\Lumferry.exe applypatch 旧版.exe 输出.patch 还原.exe
.\Lumferry.exe version
```

---

## 常见问题

**Q：需要安装吗？**
A：不需要。`Lumferry.exe` 是免安装单文件程序，下载后双击直接使用。首次运行只会在当前用户 `%LOCALAPPDATA%\Lumferry` 写入配置与身份密钥，并在默认保存盘符下创建「光埠快传」接收文件夹；从旧版本升级时会自动迁移原有配置。

**Q：更新会不会覆盖我的设置、保存位置或已收到的文件？**
A：不会。检查更新与安装过程只替换 `Lumferry.exe` 本身，旧文件会备份到 `%LOCALAPPDATA%\Lumferry\update\` 目录；配置、保存目录、密钥、工具与已收文件保持不变。

**Q：为什么有些小米 / OPPO / vivo / 荣耀设备只能识别、不能直接互传？**
A：这些厂商的互传协议并未公开完整规范，且随系统版本变化。本软件通过 mDNS / BLE 广播识别品牌并给出可用操作建议，不伪造官方协议；你可以改用网页互传、LocalSend 模式或让手机通过华为分享 / 共享至电脑发送到本机。

**Q：传输时提示「待接收」或进度不动怎么办？**
A：0.1.11 已修复华为设备端已开始传输却仍显示「待接收」的状态同步问题，并改为异步节流回传进度；若手机与电脑互相发现不稳定，请确认二者在同一局域网、Windows 防火墙允许 Lumferry，或直接在接收台开启「临时专属通道 · 热点直连」扫码接入后再发送。

**Q：网页互传安全吗？**
A：网页互传使用 LB-E2E v1 端到端加密（X25519 + XSalsa20-Poly1305），密钥只在浏览器与电脑内存中；二维码与短链只在当前局域网有效，不经过云端。请仍只在可信局域网内使用，并在使用后关闭网页互传。

**Q：投屏为什么找不到设备？**
A：请确认手机已开启开发者选项与 USB 调试（或无线调试），USB 连接时在手机上允许调试授权；鸿蒙 6/7 新设备暂不支持投屏。

---

## 免责声明

- 光埠快传（Lumferry）是独立的第三方开源工具，与华为、荣耀、小米、OPPO、vivo、苹果、Google 等公司无任何隶属、合作或背书关系；文中出现的品牌与商标归各自权利人所有，仅用于说明兼容性或设备识别。
- 「华为分享」「共享至电脑」「小米互传」「OPPO 互传」「vivo 互传」「荣耀信任环」等协议细节可能随系统版本更新而变化，跨品牌识别结果仅供参考，不保证所有机型或系统版本可用。
- 投屏功能依赖 ADB 调试与 scrcpy 协议，仅适用于已开启开发者选项 / USB 调试的 Android 或鸿蒙 4.0 设备；鸿蒙 6/7 新设备暂不支持投屏。
- 本软件不提供任何云中转、内容分发或账号服务；请仅在自己拥有或已获授权的设备之间传输合法文件，并遵守所在地区法律法规。
- 软件按“现状”提供，不附带任何明示或默示担保；使用本软件产生的数据丢失、设备兼容或网络中断等风险由使用者自行承担。

---

## 特别感谢

- 感谢 **anDrop** 作者 TakeruF 及贡献者开源华为分享局域网协议研究，让 Windows 端跨生态互传成为可能。
- 感谢 **NekoDrop** 贡献者的 `nekodrop-huaweishare` 与 `win_compat.py`，为本项目的协议移植和 Windows 适配提供了清晰参考。
- 感谢 **LocalSend、Genymobile scrcpy、Android Debug Bridge、go-webview2、go-qrcode、TweetNaCl.js** 与 Go 社区的开源工作。
- 感谢 **“小幕 Xiaomu”** 官网在页面结构与产品呈现上的启发；本软件官网为独立设计与实现，未复制其代码或素材。
- 感谢每一位在真实手机上测试互传、投屏和反馈问题的使用者。

---

## 相关链接

- GitHub 仓库：<https://github.com/20200505-1/Lumferry>
- Gitee 开源镜像：<https://gitee.com/MrZhaoik/Lumferry>
- GitHub Releases：<https://github.com/20200505-1/Lumferry/releases>
- 项目官网（GitHub Pages）：<https://20200505-1.github.io/Lumferry/>
- 问题反馈：<https://github.com/20200505-1/Lumferry/issues>
- 第三方声明：[THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)
- 更新日志：[CHANGELOG.md](CHANGELOG.md)
- 许可证：[GPL-3.0-only](LICENSE)