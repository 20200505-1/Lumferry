// SPDX-License-Identifier: GPL-3.0-only
//
// about.go: 设置页「关于」需要的静态信息：版本、语言成分、引用方案、许可、
// 优势、免责声明与特别感谢。内容全部随程序内嵌，不联网获取。

package main

import (
	_ "embed"
	"encoding/json"
	"net/http"
	"net/url"
	"os/exec"
	"runtime"
	"strings"
)

// 感谢捐赠：收款二维码由用户提供，内嵌在 exe 中离线展示，不依赖网络图床。
// 仅用于关于页的捐赠板块，不参与任何业务逻辑。
//
//go:embed assets/donate-alipay.jpg
var donateAlipayJPG []byte

//go:embed assets/donate-wechat.png
var donateWechatPNG []byte

// 语言成分按项目随软件交付的源码字节数估算，保留整数百分比（合计 100%）。
// 统计口径：Go（go/*.go，含内嵌网页互传模板，不含 _test.go）、HTML/CSS/JS
// （go/web/index.html 与 webshare_nacl.js）、C#（blewatch.cs → 内嵌 blewatch.exe）、
// PowerShell（构建/测试/辅助脚本）。2026-12-26 发版前实测：61.6% / 37.3% / 0.7% / 0.1%。
const (
	langGoPct  = 62
	langWebPct = 37
	langCSPct  = 1
	langPS1Pct = 0
)

type aboutCredit struct {
	Name     string `json:"name"`
	Role     string `json:"role"`
	License  string `json:"license"`
	Author   string `json:"author"`
	URL      string `json:"url"`
	Note     string `json:"note"`
	Bundled  bool   `json:"bundled"`
	Modified string `json:"modified,omitempty"`
}

type aboutLanguage struct {
	Name  string `json:"name"`
	Pct   int    `json:"pct"`
	Color string `json:"color"`
	Note  string `json:"note"`
}

type aboutLink struct {
	Label string `json:"label"`
	URL   string `json:"url"`
}

func (a *uiApp) aboutPayload() map[string]any {
	links := []aboutLink{
		{Label: "GitHub 仓库", URL: appGithubURL},
		{Label: "GitHub Releases", URL: appReleasesURL},
		{Label: "项目官网", URL: appPagesURL},
		{Label: "问题反馈", URL: appIssuesURL},
		{Label: "GPL-3.0 许可证", URL: appGithubURL + "/blob/main/LICENSE"},
		{Label: "第三方声明", URL: appGithubURL + "/blob/main/THIRD_PARTY_NOTICES.md"},
	}
	if appGiteeURL != "" {
		links = append(links, aboutLink{Label: "Gitee 镜像", URL: appGiteeURL})
	}

	langs := []aboutLanguage{
		{Name: "Go", Pct: langGoPct, Color: "#00add8", Note: "核心服务、协议、发现、传输、投屏客户端与本地 API"},
		{Name: "HTML / CSS / JavaScript", Pct: langWebPct, Color: "#f59e0b", Note: "内嵌桌面界面、手机网页互传页与交互动效（含 TweetNaCl 加密库）"},
		{Name: "C#", Pct: langCSPct, Color: "#8b5cf6", Note: "Windows BLE 广播扫描辅助工具 blewatch（.NET Framework，随软件内嵌）"},
		{Name: "PowerShell / 其他", Pct: langPS1Pct, Color: "#64748b", Note: "构建、打包、测试与发行脚本"},
	}

	credits := []aboutCredit{
		{
			Name: "anDrop", Role: "华为分享局域网协议研究（协议事实来源）",
			License: "GPL-3.0-only", Author: "Copyright (c) 2026 anDrop contributors",
			URL:     "https://github.com/TakeruF/androp",
			Note:    "本项目参考并改写其华为分享发现（CoAP/UDP 5684）、RSA 身份、AES-GCM 握手与 DFile 文件传输逻辑，整体同样以 GPL-3.0-only 发布。",
			Bundled: true, Modified: "协议逻辑改写为 Go 实现，未内嵌其 Python/脚本源码",
		},
		{
			Name:    "NekoDrop · nekodrop-huaweishare / win_compat.py",
			Role:    "Rust 参考实现与 Windows 适配思路",
			License: "GPL-3.0-only",
			Author:  "NekoDrop contributors（Copyright (c) 2026 anDrop contributors 等）",
			URL:     "https://github.com/zheznanohana/nekodrop",
			Note:    "discovery.rs、dfile.rs、files.rs、handshake.rs、identity.rs、receive.rs、send.rs、wire.rs 等移植来源；win_compat.py 为 Windows 上的兼容适配。仅使用其 GPL-3.0-only 的 nekodrop-huaweishare 与 win_compat.py 组件，NekoDrop 主项目的 GPL-2.0 代码未使用。",
			Bundled: true, Modified: "移植并改写为 Go 实现；NekoDrop 主项目的 GPL-2.0 代码未使用",
		},
		{
			Name: "LocalSend 协议 v2", Role: "局域网闪传联盟兼容协议",
			License: "Apache-2.0", Author: "LocalSend contributors",
			URL:     "https://github.com/localsend/localsend",
			Note:    "依据公开协议实现 HTTPS 发现与文件传输兼容，未内嵌 LocalSend 客户端源码。",
			Bundled: false,
		},
		{
			Name: "Genymobile scrcpy（scrcpy-server.jar v3.1）", Role: "Android / 鸿蒙 4.0 投屏设备端服务",
			License: "Apache-2.0", Author: "Copyright (c) 2018 Genymobile",
			URL:     "https://github.com/Genymobile/scrcpy",
			Note:    "内嵌原版 scrcpy-server.jar（gzip 封装，首次投屏时解压到本机数据目录）。PC 端采集与鼠标控制为自研 Go/WebCodecs 实现，不调用 scrcpy.exe 或 FFmpeg。",
			Bundled: true, Modified: "原版 jar 未经修改",
		},
		{
			Name: "Android Debug Bridge（platform-tools 37.0.3）", Role: "USB/Wi-Fi 调试与设备通信",
			License: "Apache-2.0", Author: "Copyright (c) Google LLC",
			URL:     "https://developer.android.com/tools/releases/platform-tools",
			Note:    "内嵌原版 adb.exe、AdbWinApi.dll、AdbWinUsbApi.dll（仅 gzip 封装，首次投屏时解压到本机数据目录）。",
			Bundled: true, Modified: "原版二进制未经修改",
		},
		{
			Name: "go-webview2", Role: "原生窗口 WebView2 封装",
			License: "MIT", Author: "Copyright (c) 2020 John Chadwick；部分 Copyright (c) 2017 Serge Zaitsev",
			URL:  "https://github.com/jchv/go-webview2",
			Note: "链接进可执行文件，用于 Win32 原生窗口与 WebView2 宿主。", Bundled: true,
		},
		{
			Name: "go-winloader", Role: "Win32 动态库与内嵌资源加载",
			License: "ISC", Author: "Copyright (c) 2021 John Chadwick",
			URL:  "https://github.com/jchv/go-winloader",
			Note: "作为 go-webview2 的间接依赖链接进可执行文件。", Bundled: true,
		},
		{
			Name: "go-qrcode", Role: "网页互传二维码生成",
			License: "MIT", Author: "Copyright (c) 2014 Tom Harwood",
			URL:  "https://github.com/skip2/go-qrcode",
			Note: "链接进可执行文件，二维码在本地生成，不经过第三方服务。", Bundled: true,
		},
		{
			Name: "Go 编程语言与标准库", Role: "核心运行时（linux/windows 编译目标）",
			License: "BSD-3-Clause", Author: "Copyright 2009 The Go Authors",
			URL:  "https://go.dev/",
			Note: "Go 运行时、标准库与 net/http 等随 exe 分发；本项目使用 Go 1.27 工具链、go.mod 声明 go 1.26。", Bundled: true,
		},
		{
			Name:    "golang.org/x/crypto · sys · net · term · text",
			Role:    "密码学与系统调用基础库",
			License: "BSD-3-Clause", Author: "Copyright 2009 The Go Authors",
			URL:     "https://cs.opensource.google/go/x",
			Note:    "实际编译进 exe：x/crypto v0.62.0、x/sys v0.51.0；模块依赖图另解析 x/net v0.65.0、x/term v0.49.0、x/text v0.45.0（均为 BSD-3-Clause）。",
			Bundled: true,
		},
		{
			Name: "TweetNaCl.js v1.0.3", Role: "网页互传端到端加密（LB-E2E v1）",
			License: "Unlicense（公有领域）", Author: "Dmitry Chestnykh",
			URL:     "https://github.com/dchest/tweetnacl-js",
			Note:    "压缩版内嵌为 webshare_nacl.js，用于浏览器端 X25519 / XSalsa20-Poly1305 加密，密钥不出浏览器。",
			Bundled: true, Modified: "使用官方压缩版，未修改算法",
		},
		{
			Name: "mi-hyperconnect-lite 2.7.0（小米互联可选内置插件）", Role: "可选内置插件 · 小米澎湃互联发现与文件/剪贴板互传协议引擎",
			License: "MIT", Author: "Copyright (c) 2026 Aurum807",
			URL:  "https://github.com/Aurum807/mi-hyperconnect-lite",
			Note: "基于上游 v2.7.0（MIT）源码裁剪重编译的无界面后台引擎，内嵌于 go/assets/mi-hyperconnect-win64.zip；插件默认关闭，仅在用户于「设置 → 设备与网络 → 小米互联」启用后按需释放并运行（--daemon），不提供也不打开独立窗口，接收确认弹窗由光埠快传自己的界面完成；账号与配置由该组件保存在自己的数据目录，光埠快传会强制关闭其独立开机自启/托盘/弹窗/右键菜单并同步设备名与接收目录。", Bundled: true,
		},
		{
			Name: "Microsoft Edge WebView2 Runtime", Role: "桌面界面渲染运行时（系统组件）",
			License: "Microsoft 专有许可（不随本软件分发）",
			Author:  "Microsoft Corporation",
			URL:     "https://developer.microsoft.com/microsoft-edge/webview2/",
			Note:    "Windows 10/11 通常已自带；本软件仅调用系统已安装的 WebView2 Runtime，不打包其二进制。",
			Bundled: false,
		},
	}

	return map[string]any{
		"name":         appDisplayName,
		"englishName":  appEnglishName,
		"version":      appVersion,
		"versionCode":  appVersionCode,
		"license":      appLicenseSPDX,
		"platform":     "Windows 10 / 11（x64）",
		"runtime":      runtime.Version(),
		"form":         "免安装单文件（Lumferry.exe，旧版兼容文件名 LinkBeam.exe），下载后直接运行；配置与互传文件只保存在本机。",
		"tagline":      "隔空互传 · 共享至电脑 · 投屏控制 · 网页互传 · 闪传联盟兼容 · 临时专属通道",
		"copyright":    "Copyright (c) 2026 Lumferry contributors · 按 GPL-3.0-only 发布，不含任何担保。",
		"links":        links,
		"languages":    langs,
		"languageNote": "成分按项目随软件交付的源码字节数估算（Go 源码、内嵌界面与网页加密库、BLE 辅助工具及构建脚本；不含测试），四舍五入到整数百分比。",
		"credits":      credits,
		"advantages": []string{
			"免安装单文件：一个 Lumferry.exe 直接运行（旧版文件名 LinkBeam.exe 同样兼容），不写注册表、不需要管理员权限；配置保存在 %LOCALAPPDATA%\\Lumferry，旧版数据首次启动自动迁移。",
			"临时专属通道：接收台可一键开启电脑热点并生成 Wi-Fi 二维码，手机扫码直连电脑（单跳、不经过路由器），大文件更快更稳；空闲 10 分钟自动关闭，退出软件自动恢复系统原热点设置。",
			"醒目提醒：收到需要确认的传输请求时，弹出独立置顶提醒窗，即使主窗口收进托盘或被其它窗口遮挡也始终显示在最上方，可直接接收或拒绝；主窗口不再重复弹框。",
			"多协议同屏：鸿蒙 6/7 华为分享直传、鸿蒙 4.0 共享至电脑（SMB1）、LocalSend v2 局域网闪传、浏览器扫码网页互传，四路入口统一在一个界面。",
			"本地直连、隐私优先：文件与剪贴板只在本机与局域网设备之间流转，不经过云端、不上传任何服务器；网页互传使用 LB-E2E v1 端到端加密。",
			"跨品牌识别：通过 mDNS / BLE 广播识别小米、OPPO、vivo、荣耀等品牌设备并给出可用操作提示，不伪装官方协议；另提供默认关闭的可选内置插件「小米互联」（基于 MIT 上游源码裁剪重编译的无界面协议引擎）：启用后由光埠快传在后台管理，不打开独立软件窗口，扫码登录后可同附近小米设备互传、确认接收与投屏。",
			"投屏与反向控制：自研 Go scrcpy 协议客户端 + WebCodecs 解码，支持鼠标操作、拖拽传文件、手机剪贴板同步到电脑。",
			"白色液态玻璃界面：主题色、自定义背景裁剪、全局一致动效，可随系统窗口自适应。",
			"增量自更新：检查更新优先下发 LBPATCH1 二进制补丁，只传输变化部分；覆盖主程序（新版 Lumferry.exe / 旧版 LinkBeam.exe），原有配置、保存目录和互传文件保持不变。更新清单同时提供 Gitee 镜像兜底地址。",
			"开放透明：核心与协议实现以 GPL-3.0-only 开源，第三方组件清单、许可证与对应源码全部公开可查。",
		},
		"disclaimer": []string{
			"光埠快传（Lumferry，曾用名“光束传送 / LinkBeam”）是独立的第三方开源工具，与华为、荣耀、小米、OPPO、vivo、苹果、Google 等公司无任何隶属、合作或背书关系；文中出现的品牌与商标归各自权利人所有，仅用于说明兼容性或设备识别。",
			"“华为分享”“共享至电脑”“小米互传”“OPPO 互传”“vivo 互传”“荣耀信任环”等协议细节可能随系统版本更新而变化，跨品牌识别结果仅供参考，不保证所有机型或系统版本可用。",
			"投屏功能依赖 ADB 调试与 scrcpy 协议，仅适用于已开启开发者选项 / USB 调试的 Android 或鸿蒙 4.0 设备；鸿蒙 6/7 新设备暂不支持投屏。",
			"本软件不提供任何云中转、内容分发或账号服务；请仅在自己拥有或已获授权的设备之间传输合法文件，并遵守所在地区法律法规。",
			"软件按“现状”提供，不附带任何明示或默示担保；使用本软件产生的数据丢失、设备兼容或网络中断等风险由使用者自行承担。",
		},
		"thanks": []string{
			"感谢 anDrop 作者 TakeruF 及贡献者开源华为分享局域网协议研究，让 Windows 端跨生态互传成为可能。",
			"感谢 NekoDrop 贡献者的 nekodrop-huaweishare 与 win_compat.py，为本项目的协议移植和 Windows 适配提供了清晰参考。",
			"感谢 LocalSend、Genymobile scrcpy、Android Debug Bridge、go-webview2、go-qrcode、TweetNaCl.js 与 Go 社区的开源工作。",
			"感谢“小幕 Xiaomu”官网在页面结构与产品呈现上的启发；本软件官网为独立设计与实现，未复制其代码或素材。",
			"感谢每一位在真实手机上测试互传、投屏和反馈问题的使用者。",
		},
		"donate": map[string]any{
			"title":         "感谢捐赠",
			"kicker":        "THANK YOU",
			"intro":         "光埠快传由个人开发者利用业余时间维护，坚持免费、开源、无广告，也不收集任何个人数据。如果它确实帮到了你，欢迎自愿打赏，支持后续开发与维护。",
			"thanks":        "感谢每一份鼓励与支持，也感谢每一位愿意试用、反馈问题、帮忙传播光埠快传的朋友。",
			"note":          "捐赠完全自愿，不影响任何功能使用，也不代表购买服务或获得额外承诺。请务必核对收款人信息，谨防任何冒充作者的诈骗；未成年人请在监护人同意后再捐赠。",
			"alipayLabel":   "支付宝",
			"wechatLabel":   "微信支付",
			"alipayURL":     "/assets/donate-alipay.jpg",
			"wechatURL":     "/assets/donate-wechat.png",
			"scanHint":      "打开对应 App 扫码，金额随意",
			"feedbackTitle": "问题反馈",
			"feedback":      "使用中遇到问题或有功能建议，欢迎通过 GitHub Issues 反馈，并附上 Windows 版本、光埠快传版本号与复现步骤；涉及文件传输的问题请说明手机型号与系统版本。每一条反馈都会认真查看并尽快跟进处理。",
			"feedbackLabel": "前往 GitHub 反馈问题",
			"feedbackURL":   appIssuesURL,
			"feedbackNote":  "也可以在项目官网或 Gitee 镜像查看更新日志与已知问题；涉及隐私的内容请先打码再上传。",
		},
		"changelog": []string{
			"0.1.12：设置 → 关于与更新新增「感谢捐赠」专区：内嵌支付宝与微信收款码，附上感谢说明、自愿捐赠与防诈骗提示，并补充 GitHub Issues 问题反馈指引；检查更新支持 0.1.11 / 0.1.10 / 0.1.9 → 0.1.12 增量补丁。",
			"0.1.12：投屏页全面重做：支持系统级投屏（自研 Miracast 接收端与 DLNA 媒体投屏）和调试投屏（画质档位、无线调试配对码、设备声音同步、全屏沉浸与键盘直输），新增华为终端超级终端拖拽协同与 HDC 协同控制；接收台优化自动接收、临时专属通道与最近接收空状态，发送台 / 接收台视觉统一。",
			"0.1.11：收到需要确认的传输请求时改为独立全局置顶提醒窗：无论主窗口最小化到托盘还是被其它窗口遮挡，都会显示在最前方，可直接点「接收 / 拒绝」；连续请求复用同一弹窗，主窗口不再重复弹确认框。",
			"0.1.11：接收台新增「临时专属通道 · 热点直连」：一键开启电脑临时热点并生成 Wi-Fi 二维码，手机扫码加入后直连电脑，不经过路由器中转；空闲 10 分钟自动关闭，传输中自动延长，退出软件自动关闭并恢复系统原热点设置。",
			"0.1.11：传输接收热路径减负：复用帧缓冲、缓存加密上下文、增大收发缓冲并合并小包写盘，DFile 小包接收不再逐帧同步写进度；传输速度显示更平滑，新增剩余时间（ETA），手机端与华为设备端的接收进度、状态回传更及时。",
			"0.1.11：接收台新增「打开文件夹」按钮，可直接打开本次收到文件的保存目录；同时优化网络切换后的设备发现（自动刷新局域网、热更新发现广播、过滤网关误识别），提升与手机互相发现的稳定性。",
			"0.1.11：界面焕新：顶栏导航对称居中并加入线性图标，本机名称胶囊整合头像、在线徽标与编辑入口，设置与窗口控制统一收进玻璃胶囊；设置页卡片与导航进一步协调。",
			"0.1.11：关于页新增 Gitee 镜像入口，检查更新新增 Gitee latest.json 兜底源；提供 0.1.10 与 0.1.9 → 0.1.11 增量补丁。",
			"0.1.10：顶栏电源按钮与窗口关闭合并：点击右上角 × 首次弹出选择，可选「最小化到托盘（后台继续互传）」或「彻底退出整个软件」，并可勾选「下次不再提醒」记住选择。",
			"0.1.10：设置 → 设备与网络新增「关闭按钮行为」分段切换（每次询问 / 最小化到托盘 / 彻底退出），随时可改；偏好保存在本地配置，重启后仍生效。",
			"0.1.10：顶栏「重新扫描」图标移到主界面雷达区域「扫描」开关旁并改为带文字的胶囊按钮，点击逻辑不变（扫描关闭时先开启再重扫），窄窗口自动排布不重叠。",
			"0.1.9：主界面右上角本机名称胶囊支持点击直接改名：弹出液态玻璃浮层，可输入新名称、按 Enter 保存、Esc 或点击空白处关闭，并支持一键恢复默认；保存后雷达本机名称与设置页同步更新并立即重新广播，窄窗口下同样可点开。",
			"0.1.8：配置目录更名为 %LOCALAPPDATA%\\Lumferry，关于页与文档中的路径同步更新；首次启动自动迁移旧目录中的设置、身份密钥、LocalSend 证书、自定义背景与工具缓存，旧目录保留不删除。",
			"0.1.7：设置页重做为顶部分段导航的三页式布局（外观与背景 / 设备与网络 / 关于与更新），头部、卡片圆角、间距与滚动区域重新协调，切换时弹层高度平滑过渡，左右两列卡片底部对齐。",
			"0.1.7：全局分段切换统一为顶栏同款滑动胶囊并带弹性位移动画：设置分类、关于四标签、背景适配方式（铺满窗口 / 完整适应）与裁剪弹窗切换全部一致，支持键盘左右方向键。",
			"0.1.7：关于页重新排版：概览与优势、语言成分、引用与许可、声明与致谢四页独立滚动；更新提示更紧凑，概览页一屏展示完整优势与链接。",
			"0.1.6：扫描状态提示重新设计为居中停靠的液态玻璃浮岛，位于雷达下方留白区，与雷达中轴对称，不再压在左上角遮挡外圈；新增主题色描边、顶部流光高光、渐变图标与上浮入场动效。",
			"0.1.6：精简扫描提示文案，动作按钮放大至 34px 并统一圆角、图标与排版；窄窗口自动适配宽度，不遮挡本机名称与底部图例。",
			"0.1.5：扫描状态气泡的「重新开启 / 重新扫描」按钮改为相对气泡垂直居中，上下留白一致；左侧文字按内容自动换行并撑开气泡，不再挤压按钮。",
			"0.1.5：项目官网与仓库地址统一为 Lumferry（github.com/20200505-1/Lumferry），关于页、检查更新与下载链接同步更新，旧地址自动跳转。",
			"0.1.4：扫描状态气泡中的扫描图标改为垂直居中，上下留白一致；「重新开启 / 重新扫描」按钮加大至 30px 高、11.5px 字号，更醒目易点。",
			"0.1.3：雷达扫描同心圆与「本机」、附近设备圆球精准同心；窗口或侧栏尺寸变化后自动重算布局，始终保持居中。",
			"0.1.3：扫描状态提示改为带柔光与入场动效的对话气泡，位于雷达上方留白区、不遮挡设备，并可直接一键重新开启扫描或重新扫描。",
			"0.1.3：本机与附近直传设备（LocalSend / 华为分享）的圆球、光晕与选中光环跟随主题色切换；旧款 SMB 设备保留琥珀色以便区分。",
			"0.1.3：LocalSend 兼容弹层新增「对方还没装 LocalSend？」下载入口与优势说明，可一键打开官网或 GitHub 发布页。",
			"0.1.2：品牌统一升级为「光埠快传・Lumferry」，界面、托盘、网页互传页、关于页、官网与文档全部换新；旧名“光束传送 / LinkBeam”仅作为兼容别名保留。",
			"0.1.2：默认接收文件夹改为「光埠快传」，原「光束传送」目录及其中已收文件保持原样、不删除；安装位置、用户配置与身份密钥保持不变。",
			"0.1.2：保留旧版更新链路、兼容环境变量与主程序文件名，0.1.1 用户可增量升级到 0.1.2。",
			"0.1.1：设置页新增「关于与更新」，集中展示版本、语言成分、第三方引用方案、许可证、优势、免责声明与特别感谢。",
			"0.1.1：新增检查更新与 LBPATCH1 增量更新：优先下载二进制差异补丁，校验 SHA-256 后覆盖主程序并自动重启。",
			"0.1.1：更新仅替换主程序，安装目录、用户配置、保存位置、身份密钥与已收到的文件保持不变；更新日志不含任何设备或文件隐私。",
			"0.1.1：全局界面动效统一升级（页面切换、卡片入场、按钮反馈、设置弹层、主题过渡），并遵循系统“减少动态效果”设置。",
			"0.1.1：设置页进一步加宽，新增关于与更新面板；修复若干视觉细节并统一浅色液态玻璃质感。",
		},
	}
}

func (a *uiApp) aboutRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/about", a.handleAbout)
	mux.HandleFunc("/api/open-url", a.handleOpenURL)
	mux.HandleFunc("/api/update/check", a.handleUpdateCheck)
	mux.HandleFunc("/api/update/apply", a.handleUpdateApply)
	mux.HandleFunc("/api/update/state", a.handleUpdateState)
	mux.HandleFunc("/api/update/restart", a.handleUpdateRestart)
	mux.HandleFunc("/assets/donate-alipay.jpg", serveEmbeddedImage(donateAlipayJPG, "image/jpeg"))
	mux.HandleFunc("/assets/donate-wechat.png", serveEmbeddedImage(donateWechatPNG, "image/png"))
}

// serveEmbeddedImage 返回内嵌的捐赠收款码图片；仅允许 GET/HEAD。
func serveEmbeddedImage(data []byte, contentType string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "GET only", http.StatusMethodNotAllowed)
			return
		}
		if len(data) == 0 {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Cache-Control", "public, max-age=86400")
		_, _ = w.Write(data)
	}
}

// handleOpenURL 用系统默认浏览器打开 https 链接（关于页里的仓库、许可证等外链）。
// 只接受 https，避免本地接口被当成任意命令/协议启动器。
func (a *uiApp) handleOpenURL(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		URL string `json:"url"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": "请求格式错误"})
		return
	}
	raw := strings.TrimSpace(body.URL)
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		writeJSON(w, map[string]any{"ok": false, "error": "只允许打开 https 链接"})
		return
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", u.String())
	case "darwin":
		cmd = exec.Command("open", u.String())
	default:
		cmd = exec.Command("xdg-open", u.String())
	}
	if err := cmd.Start(); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": "无法打开浏览器：" + err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

func (a *uiApp) handleAbout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, a.aboutPayload())
}
