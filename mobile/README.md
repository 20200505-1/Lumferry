# 光埠快传手机会员端（Android / HarmonyOS NEXT）

电脑端协议与实现见 `docs/app-collab-protocol.md` 与 `go/appcollab.go`。两份手机会员端源码均按同一协议实现，互相独立。

## 设备形态识别（Android 1.1.6）

- Android `DeviceProfile.kind()` 除 `smallestScreenWidthDp >= 600` 与屏幕像素宽度兜底外，按公开 `Build.MODEL` 识别主流厂商平板：华为 / 荣耀 MatePad / MagicPad 与 W09 / W19 / W29 / W39 / W59 / AL09 / AL19 / AL29 / AL39 后缀，三星 Galaxy Tab `SM-T/X/P`，小米 / Redmi 平板 `RP` 段与 21051191C / 22081283G 等较早型号，OPPO Pad / 一加平板 `OPD####`，vivo Pad / iQOO Pad `PA####` / `iPA####`，realme Pad `RMP####`，联想小新 / YOGA / 拯救者平板 `TB-` / `TB` / `YT-`，亚马逊 Fire HD / Fire Max `KF…WI`，以及带 Pad / Tablet / TAB 的名称；解决部分鸿蒙机型和平板在安卓兼容窗口下把本机默认上报为 `phone` 的问题。
- 电脑端 0.1.20 同步按名称与型号证据校正历史配对记录、附近设备、小米澎湃互联、ADB 投屏、LocalSend 与物理发现设备的形态；ThinkPad / MateBook / MagicBook / RedmiBook / MacBook / Surface / Chromebook 等电脑优先于 Pad 判断，三星手机、vivo / OPPO / 一加 / realme / 联想手机不会误判成平板。

## 设备形态识别（Android 1.1.5）

- Android `DeviceProfile.kind()` 除 `smallestScreenWidthDp >= 600` 外，新增按公开 `Build.MODEL` 识别 MatePad / MediaPad / Pad / Tablet 以及华为平板常见的 W09 / W19 / W29 / W39 / W59 / AL09 / AL19 / AL29 / AL39 型号后缀，并用屏幕像素宽度换算 dp 兜底；解决部分鸿蒙机型在安卓兼容窗口下把 MatePad 平板默认上报为 `phone` 的问题。
- 电脑端 0.1.19 同步按名称与型号证据校正历史配对记录、附近设备、ADB 投屏、LocalSend 与物理发现设备的形态，使雷达圆球、徽标、发送台图标与已配对设备列表一致。

## 手机 / 平板互相直连互传（Android 1.1.4 / HarmonyOS 1.0.6）

- **同协议自研 Lumferry Peer Transfer v1**：Android `PeerNet.java` 与 HarmonyOS `PeerTransfer.ets` 实现同一套协议，连接端口 TCP `53326`；帧格式为 1 字节类型（0=握手明文 JSON、1=E2EE 加密文本、2=E2EE 加密二进制）+ 4 字节大端长度 + 数据。
- **发现与发起**：复用 `LUMFERRY_NEARBY_V1` 匿名附近发现（Android 为 Wi-Fi UDP 53320 + BLE 匿名信标，HarmonyOS 目前为 Wi-Fi UDP）。附近手机 / 平板会出现在发送页「附近的设备」、协同页列表；在发送台选好文件后点一下对方头像，或把文件 / 圆球拖到对方，即可向该设备直发。
- **端到端加密**：复用 E2EE v3（临时 ECDH P-256 → HKDF-SHA256 派生方向独立的 AES-256-GCM 会话密钥）；握手后在加密通道里发送 `offer`（含发送方名称、形态、6 位 SAS 校验码与逐项清单），接收方弹出确认卡片，点「接收」后开始传输，点「忽略」则回 `reject`。不经过服务器，也不上传任何内容。
- **传输内容**：一次可发多个文件（32 KB 分块）、文字消息（接收后复制到剪贴板）与链接；接收方逐渐项回 `item-result`，全部完成后回 `done-ack`；接收前确认，接收中显示进度、速度与剩余时间，重名文件自动加序号（`文件名 (1).ext`），文件保存到「下载/Lumferry」（Android）或应用接收目录（HarmonyOS）。
- **收发密钥一致性**：直连接收方（acceptor）派生盐与 SAS 按「发起方公钥在前、接收方公钥在后」计算，与发起方完全一致；Android 1.1.4 已在 Android 11 模拟器与 Node 模拟对端验证文件 / 文字 / 链接双向加密收发通过。
- **当前边界**：手机 / 平板 TCP 服务端目前只在 App 前台（Activity `onStart` 至 `onStop`）期间监听，接收方 App 完全退到后台或被划掉时收不到直传请求；HarmonyOS 端尚未接入 BLE 匿名信标，且无真机运行验证。

## 附近匿名发现（Android 1.1.0 / 新版 Windows 桌面端）

- 每台设备首次启用时只在本机随机生成独立 ID（界面短 ID `LF-XXXX-XXXX`）与密钥，不读取硬件标识、不上传服务器；Android 保存在应用私有 `SharedPreferences("lumferry_nearby")`、`allowBackup=false`，卸载即删除。Windows 保存在 `%LOCALAPPDATA%\Lumferry\nearby\identity.json`，便携绿色版需删除本机应用数据目录清理。
- Wi-Fi（UDP 53320 的 `LUMFERRY_NEARBY_V1:{v,t,tag,e,proto}`）与 BLE（`0xFFFF` + `4C 46 01` + 8 字节标签）广播 10 分钟轮换的同一个 HMAC 匿名标签，不含名称/型号/平台；同一时间片内两路标签一致，本机合并显示为「Wi-Fi + 蓝牙」。只有安装了光埠快传的设备能识别与后续连接；配对后建立的所有连接仍为 E2EE v3。
- Android 协同页状态卡显示「附近发现 已开启/已关闭 · 蓝牙/Wi-Fi 状态 · 本机 ID」，点击可查看隐私说明、关闭/重新开启附近发现；Android 12+ 首次启动自动申请蓝牙扫描/广播/连接权限，Android 11 及以下由用户开启时申请位置权限（仅用于蓝牙广播扫描，弹窗内有说明）。关闭开关不影响已配对设备连接。
- Windows 配对弹层「附近发现」状态卡显示本机短 ID、Wi-Fi + 蓝牙模式与在线数量；对匿名探测只回最小握手字段，不泄露电脑名/型号/平台；蓝牙不可用时退回仅 Wi-Fi。
- **HarmonyOS 原生端附近匿名发现（1.0.5）**：已接入同一套 `LUMFERRY_NEARBY_V1` 匿名协议（Wi-Fi UDP 53320）。首次启用时只在本机生成随机 16 字节 ID 与 32 字节密钥，存入应用私有 `preferences("lumferry_nearby")`；使用 HarmonyOS Crypto Framework 的 HMAC-SHA256 计算每 10 分钟轮换的匿名标签，只广播标签与手机/平板形态，不含名称、型号、平台或硬件标识。监听 53320 端口并把 Android 手机/平板广播的匿名存在包显示在「附近的设备」与协同页「附近的手机 / 平板（匿名发现，仅展示）」中，点击可查看匿名标签与「仅展示」提示；不改变原有电脑发现、配对与端到端加密协同流程。HarmonyOS 端当前仅用 Wi-Fi 匿名发现，尚未接入 BLE 匿名信标。

## 电脑直发接收确认与进度（Android 1.0.9 / HarmonyOS 1.0.4）

- 电脑端在首页把文件拖到已配对手机圆球，或在发送台选中已配对手机后发送文件时：如果手机正在投屏协同（`/ws/app` 活跃），直接复用当前端到端加密会话发送；否则电脑发出 `purpose:"files"` 的局域网邀请（含 `job`、`count`、`bytes`），等待手机确认最多 120 秒。
- 手机端识别邀请后**不再自动接收**：先弹出居中浅色圆角确认卡片，显示电脑名、文件数、总大小与端到端加密保存说明，提供「接收」「忽略」；点「接收」后才建立 `/ws/transfer` 加密通道，点「忽略」则调用电脑协同端口上的 `POST /api/app/decline`（`{"job":"..."}`），电脑立即结束等待并返回「手机已忽略本次接收」。
- **通知权限申请（Android 1.0.7）**：启动和回到前台检查 `POST_NOTIFICATIONS` 运行时权限（安卓 13+）、系统应用通知开关与 `lumferry_file_offer` 渠道状态；未开启时顶部显示「通知权限未开启，电脑发文件时收不到提醒」提示条和「开启通知」按钮，点击会弹系统运行时权限申请，拒绝/旧系统则弹说明卡片跳系统通知设置（渠道被关时直达渠道设置页）。授权后 Toast 提示并隐藏提示条。
- **配对地址迁移与失效提示（Android 1.0.7–1.0.9）**：收到 `purpose:"files"` 邀请而当前 `ip:port` 没有令牌时，会从本机已有配对记录里打分挑最相近的一条（电脑名完全一致 > 名称互相包含 > 同一台电脑换端口 > 同一 /24 网段换 IP > 端口一致，最近保存优先）复制到新地址并照常弹确认卡片；只要本机有任意配对记录就不再误报“需要重新配对”。若确实一条配对记录都没有，前台弹出「没有与这台电脑的配对记录」说明卡片（按钮为「手机端重新配对」/「忽略」），后台发「配对信息已失效」通知（id 20602），不再静默忽略。点「手机端重新配对」后手机直接连接电脑 `/ws/app` 发起配对（无需在电脑上操作，也不申请录屏），电脑自动弹出 6 位配对码、手机自动弹 6 格输入框；配对成功后保存令牌并自动替换电脑端同一台手机（按 `clientId`/同名同型号）的旧记录。电脑端 `pair-required` 的 `name` 为电脑名，手机已配对卡片显示正确电脑名。运行日志记录收到的文件邀请、配对状态、恢复来源地址和通知权限状态。
- 安卓 1.0.6 起，如果 App 退到后台或锁屏（进程仍在后台运行），不再直接丢弃弹窗：改为发布高优先级系统通知「电脑「设备名」想发送文件」（含文件数、总大小、端到端加密说明与「忽略」「接收」按钮，120 秒过期），同时把邀请保存到待确认存储；点通知主体回到 App 会自动弹出确认卡片，点「接收」直接开始接收并显示进度卡片，点「忽略」调用同一忽略接口并清除通知；回到 App 时也会自动补弹尚未过期的确认卡片。若 App 被从最近任务划掉或系统杀掉进程，邀请监听也会结束，需要重新打开 App。
- 点「接收」后手机弹出进度卡片，实时显示当前文件/第 N 个文件、进度条与百分比、已收大小/总大小、平滑后的速度与剩余时间；支持「后台接收」收起（Android 通知栏持续显示进度、速度与剩余时间），完成后显示「接收完成」、文件数、保存目录、总大小、平均速度与用时，失败时显示原因与「关闭」。
- 手机端无需录屏授权、不切协同页、不启动屏幕采集；Android 保存到 `Download/Lumferry`，HarmonyOS 保存到应用接收目录。15 秒未收到电脑开始发送文件会自动收尾并提示超时。电脑端在手机开始接收后不再受 120 秒确认等待限制，大文件可正常传完。

## 免录屏接收电脑文件（Android 1.0.4 / HarmonyOS 1.0.3，历史实现）

- 电脑端在首页把文件拖到已配对手机圆球，或在发送台选中已配对手机后发送文件时：如果手机正在投屏协同，直接复用当前端到端加密会话发送；否则电脑发出带 `purpose:"files"` 的局域网邀请，手机凭已保存的配对令牌回连 `/ws/transfer` 并通过端到端加密通道接收全部文件。
- 手机端识别该邀请后**不会弹出录屏授权、不会切换到协同页、不会启动屏幕采集**，只提示正在接收文件并在后台完成接收（Android 保存到 `Download/Lumferry`），收到 `files-done` / `files-error` 后自动断开临时连接并结束前台服务/状态，不影响原有协同状态；15 秒未开始收文件会自动收尾。
- 如手机未安装含该逻辑的新版客户端，电脑端会等待约 25 秒后提示检查手机端版本与同一 Wi-Fi 连接。

## 目录

- `android/`：Android 5.0+（API 26+）纯 Java 工程，零第三方依赖，适用于 Android 手机与鸿蒙 4.x 兼容 APK。
- `harmony/`：HarmonyOS NEXT（API 12+）ArkTS + Native C++ 工程，DevEco Studio 5.0+ 打开。

## Android 构建

1. 使用 Android Studio（Hedgehog 或更新）打开 `mobile/android`，或在装有 JDK 17 + Android SDK 34 的机器执行：

   ```powershell
   cd mobile/android
   gradle assembleDebug
   ```

   产物：`mobile/android/app/build/outputs/apk/debug/app-debug.apk`。

2. 安装到手机后打开「光埠快传」：首页只有一张「协同电脑」大卡片和独立的「链接互传」卡片，运行日志默认折叠。
   - 已配对过的电脑会出现在「已配对电脑 · 一键连接」列表；直接点击「一键连接」即可免配对重连（Android 首次需允许录屏授权弹窗）。
   - 首次连接点「扫描同一局域网内的电脑」或手动输入 `电脑IP:53319`；选择电脑 → 建议先点「开启电脑控制（无障碍设置）」，在系统无障碍列表开启「光埠快传 · 电脑远程控制」返回。
   - 点「开始协同（共享屏幕）」，在系统弹窗允许录屏；保持前台服务通知存在即可。电脑端首页也会把已配对手机显示为可拖拽圆圈，拖到本机圆圈即可反向呼叫已在前台/后台运行的光埠快传。
   - **首次连接配对**：电脑端会自动弹出 6 位配对码（同时在电脑「投屏」页顶部显示），手机端弹出居中大号 6 格配对码输入卡片；支持直接输入或粘贴 6 位数字，确认后完成配对。配对码 2 分钟有效、输错 5 次作废；成功后自动记住这台电脑，下次连接或电脑发起呼叫时免配对直连，断线会自动退避重连。
   - **端到端加密**：双端 App 协同（协议 v3）全程使用临时 ECDH P-256 + HKDF-SHA256 + AES-256-GCM 加密，配对码、令牌、投屏画面、鼠标/键盘/触控操作、剪贴板、链接和文件都会加密；状态栏显示「端到端加密」。手机端 App 需要更新到 v3 版本，旧版会被电脑端拒绝并提示更新。

### Android 权限与能力说明

- 屏幕采集：`MediaProjection` + `MediaCodec` Surface 输入 H.264（短边 720、按屏幕比例取偶数、8 Mbps、30 fps、1 秒关键帧）。
- 鼠标/键盘：`ControlAccessibilityService`（`dispatchGesture` + `performGlobalAction` + `ACTION_SET_TEXT`/粘贴）。触控在手指抬起时整条路径提交，拖动为一次连续手势。
- 剪贴板：电脑 → 手机通过 `ClipboardManager.setPrimaryClip` 写入；手机 → 电脑通过 `OnPrimaryClipChangedListener` 监听变化回传。Android 10+ 系统限制后台读取剪贴板，若个别机型无法回传，回到 App 前台后再复制一次即可。
- 文件：电脑拖入的文件保存到「下载/Lumferry」（Android 10+ 使用 MediaStore，不申请存储权限；旧系统回退应用下载目录）。
- 网址链接互传：App 内「③ 链接互传」支持粘贴/读取剪贴板链接、发送到电脑、查看最近收发记录并一键打开或复制；其他 App 里分享文本（如微信文章、浏览器链接）也可选择「光埠快传」，自动提取其中链接并发送。
- 前台服务类型 `mediaProjection`，Android 13+ 需要通知权限；连接断开后自动指数退避重连（2s → 4s → 8s → 15s）。

## HarmonyOS NEXT 构建

1. 用 DevEco Studio 5.0+ 打开 `mobile/harmony`，Sync 后 Build → Build Hap(s)/APP(s)。
   - 需要 API 12（HarmonyOS 5.0.0）及以上 SDK；`entry/build-profile.json5` 已配置 `externalNativeOptions` 编译 `entry/src/main/cpp/lumferry_capture` 原生库。
   - 真机运行前在 DevEco 中配置自动签名。
2. 打开应用后首页是一张「协同电脑」大卡片 + 独立的「链接互传」卡片，运行日志默认折叠可展开；扫描或手动地址连接电脑后点「开始协同（共享屏幕）」，系统会弹出屏幕录制授权。已配对电脑会列在「已配对电脑 · 一键连接」中，支持后台 UDP 53321 邀请监听（电脑首页拖拽已配对手机即可呼起协同）、断线指数退避自动重连（最长 15 秒）以及 `MULTI_DEVICE_CONNECTION` 长时任务前台保活。应用打开期间同时通过 UDP 53320 广播匿名存在包并监听附近 Android 手机/平板，互相发现后会显示在「附近的设备」与协同页的附近设备列表中。
3. 首次连接时电脑端显示 6 位配对码，手机端弹出居中大号 6 格配对码输入卡片（支持直接输入或粘贴 6 位数字），确认后完成配对；配对成功后令牌与电脑名称存入应用偏好设置，后续连接免配对（电脑端解除配对后需重新配对）。
4. 打开「设置 → 辅助功能 → 无障碍 → 光埠快传 · 电脑远程控制」后，电脑端可点击、滑动、返回/主页/多任务/通知栏。

### HarmonyOS NEXT 能力说明

- 屏幕采集：原生 C++ 使用 `OH_AVScreenCapture`（Surface 模式）+ `OH_VideoEncoder`（`video/avc`）输出 Annex-B H.264，经 N-API 线程安全回调送到 ArkTS，再按协议二进制帧发送给电脑。
- 远程控制：通过 `AccessibilityExtensionAbility` 的 `AccessibilityExtensionContext.injectGesture` 注入手势；返回/主页/多任务/通知栏通过边缘或底部手势路径模拟。该接口在 API 12 标记为废弃但仍可用，若后续 SDK 移除，需改用系统输入注入或保留无障碍手势方案。
- 文本输入：电脑发来的文字写入系统剪贴板并提示长按粘贴（鸿蒙普通应用无法直接向其他应用输入框注入文本）。
- 文件：保存到应用沙箱 `filesDir/received/`，界面与日志显示完整路径；如需保存到公共「下载」，可在后续版本接入系统文件选择器或文件共享扩展。
- 网址链接互传：界面内置「③ 链接互传」卡片，可输入/读取剪贴板链接并发送给电脑，收到的链接可一键调用系统浏览器打开或复制。
- 局域网扫描（适配鸿蒙 7 等多网络并存环境）：`connection.getAllNets()` 枚举网络，筛选 `BEARER_WIFI` / `BEARER_ETHERNET`，读取 `linkAddresses` 计算子网定向广播地址，并通过 `handle.bindSocket(udp)` 为每个局域网网络绑定独立 UDP 套接字；同时发送 `255.255.255.255` 与定向广播，无可用绑定网络时回退默认套接字。
- 建议协同期间保持应用在前台或允许后台运行；不同厂商/系统版本对后台网络与屏幕采集策略可能不同。

## 验证状态

- 电脑直发确认与进度（Android 1.0.5 / HarmonyOS 1.0.4）：Go 全量测试通过（含 `TestHandleAppDeclineAbortsPendingSend`、`TestAppCollabMuxExposesDecline` 验证忽略接口在协同端口可用并立即结束等待）。Android 1.0.5 已在 Android 11 模拟器上真实联调：收到 `purpose:"files"` 邀请时弹出确认卡片（不自动接收）；点「接收」后进度卡片实时显示文件名、已收大小/总大小、百分比、约 8.9 MB/s 的速度与剩余时间，完成后显示「接收完成」、总大小、平均速度与用时，150 MB 测试文件完整落盘；点「忽略」时手机向协同端口发出 `POST /api/app/decline`，电脑端立即返回「手机已忽略本次接收」。HarmonyOS 1.0.4 已通过 `assembleHap` 编译（未签名 HAP），尚未在鸿蒙真机运行验证。
- 安卓后台接收提醒（Android 1.0.6）：Android 11 模拟器按 HOME 切到后台后发送文件邀请，系统出现高优先级通知（渠道 `lumferry_file_offer`、ID 20601，含「忽略」「接收」两个操作）；点通知回到 App 自动弹出确认卡片并清除通知；通过通知「接收」动作直接开始并完成接收（电脑端 `/api/app/send` 返回成功，手机显示「接收完成」）；通过通知「忽略」动作触发广播后通知清除。真机锁屏通知、通知权限被拒场景与鸿蒙端后台提醒尚未实测。
- 通知权限与配对恢复（Android 1.0.7）：Android 11 模拟器上通知正常时不显示提示条；模拟电脑地址变化（旧令牌 `10.0.0.9:53319`，实际邀请来自 `127.0.0.1:41256`）时令牌自动迁移且弹出确认卡片；清空配对后前台弹「没有与这台电脑的配对记录」卡片，后台发 id=20602 的配对失效通知；恢复配对后后台邀请仍发 id=20601 通知。系统通知关闭时的提示条/引导弹窗与运行权限申请未在模拟器直接核对。
- 多配对记录恢复（Android 1.0.8）：Android 11 模拟器预置两条配对记录（`127.0.0.1:49999/Old-PC-A` 与 `192.168.1.50:53319/Other-PC`），从 `127.0.0.1:41256` 发来名称为 `DESKTOP-652RNUF-PC` 的邀请，成功选中同网段旧回环令牌并复制到 `127.0.0.1:41256`，正常弹确认卡片，不再误报重新配对。
- 手机端一键重新配对（Android 1.0.9 + 新版桌面端）：Android 11 模拟器清空配对记录后收到文件邀请 → 点「手机端重新配对」→ 手机自动弹「输入配对码」、电脑 `/api/app/pairs` 自动出现 6 位配对码（未在电脑上做任何点击操作）→ 输入后手机显示「配对成功 · 已记住这台电脑，可直接发送」与已配对卡片、正确显示电脑名 `DESKTOP-652RNUF-PC`；令牌保存到 `127.0.0.1:41256`，电脑端已配对列表从 3 条旧/新记录收敛为 2 台（模拟器旧记录被替换、真实手机保留），随后再发邀请直接弹正常确认卡片。测试中发现并修复了主线程 `MiniWs.close()` 导致的 `NetworkOnMainThreadException`，复测日志无崩溃。
- 拖放直传与已配对手机收文件（Android 1.0.4 / HarmonyOS 1.0.3）：电脑端 Go 测试 `TestHandleAppSendDeliversViaTransferWS`、`TestHandleAppSendRejectsUnpaired` 通过，桌面端与安卓模拟器已跑通「发送台选中已配对手机 → 文件拖到该手机圆球 → 电脑上传并加密发出邀请 → 手机免录屏回连 `/ws/transfer` 接收并保存到 `Download/Lumferry` → 界面目标卡显示已送达」；鸿蒙端仅完成 `assembleHap` 编译验证，未在真机运行。
- 协同协议 v3（端到端加密）：电脑端 Go 测试已覆盖加密握手/解密往返、密文与 nonce 篡改拒绝、握手后明文拒绝并断开、SAS 双语端一致，以及完整配对/文件/剪贴板/控制流程；并用真实电脑服务 + 无头浏览器 + 独立 Node 加密端跑通端到端（配对横幅、配对码解密一致、`welcome.e2ee=true`、卡片显示「端到端加密」、令牌重连、解除配对、取消配对，无 console 报错）。Android `E2ee.java` 已通过 JDK 与 Go 端的双向加解密互通测试，并重新 `assembleDebug` 通过；HarmonyOS `E2ee.ets` 已重新 `assembleHap` 编译通过；两端真机上的 ECDH/AES-GCM 运行时行为尚未实测（HarmonyOS 加密 API 为纯 SDK 编译验证）。
- 协同协议 v2（首次配对码 + 信任令牌自动重连）：电脑端已完成 Go 测试（错误重试、令牌复用、取消配对、解除配对、持久化重载、最大尝试次数锁定），并用真实电脑服务 + 无头浏览器 + 模拟手机 WebSocket 完成端到端验证（配对横幅/弹窗、6 位配对码、配对成功自动进入实时投屏页、带令牌重连免配对、解除配对后令牌失效、取消配对、1292 与 1160 宽度布局）。Android 工程已重新 `assembleDebug` 通过，HarmonyOS 工程已重新 `assembleHap` 编译通过；两端新增的配对码输入弹窗、令牌偏好存储与自动重连逻辑尚未在真机/模拟器上实际运行验证。
- 电脑端：`go vet ./...`、`go test ./...`（包括 `TestAppCollabFullFlow` 等端到端协议测试）已通过。
- Android 工程：已在本机用 JDK 17 + Gradle 8.7 + Android SDK 34 编译通过（`gradle assembleDebug`），含网址链接互传的新产物为 `mobile/dist/Lumferry-1.0.0-debug.apk`（打包名 `com.lumferry.app`，版本 1.0.0，minSdk 26 / targetSdk 34，v2 签名校验通过）。已在 Android 11（API 30）模拟器上安装并完成与电脑端的真实联调：手动地址连入电脑、MediaProjection 录屏授权、720×1280 H.264 持续推流（电脑端 `/api/state` 显示 `state=streaming`、`platform=android`、`codec=avc1.42C029`），以及电脑推送文件到模拟器 `Download/Lumferry/协同测试.txt` 落盘成功。模拟器无局域网网卡，联调通过 `adb reverse tcp:53319 tcp:53319` + `127.0.0.1:53319` 完成；真机场景直接填电脑局域网 IP 或在 App 内扫描。网址链接互传已通过电脑端 WebSocket 联调（手机发链接 → 电脑历史记录、电脑发链接 → 手机收到 `link` 帧），并在 Android 11（API 30）模拟器上完成真实双向实测：模拟器 App 连入电脑后发送链接成功写入电脑历史，电脑发来的链接在 App 内显示为绿色卡片并提供「打开」「复制」按钮。尚未在真实手机上测试触摸反控、剪贴板与系统分享面板。
- HarmonyOS 工程：最新双端配对版本已改用本机 DevEco Studio 自带的 hvigor 6.26.22 与 API 26 SDK 编译通过，产出未签名包 `mobile/dist/Lumferry-1.0.0-unsigned.hap`（约 2.0 MB，包含多网卡定向广播扫描修复与配对码认证/令牌自动重连）。构建需先配置 `DEVECO_SDK_HOME`（DevEco Studio 自带 `sdk`）、`JAVA_HOME`（DevEco Studio 自带 `jbr`），并确保 `hvigorw` 能解析到 `@ohos/hvigor` 与 `@ohos/hvigor-ohos-plugin`（`oh-package.json5` 与 `hvigor/hvigor-config.json5` 的 modelVersion 已升至 6.26.22）；真机安装前需用 DevEco Studio 或华为签名工具配置调试/发布签名。当前无真实鸿蒙 7 设备，ArkTS 配对确认卡片、偏好令牌存储与无障碍控制尚未真机验证。
- HarmonyOS 1.0.5 附近匿名发现：`assembleHap` 编译成功（未签名 HAP，versionCode 1000005 / versionName 1.0.5）；使用与 Android 端相同的 `lumferry-nearby-v1:<10 分钟时间片>` HMAC-SHA256 前 8 字节标签、UDP 53320 匿名包格式与手机/平板形态字段。当前无真实鸿蒙 7 设备，HarmonyOS 端与 Android 真机之间的双向发现尚未实机运行验证；需在鸿蒙设备安装本 HAP 后在手机与平板同时打开应用确认。
## 1.0.1（发送 / 接收 / 协同三标签与收到的文件）

- 产物：`mobile/dist/Lumferry-1.0.1-debug.apk`（Android，versionCode 2 / versionName 1.0.1）、`mobile/dist/Lumferry-1.0.1-unsigned.hap`（HarmonyOS，未签名）。
- 手机端改为「发送 / 接收 / 协同」三标签：发送页有待发送卡片（添加文件、读取剪贴板并加入发送台、链接/文字加入、条目移除）、发送进度与附近设备四列圆形网格，点已配对电脑圆球即可直接加密发送；接收页有接收台、收到的文件（打开 / 打开位置）、链接记录与继续发送设备网格；协同页保留雷达与一键连接。设备网格修复单台设备拉伸铺满问题，长名称按连字符断行。
- 收到的文件记录本地持久化（最多 80 条）：Android 通过 content URI 调起系统查看器打开，通过系统文件管理器打开 `Download/Lumferry`（无文件管理器时弹出路径对话框）；HarmonyOS 通过 `startAbility(viewData)` 与文件管理器目录打开能力实现。
- 验证：Android 1.0.1 已安装到 Android 11 模拟器，升级保留配对与接收记录；发送链接到电脑成功、电脑推送文件到手机后在接收页点「打开」成功调起 HTMLViewer、点「打开位置」在无 DocumentsUI 的模拟器上弹出路径兜底对话框。文件选择器与真机文件管理器直达、HarmonyOS 真机尚未验证。

## 1.0.3 / HarmonyOS 1.0.2（标签切换互动动效与发送页雷达）

- 产物：`mobile/dist/Lumferry-1.0.3-debug.apk`（Android，versionCode 4 / versionName 1.0.3）、`mobile/dist/Lumferry-1.0.2-unsigned.hap`（HarmonyOS，versionCode 1000002 / versionName 1.0.2）、`mobile/dist/Lumferry-mobile-clients.zip`。
- Android：「发送 / 接收 / 协同」标签栏改用独立滑动胶囊指示器（`tabBar` + `tabIndicator`），切换时指示器 260ms 减速滑动到目标段；选中标签文字白色加粗并做 0.92 → 1 回弹，按下标签缩放 0.94 / 松手回弹；页面按切换方向从 ±26dp 外淡入滑入（230ms），快速连点会取消旧动画并落到最后点击页。发送页「附近的设备」为同心扫描圈雷达（扫描扇旋转），点圆球把待发送内容发到该设备（未配对先配对后自动发送），把圆球拖入本机圆球松手切到协同并发起屏幕共享。
- HarmonyOS：标签选中态加入背景/文字颜色渐变与选中缩放（200–240ms）；发送页仍为设备圆形网格。
- 验证：Android 1.0.3 已覆盖安装到 Android 11 模拟器（升级保留配对数据），三标签指示器分别对齐、选中文字白色加粗、快速连点无崩溃；模拟器实测发送页雷达扫描扇旋转、点击电脑圆球把测试链接发到电脑 `GET /api/links` 可查到、拖球到本机圆球切到协同并弹连接确认框。HarmonyOS 1.0.2 仅完成 hvigor 编译（未签名 HAP），无真机运行验证；动画中间帧因 adb 截图延迟大于动画时长未单独截取，最终状态与代码路径已验证。
