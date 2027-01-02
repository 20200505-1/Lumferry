# 第三方组件、引用方案与许可声明

**光埠快传 · Lumferry v0.1.11**  
Copyright (c) 2026 Lumferry contributors

本文件逐项说明 Lumferry 引用、改写、链接、内嵌或参考的第三方项目、版本、许可证、对应源码位置与修改情况。除另有说明外，本仓库中的第三方许可证全文位于 [`LICENSES/`](LICENSES/)，本项目的整体许可证全文位于 [`LICENSE`](LICENSE)。

> 本软件整体按 **GPL-3.0-only** 分发。以下声明不改变各组件自身许可证；如本文件与许可证正文不一致，以许可证正文为准。

---

## 1. 本项目许可证

| 项目 | 内容 |
| --- | --- |
| 名称 | 光埠快传 / Lumferry |
| 版本 | 0.1.11（Windows x64 免安装单文件） |
| 许可证 | GNU General Public License v3.0 only（SPDX：`GPL-3.0-only`） |
| 许可证全文 | [`LICENSE`](LICENSE)、[`LICENSES/GPL-3.0-only.txt`](LICENSES/GPL-3.0-only.txt) |
| 对应源码 | 本仓库 `go/`、`scripts/`、`tools/` 目录（与发布二进制相同版本标签） |
| 版权 | Copyright (c) 2026 Lumferry contributors |
| 担保 | 无任何明示或默示担保，按“现状”提供 |

由于本项目参考并改写了 GPL-3.0-only 的华为分享协议实现（anDrop、NekoDrop 的 `nekodrop-huaweishare` 组件），本项目整体以 GPL-3.0-only 发布，并公开完整对应源码。

---

## 2. 华为分享协议实现参考（GPL-3.0-only）

### 2.1 anDrop

| 字段 | 内容 |
| --- | --- |
| 项目 | anDrop |
| 上游地址 | <https://github.com/TakeruF/androp> |
| 版权 | Copyright (c) 2026 anDrop contributors |
| 许可证 | GPL-3.0-only（全文见 [`LICENSES/GPL-3.0-only.txt`](LICENSES/GPL-3.0-only.txt)） |
| 引用方式 | 作为华为分享局域网协议事实来源与实现参考：CoAP/UDP 5684 发现、RSA 身份、AES-GCM 握手、DFile 文件传输、SMB 共享至电脑兼容思路 |
| 本项目对应文件 | `go/discovery.go`、`go/identity.go`、`go/handshake.go`、`go/dfile.go`、`go/receive.go`、`go/send.go`、`go/wire.go`、`go/smb.go`、`go/smbcli.go`、`go/ntlm.go`、`go/handshake.go` 等 |
| 是否复制源码 | 否。协议逻辑改写为 Go 实现，未内嵌 anDrop 的 Python / 脚本源码或图标素材 |
| 修改说明 | 按 Windows 单文件 Go 服务架构重写，合并多网卡并行、投屏、网页互传与桌面界面；具体协议字段与流程以公开研究资料为准 |

### 2.2 NekoDrop · `nekodrop-huaweishare` 与 `win_compat.py`

| 字段 | 内容 |
| --- | --- |
| 项目 | NekoDrop |
| 上游地址 | <https://github.com/zheznanohana/nekodrop> |
| 使用组件 | `nekodrop-huaweishare` Rust 参考实现与 `win_compat.py` Windows 兼容适配 |
| 版权 | Copyright (c) 2026 anDrop contributors 等 NekoDrop 贡献者 |
| 许可证 | 所使用组件为 **GPL-3.0-only**；NekoDrop 主项目 README / 许可说明中主项目为 GPL-2.0，本项目**未使用**主项目 GPL-2.0 代码 |
| 引用方式 | 参考并移植 `discovery.rs`、`dfile.rs`、`files.rs`、`handshake.rs`、`identity.rs`、`receive.rs`、`send.rs`、`wire.rs` 等模块的协议流程与边界处理；Windows 兼容逻辑参考 `win_compat.py` |
| 本项目对应文件 | `go/discovery.go`、`go/dfile.go`、`go/smb.go`、`go/ntlm.go`、`go/wire.go`、`go/receive.go`、`go/send.go`、`go/smbcli.go`、`go/handshake.go`、`go/autostart_windows.go` 等 |
| 是否复制源码 | 否。全部移植并改写为 Go 实现，仓库不包含 NekoDrop 源码或二进制 |
| 修改说明 | 将 Rust 协议逻辑移植到 Go，补充 Windows 路径处理、多网卡广播、取消/超时与本地 UI 状态同步 |

---

## 3. 内嵌 / 链接的第三方组件

### 3.1 Genymobile scrcpy — `scrcpy-server.jar` v3.1

| 字段 | 内容 |
| --- | --- |
| 上游地址 | <https://github.com/Genymobile/scrcpy> |
| 版本 | scrcpy v3.1 |
| 版权 | Copyright (c) 2018 Genymobile |
| 许可证 | Apache License 2.0（全文见 [`LICENSES/Apache-2.0.txt`](LICENSES/Apache-2.0.txt)） |
| 本项目位置 | `go/assets/mirror/scrcpy-server.jar.gz`（gzip 封装的内嵌资源） |
| 引用方式 | 首次投屏时由本软件解压到当前用户数据目录，由 ADB 启动于手机/鸿蒙 4.0 设备端；电脑端采集、解码与鼠标控制为自研 Go 服务 + 浏览器 WebCodecs，不调用 `scrcpy.exe`、SDL 或 FFmpeg |
| 修改情况 | **原版 jar 未经修改**（仅 gzip 打包） |
| 对应源码 | 上游项目对应 tag `v3.1` 的 `server/` 源码（见上游地址与 Release 归档） |

### 3.2 Android Debug Bridge（platform-tools 37.0.3）

| 字段 | 内容 |
| --- | --- |
| 上游地址 | <https://developer.android.com/tools/releases/platform-tools> |
| 版本 | platform-tools 37.0.3（`adb version` 1.0.41 / 37.0.3-16887417） |
| 版权 | Copyright (c) Google LLC |
| 许可证 | Apache License 2.0（全文见 [`LICENSES/Apache-2.0.txt`](LICENSES/Apache-2.0.txt)） |
| 本项目位置 | `go/assets/mirror/adb.exe.gz`、`go/assets/mirror/AdbWinApi.dll.gz`、`go/assets/mirror/AdbWinUsbApi.dll.gz` |
| 引用方式 | gzip 内嵌，首次投屏时解压到当前用户数据目录并调用，用于 USB / 无线调试、端口转发与安装 scrcpy-server |
| 修改情况 | **原版二进制未经修改**（仅 gzip 打包） |

### 3.3 LocalSend 协议 v2

| 字段 | 内容 |
| --- | --- |
| 上游地址 | <https://github.com/localsend/localsend> |
| 协议 | LocalSend Protocol v2（HTTPS 发现、设备注册、上传会话、文本消息） |
| 版权 | Copyright (c) LocalSend contributors |
| 许可证 | Apache License 2.0（全文见 [`LICENSES/Apache-2.0.txt`](LICENSES/Apache-2.0.txt)） |
| 引用方式 | 依据公开协议独立实现 Go 兼容端，位于 `go/localsend.go`；未链接 LocalSend 源码、未内嵌其客户端 |
| 修改情况 | 独立 Go 实现，兼容「闪传联盟」设备发现与文件传输；不影响 LocalSend 自身许可 |

### 3.4 go-webview2

| 字段 | 内容 |
| --- | --- |
| 上游地址 | <https://github.com/jchv/go-webview2> |
| 版本 | `v0.0.0-20260205173254-56598839c808`（`go.mod` 固定） |
| 版权 | Copyright (c) 2020 John Chadwick；部分 Copyright (c) 2017 Serge Zaitsev |
| 许可证 | MIT License（全文见 [`LICENSES/MIT-go-webview2.txt`](LICENSES/MIT-go-webview2.txt)） |
| 引用方式 | 链接进 exe，用于 Win32 原生窗口与 WebView2 宿主（`go/desktop_windows.go` 等） |
| 修改情况 | 未修改依赖源码 |

### 3.5 go-winloader

| 字段 | 内容 |
| --- | --- |
| 上游地址 | <https://github.com/jchv/go-winloader> |
| 版本 | `v0.0.0-20250406163304-c1995be93bd1`（间接依赖） |
| 版权 | Copyright (c) 2021 John Chadwick |
| 许可证 | ISC License（全文见 [`LICENSES/ISC-go-winloader.txt`](LICENSES/ISC-go-winloader.txt)） |
| 引用方式 | 作为 go-webview2 的间接依赖链接进 exe，负责 Win32 动态库与内嵌资源加载 |
| 修改情况 | 未修改依赖源码 |

### 3.6 go-qrcode

| 字段 | 内容 |
| --- | --- |
| 上游地址 | <https://github.com/skip2/go-qrcode> |
| 版本 | `v0.0.0-20200617195104-da1b6568686e`（`go.mod` 固定） |
| 版权 | Copyright (c) 2014 Tom Harwood |
| 许可证 | MIT License（全文见 [`LICENSES/MIT-go-qrcode.txt`](LICENSES/MIT-go-qrcode.txt)） |
| 引用方式 | 链接进 exe，本地生成网页互传二维码（`/api/web/qr`），不请求第三方二维码服务 |
| 修改情况 | 未修改依赖源码 |

### 3.7 Go 编程语言与标准库

| 字段 | 内容 |
| --- | --- |
| 上游地址 | <https://go.dev/> |
| 版本 | 开发与发布构建使用 Go 1.27.4 工具链；`go/go.mod` 声明 `go 1.26.0` |
| 版权 | Copyright 2009 The Go Authors |
| 许可证 | BSD-3-Clause（全文见 [`LICENSES/BSD-3-Clause-golang.txt`](LICENSES/BSD-3-Clause-golang.txt)） |
| 引用方式 | Go 运行时与标准库链接进 exe |

### 3.8 golang.org/x 模块

| 模块 | 版本 | 状态 | 许可证 |
| --- | --- | --- | --- |
| `golang.org/x/crypto` | v0.62.0 | 实际编译进 exe（curve25519、nacl/box、nacl/secretbox、blake2b 等） | BSD-3-Clause（[`LICENSES/BSD-3-Clause-golang.txt`](LICENSES/BSD-3-Clause-golang.txt)） |
| `golang.org/x/sys` | v0.51.0 | 实际编译进 exe（windows、registry、cpu） | BSD-3-Clause（同上） |
| `golang.org/x/net` | v0.65.0 | 模块依赖图解析版本（标准库内含 vendored 版本） | BSD-3-Clause（[`LICENSES/BSD-3-Clause-golang-net.txt`](LICENSES/BSD-3-Clause-golang-net.txt)） |
| `golang.org/x/term` | v0.49.0 | 模块依赖图解析版本，未实际链接进 exe | BSD-3-Clause（[`LICENSES/BSD-3-Clause-golang-term.txt`](LICENSES/BSD-3-Clause-golang-term.txt)） |
| `golang.org/x/text` | v0.45.0 | 模块依赖图解析版本（标准库内含 vendored 版本） | BSD-3-Clause（[`LICENSES/BSD-3-Clause-golang-text.txt`](LICENSES/BSD-3-Clause-golang-text.txt)） |

版权：Copyright 2009 The Go Authors。

### 3.9 TweetNaCl.js v1.0.3

| 字段 | 内容 |
| --- | --- |
| 上游地址 | <https://github.com/dchest/tweetnacl-js> |
| 版本 | v1.0.3 |
| 版权 / 作者 | Dmitry Chestnykh（dchest） |
| 许可证 | The Unlicense（公有领域，全文见 [`LICENSES/Unlicense-tweetnacl-js.txt`](LICENSES/Unlicense-tweetnacl-js.txt)） |
| 本项目位置 | `go/webshare_nacl.js`（gzip/内容内嵌为手机网页互传页脚本） |
| 引用方式 | 官方压缩版，未修改算法；用于 LB-E2E v1 端到端加密的 X25519 密钥交换与 XSalsa20-Poly1305 加密，密钥仅在浏览器与电脑内存中 |
| 修改情况 | 未修改算法；仅作为静态资源内嵌 |

### 3.10 Microsoft Edge WebView2 Runtime

| 字段 | 内容 |
| --- | --- |
| 提供商 | Microsoft Corporation |
| 上游地址 | <https://developer.microsoft.com/microsoft-edge/webview2/> |
| 许可证 | Microsoft 专有许可（不随本软件分发） |
| 引用方式 | 本软件仅调用系统已安装的 WebView2 Runtime 渲染桌面界面；未打包其二进制文件 |
| 说明 | Windows 11 与多数 Windows 10 系统已内置；缺失时需用户自行安装微软官方运行时 |

### 3.11 winres v0.3.1（仅构建期，不随软件分发）

| 字段 | 内容 |
| --- | --- |
| 上游地址 | <https://github.com/tc-hib/winres> |
| 版本 | v0.3.1 |
| 版权 | Copyright (c) 2021 Thomas Combeléran |
| 许可证 | ISC / 0BSD 风格许可（全文见 [`LICENSES/ISC-winres.txt`](LICENSES/ISC-winres.txt)） |
| 使用位置 | `tools/verinfo/main.go`，仅在构建时生成 Windows 版本资源 `go/rsrc_windows_amd64.syso`（包含图标、版本号 0.1.11.0、版权说明） |
| 是否随 exe 分发 | 否（仅生成资源，不包含 winres 代码） |

### 3.12 BLE 辅助工具 `blewatch`

| 字段 | 内容 |
| --- | --- |
| 源码位置 | `tools/blewatch/blewatch.cs`（本项目原创，C#，.NET Framework `System.Management` 查询 BLE 广播） |
| 编译产物 | `go/assets/ble/blewatch.exe.gz`（gzip 内嵌） |
| 许可证 | 与本项目一致：GPL-3.0-only |
| 用途 | 补充读取附近 BLE 广播中的设备名与厂商信息，仅用于品牌识别，不连接外设、不参与分享协议 |


---

## 3.4 小米互联轻量版 mi-hyperconnect-lite（MIT，基于上游源码裁剪重编译的可选组件）

| 字段 | 内容 |
| --- | --- |
| 项目 | mi-hyperconnect-lite v2.7.0（基于上游 MIT 源码裁剪重编译为 Windows x64 无界面后台引擎，headless-lite） |
| 上游地址 | <https://github.com/Aurum807/mi-hyperconnect-lite> |
| 版权 | Copyright (c) 2026 Aurum807 |
| 许可证 | MIT（全文见 [`LICENSES/MIT-mi-hyperconnect-lite.txt`](LICENSES/MIT-mi-hyperconnect-lite.txt)，并随内嵌包附带） |
| 引用方式 | 将基于上游 v2.7.0 源码裁剪重编译的 `mi-hyperconnect.exe`（仅保留无界面 `--daemon` 宿主及协议核心）与 `LICENSE`、`THIRD_PARTY_NOTICES.md` 打包为 `go/assets/mi-hyperconnect-win64.zip`（默认关闭的可选内置插件）；用户启用后按需释放到 `%LOCALAPPDATA%\Lumferry\tools\mi-hyperconnect`，以无界面后台进程运行，通过其本地认证 IPC 把设备发现、扫码登录、文件发送、接收确认与妙享投屏接入光埠快传自己的界面；不打开独立窗口 |
| 本项目对应文件 | `go/mihc.go`、`go/mihc_bridge.go`、`go/mihc_windows.go`、`go/mihc_other.go`、`go/web/index.html`、`go/about.go` |
| 修改说明 | 基于上游 v2.7.0 MIT 源码裁剪重编译：移除 `eframe`/`egui` 界面、托盘、原生弹窗、独立窗口、更新器、右键发送与开机自启写入，仅保留 `--daemon`、协议核心、扫码登录、设备发现、MiShare 收发、妙享投屏与手机扩展；新增本地认证 IPC 事件 `ReceiveOffer` 与命令 `RespondReceiveOffer`，把小米设备来文件的接收确认请求交给光埠快传自有弹窗，并始终向宿主转发入站 `TransferUpdated`（接收进度/结果）；上游 60 秒超时与拒绝/接收语义保持不变；发布包内附修改说明。其余集成通过 `UpdateConfig` 把设备名称/接收目录同步给引擎，并强制关闭其托盘、弹窗、右键菜单与自启 |
| 数据说明 | 小米账号凭据、配置与日志由该组件保存在 `%APPDATA%\aurum807\mi-hyperconnect-lite` / `%LOCALAPPDATA%\aurum807\mi-hyperconnect-lite`，不经过光埠快传；停用插件会停止引擎并删除释放目录，保留本机账号数据 |
## 4. 协议与设计参考（未复制代码）

| 名称 | 地址 | 说明 |
| --- | --- | --- |
| LocalSend Protocol | <https://github.com/localsend/protocol> | 参考公开协议字段与 HTTPS 上传流程，独立实现 `go/localsend.go` |
| scrcpy 协议文档 | <https://github.com/Genymobile/scrcpy/blob/master/doc/develop.md> | 参考设备端服务通信协议，独立实现 Go 客户端与 WebCodecs 前端 |
| Android platform-tools | <https://developer.android.com/tools/releases/platform-tools> | 使用原版二进制 |
| 小幕 Xiaomu（官网与仓库） | <https://arixbit.github.io/xiaomu-desktop/> · <https://github.com/arixbit/xiaomu-desktop> | **仅参考官网页面结构（Hero → 特性 → 界面 → 下载 → 说明）与产品呈现方式**；本项目官网为独立设计与实现，未复制其代码、文案、截图或素材 |
| 华为分享 / 小米互传 / OPPO 互传 / vivo 互传 / 荣耀信任环 | — | 仅通过公开协议事实、设备广播与网络发现实现兼容或识别；不包含厂商闭源代码、SDK 或私有密钥，与各厂商无关联或背书关系 |

---

## 5. 许可证文本索引

| 文件 | 覆盖组件 |
| --- | --- |
| [`LICENSE`](LICENSE) / [`LICENSES/GPL-3.0-only.txt`](LICENSES/GPL-3.0-only.txt) | 本项目、anDrop、NekoDrop `nekodrop-huaweishare` / `win_compat.py`、`blewatch` |
| [`LICENSES/Apache-2.0.txt`](LICENSES/Apache-2.0.txt) | Genymobile scrcpy、Android Debug Bridge、LocalSend 协议实现 |
| [`LICENSES/MIT-go-webview2.txt`](LICENSES/MIT-go-webview2.txt) | go-webview2 |
| [`LICENSES/ISC-go-winloader.txt`](LICENSES/ISC-go-winloader.txt) | go-winloader |
| [`LICENSES/MIT-go-qrcode.txt`](LICENSES/MIT-go-qrcode.txt) | go-qrcode |
| [`LICENSES/BSD-3-Clause-golang.txt`](LICENSES/BSD-3-Clause-golang.txt) | Go 运行时、`golang.org/x/crypto`、`golang.org/x/sys` |
| [`LICENSES/BSD-3-Clause-golang-net.txt`](LICENSES/BSD-3-Clause-golang-net.txt) | `golang.org/x/net` |
| [`LICENSES/BSD-3-Clause-golang-term.txt`](LICENSES/BSD-3-Clause-golang-term.txt) | `golang.org/x/term` |
| [`LICENSES/BSD-3-Clause-golang-text.txt`](LICENSES/BSD-3-Clause-golang-text.txt) | `golang.org/x/text` |
| [`LICENSES/Unlicense-tweetnacl-js.txt`](LICENSES/Unlicense-tweetnacl-js.txt) | TweetNaCl.js v1.0.3 |
| [`LICENSES/ISC-winres.txt`](LICENSES/ISC-winres.txt) | winres v0.3.1（仅构建期） |
| [`LICENSES/MIT-mi-hyperconnect-lite.txt`](LICENSES/MIT-mi-hyperconnect-lite.txt) | mi-hyperconnect-lite v2.7.0（内嵌可选组件，原样分发） |

---

## 6. 商标与免责声明

- 光埠快传（Lumferry）是独立的第三方开源项目，与华为、荣耀、小米、OPPO、vivo、苹果、Google 等公司无任何隶属、合作、赞助或背书关系。
- “华为分享”“共享至电脑”“小米互传”“OPPO 互传”“vivo 互传”“荣耀信任环”“Android”“Windows”等名称与标识为其各自权利人的商标，仅用于客观说明兼容性、设备识别或运行平台。
- 本仓库不包含任何厂商闭源二进制、SDK、证书或私有密钥；内嵌的第三方组件均保留原版并附许可证。
- 第三方项目的作者与贡献者不对本软件提供担保或技术支持；使用本软件的风险由使用者自行承担。

---

*最后更新：2026-12-26 · 适用于 光埠快传 Lumferry 0.1.11*