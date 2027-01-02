# 光埠快传 · Lumferry 双端应用协同协议（v3）

两台设备都安装光埠快传、处于同一局域网时，手机端（Android / HarmonyOS NEXT）主动发现电脑端并建立一条 WebSocket 长连接。连接建立后先完成 **端到端加密握手**（临时 ECDH P-256 + HKDF-SHA256 + AES-256-GCM），此后所有业务消息（含配对码、令牌、视频帧、控制、剪贴板、链接、文件分块）均以密文信封传输。首次连接使用电脑屏幕显示的 6 位配对码完成认证，配对成功后电脑端签发并持久化信任令牌，手机端保存令牌并在之后的加密 auth 消息中携带，重连自动免配对。手机负责采集屏幕 H.264 码流并推送；电脑复用现有投屏页面播放，并把鼠标、键盘、滚轮、剪贴板、拖拽文件回传给手机。

> 说明：电脑端实现见 `go/appe2ee.go`、`go/appcollab.go`、`go/mirror.go`；Android 见 `E2ee.java` / `CollabService.java`；HarmonyOS 见 `common/E2ee.ets` / `pages/Index.ets`。

## 1. 局域网发现

| 项目 | 值 |
| --- | --- |
| 传输层 | UDP 广播 / 单播，端口 `53320` |
| 请求内容 | `LUMFERRY_DISCOVER_V1`（也接受 `LUMFERRY_DISCOVER_V1:<任意后缀>`） |
| 电脑端回复 | JSON 文本单包，端口为请求来源端口 |

回复示例：

```json
{
  "t": "lumferry-pc",
  "v": 3,
  "name": "DESKTOP-652RNUF",
  "port": 53319,
  "ws": "/ws/app",
  "platform": "windows",
  "caps": ["video", "control", "clipboard", "file", "link", "pair", "e2ee"],
  "e2ee": true
}
```

- TCP 协同端口默认 `53319`，若被占用电脑端会顺序尝试到 `53338`。手机端应以回复里的 `port` 为准；也支持手动输入 `电脑IP:端口` 直连。
- **手机端存在感广播（电话 → 电脑）**：手机端 App 在前台或协同服务运行期间，每约 2 秒向 `255.255.255.255:53320` 与各网卡广播地址发送 `LUMFERRY_DISCOVER_V1:{"t":"lumferry-phone","name":"vivo X200","model":"V2405A","platform":"android"}`。电脑端收到后把该手机加入 `appCollab.nearby`（首页雷达显示待配对手机圆球），约 12 秒未再收到自动移除。
- **电脑端主动搜索（电脑 → 手机）**：电脑端在运行期间每 3 秒向同一端口发送 `LUMFERRY_PC_SEEK_V1`，并额外提供 `POST /api/app/discover` 立即触发一轮搜索。手机端收到后 1 秒内单播回复 `LUMFERRY_DISCOVER_V1:{"t":"lumferry-phone",...}`（未配对也可回应，只包含设备名/型号/平台，不含令牌或密钥）；`GET /api/app/pairs` 也会触发一次搜索，便于打开配对弹窗后立即看到新手机。
- 健康检查：`GET http://<ip>:<port>/api/app/ping` 返回 `{"ok":true,"app":"lumferry","v":3,"name":"...","pair":true,"e2ee":true}`。
- 多网卡与定向广播（手机端实现建议）：同时向 `255.255.255.255` 与各 Wi-Fi / 有线网卡对应的子网定向广播地址（如 `192.168.3.255`）发送发现包，每个局域网网络尽量绑定到该网络的 UDP 套接字，避免 Wi-Fi 与蜂窝网络并存时把广播发到错误网卡。Android 端通过 `NetworkInterface` 取 `InterfaceAddress.getBroadcast()`；HarmonyOS NEXT 端通过 `connection.getAllNets()` + `getNetCapabilities()` 筛选 `BEARER_WIFI` / `BEARER_ETHERNET`，用 `getConnectionProperties()` 计算定向广播地址并通过 `NetHandle.bindSocket(udp)` 绑定，绑定不可用时回退默认网络。

## 2. WebSocket 连接与端到端加密握手

- 地址：`ws://<电脑IP>:<port>/ws/app`（WebSocket 升级本身在局域网内，但应用层所有业务内容均端到端加密；不依赖 HTTPS 证书）。
- 标准 RFC6455 文本/二进制帧，无子协议。
- 版本 `v=3` 强制端到端加密；旧版 v2 会收到明文 `reject` 并关闭，手机端应提示更新 App。
- 握手顺序：`hello`（明文，含临时公钥）→ `e2ee`（明文，电脑公钥）→ `auth`（加密）→ `pair-required` / `pair` / `pair-result` / `paired`（加密）→ `welcome`（加密）。
- **加密信封**：握手完成后，所有业务帧（文本 JSON 与二进制视频/文件）都以 WebSocket **二进制帧**发送，不再发送明文文本：

| 偏移 | 长度 | 含义 |
| --- | --- | --- |
| 0 | 1 | 信封版本 `0x01` |
| 1 | 1 | 明文类型：`0x01`=JSON 文本，`0x02`=二进制业务帧（视频帧/文件分块） |
| 2 | 12 | 随机 nonce（每次加密由 CSPRNG 重新生成） |
| 14 | N | AES-256-GCM 密文（明文 + 16 字节认证标签） |

  - AAD 为信封前 2 字节（版本 + 明文类型）；认证失败（密文/ nonce/ AAD 被篡改）时接收方必须断开连接，不做任何降级。
  - 手机→电脑与电脑→手机使用两条独立的 32 字节密钥（方向隔离），避免反射/跨方向重放。
  - 握手后收到任何明文文本消息都必须视为协议违规并关闭连接。

### 2.1 手机 → 电脑：hello（明文握手）

```json
{
  "t": "hello",
  "v": 3,
  "name": "Mate 70 Pro",
  "model": "PLA-AL10",
  "platform": "android",
  "w": 720,
  "h": 1280,
  "fps": 30,
  "codec": "avc1.42E01E",
  "pub": "本次连接的临时 ECDH P-256 公钥（X.509 SubjectPublicKeyInfo DER 的标准 base64）"
}
```

- `platform`：`android`、`harmony`（或 `ohos`）。
- `w/h`：期望视频尺寸；电脑端收到配置帧（SPS）后以真实码流尺寸覆盖。
- `v` 必须为 `3`；版本不符会收到明文 `{"t":"reject","code":"version","reason":"..."}` 并被关闭，手机端应提示更新 App。
- `pub` 必填：每次连接重新生成的临时 ECDH P-256 公钥。`hello` 中**不得携带令牌、配对码或业务数据**。
- 令牌不再放在 `hello`，而是等加密建立后在 `auth` 消息中发送。

### 2.2 电脑 → 手机：e2ee 握手响应（明文）

电脑收到 `hello` 与 `pub` 后生成临时 ECDH P-256 密钥对并回复：

```json
{"t":"e2ee","v":1,"alg":"P256-HKDF-SHA256-AES256GCM","pub":"电脑端临时 ECDH 公钥 DER 的标准 base64","sas":"793935"}
```

- `sas` 是 6 位安全校验码：`SHA256("lumferry-sas-v3" || 手机公钥DER || 电脑公钥DER || ECDH共享密钥)` 前 4 字节大端无符号整数对 `1000000` 取模，左侧补零到 6 位；手机与电脑各自计算并应一致，可用于核对是否存在中间人。
- 密钥派生（双方一致）：
  - `shared = ECDH(P-256)`，取 32 字节 x 坐标。
  - `salt = SHA256("lumferry-e2ee-v3" || 手机公钥DER || 电脑公钥DER)`。
  - `phoneToPc = HKDF-SHA256(shared, salt, info="lumferry-e2ee-v3-phone-to-pc", len=32)`。
  - `pcToPhone = HKDF-SHA256(shared, salt, info="lumferry-e2ee-v3-pc-to-phone", len=32)`。
  - 手机发送用 `phoneToPc`、接收用 `pcToPhone`；电脑相反。
- 公钥 DER 为 X.509 SubjectPublicKeyInfo（P-256 未压缩点，标准 base64 带 `=` 填充）；Go 用 `x509.ParsePKIXPublicKey` / `x509.MarshalPKIXPublicKey`，Java 用 `X509EncodedKeySpec` / `KeyPair.getPublic().getEncoded()`，HarmonyOS 用 `cryptoFramework` ECC256 密钥 `getEncoded()`。
- 若 `hello` 缺少或无法解析 `pub`，电脑回复明文 `{"t":"reject","code":"e2ee","reason":"..."}` 并关闭。

### 2.3 手机 → 电脑：auth（加密，握手后第一条消息）

手机收到 `e2ee` 并派生会话密钥后，立即发送加密 `auth`：

```json
{"t":"auth","token":"已配对设备保存的令牌（首次配对时省略）"}
```

- 电脑端要求在 10 秒内收到加密的 `auth`（且信封 kind 必须为文本），否则关闭连接。
- 携带有效令牌：跳过配对，直接进入 `welcome` 并刷新该设备 `lastSeenAt`。
- 未携带令牌或令牌无效：进入首次配对流程 `pair-required`；令牌无效时手机端应清除本地旧令牌。
- 电脑端不保存明文令牌，只保存其 SHA-256 摘要并以常数时间比较。

### 2.4 首次配对（无有效令牌，均为加密消息）

1. 手机完成 `e2ee` 握手并发送无令牌 / 无效令牌的 `auth` 后，电脑端不会直接开流，而是回复配对请求，并让电脑端页面显示配对横幅与 6 位配对码：

```json
{"t":"pair-required","v":3,"rid":"e7ad8cc59f255c88","expiresIn":120,"name":"Mate 70 Pro","reason":"首次连接需要配对"}
```

   - `rid` 为本次待配对会话标识；`expiresIn` 为剩余有效秒数（默认有效期 2 分钟）。同一时间电脑端只保留一个待配对请求，新请求会替换旧请求。
   - 电脑端投屏页通过本机接口 `GET /api/app/pairs` 也可读取当前待配对信息。
   - 配对等待期间不会创建投屏会话，`touch`/`file`/`link` 等能力在认证通过前一律不可用。

2. 用户在手机上输入电脑页面显示的 6 位数字配对码后，手机发送加密消息：

```json
{"t":"pair","rid":"e7ad8cc59f255c88","code":"560212"}
```

   - `rid` 可省略，省略时默认对应当前待配对请求。

3. 电脑端校验配对码：

   - 正确：回复加密 `paired`，签发新设备 ID 与令牌，随后正常进入 `welcome`（见 2.6）。

```json
{"t":"paired","ok":true,"v":3,"rid":"e7ad8cc59f255c88","deviceId":"e2f14fd84a8201d6","name":"Mate 70 Pro","token":"48 位十六进制令牌"}
```

   - 错误：回复加密 `pair-result`，仍停留在配对状态，可继续尝试；最多允许输错 5 次，超过后本次配对请求作废（`fatal:true`）并关闭连接。

```json
{"t":"pair-result","ok":false,"rid":"e7ad8cc59f255c88","error":"配对码不正确，还可尝试 4 次","remaining":4}
```

   - 过期、请求被电脑端取消或被新请求替换时，电脑端会回复加密 `pair-cancelled`（或带 `fatal:true` 的 `pair-result`）并关闭连接：

```json
{"t":"pair-cancelled","reason":"电脑端已取消配对"}
```

   - 电脑端页面点击取消配对时：手机收到 `pair-cancelled`，界面退出等待配对状态，可重新发起连接。
   - 配对等待期间手机端仍可发送加密 `{"t":"ping"}` 保持连接，电脑端回复加密 `{"t":"pong"}`。

### 2.5 已信任设备自动重连

- 配对成功后手机端保存 `paired.deviceId` 与 `paired.token`（Android 使用 `SharedPreferences`，HarmonyOS 使用 `@kit.ArkData` 的 `preferences`，按 `电脑IP:端口` 分别存储）。
- 再次连接时先做一次新的 ECDH 握手（前向保密，每次会话密钥不同），随后在加密 `auth.token` 中携带已保存的令牌。电脑端校验通过即跳过配对码，直接下发 `welcome` 并建立投屏会话。
- 令牌无效（电脑端已解除配对或配置文件被重置）时，电脑端下发加密 `pair-required`，手机端清除本地旧令牌并重新弹出配对码输入。
- 电脑端页面「App 协同设备」弹窗（数据来自 `GET /api/app/pairs`）可以查看已配对设备并解除配对：
  - `POST /api/app/pair/unpair {"id":"<deviceId>"}`：删除该设备并清除其令牌摘要；若该设备正在协同，电脑端发送加密 `{"t":"unpaired","reason":"电脑端已解除配对"}` 并结束当前会话。
  - `POST /api/app/pair/cancel {"rid":"<rid>"}`：取消当前待配对请求（`rid` 为空则取消现有请求）。

### 2.6 电脑 → 手机：welcome / reject（加密）

```json
{"t":"welcome","v":3,"name":"我的电脑","pair":true,"paired":true,"deviceId":"e2f14fd84a8201d6","e2ee":true,"e2eeAlg":"P256-HKDF-SHA256-AES256GCM","sas":"793935","caps":["video","control","clipboard","file","link","pair","e2ee"]}
{"t":"reject","reason":"手机端 App 协议版本不匹配（电脑为 v3），请更新手机端 App 后重试","code":"version"}
```

握手与认证成功后电脑端进入 `streaming` 状态，并在 `welcome` 后向浏览器投屏页广播 `size` 与 `start`；电脑端 `/api/state` 的投屏会话也会带 `e2ee:true`、`e2eeAlg` 与本次 `sas`。手机端收到 `welcome` 后才可开始发送视频帧、剪贴板、链接等业务消息。

## 3. 视频帧（手机 → 电脑，加密信封内二进制）

视频帧作为加密信封 `kind=0x02` 的明文部分传输；解密后的业务帧格式如下（每条最多约 4 MB，加密后略增，电脑端单帧上限 5 MB）：

| 偏移 | 长度 | 含义 |
| --- | --- | --- |
| 0 | 1 | `flags`：bit0 = 配置帧（SPS/PPS），bit1 = 关键帧（IDR），其他位保留（bit4-7 非 0 会被忽略） |
| 1 | 4 | `PTS`，毫秒，无符号 32 位大端 |
| 5 | N | Annex-B H.264 数据（NAL 以 `00 00 00 01` 起始），建议单帧 < 4 MB |

- 编码器输出格式变化时先发一帧 `flags=1` 的配置帧（SPS + PPS 拼接），随后每一帧视频按关键帧打 `flags=2`、普通帧打 `flags=0`。
- 电脑端从配置帧/关键帧中的 SPS 解析真实分辨率与 WebCodecs codec 串（如 `avc1.42C01F`），再转发给浏览器 `WebCodecs` 解码。
- 音频当前版本未启用，预留扩展位。

## 4. 电脑 → 手机：文本控制消息

握手完成后，以下 JSON 均作为加密信封 `kind=0x01` 的明文部分传输（字段格式不变）。浏览器投屏页的鼠标/键盘/滚轮/剪贴板操作由电脑端翻译成以下 JSON。

### 4.1 触摸

```json
{"t":"touch","act":"down|move|up","x":360,"y":640,"w":720,"h":1280}
```

- `x/y` 为视频坐标系像素，`w/h` 为当前视频宽高；手机端按自己屏幕尺寸等比映射。
- 一次点击顺序为 `down` → `up`；拖动为 `down` → 若干 `move` → `up`。

### 4.2 滚轮

```json
{"t":"scroll","x":360,"y":640,"w":720,"h":1280,"hs":0,"vs":-0.5}
```

- `hs` 水平、`vs` 垂直，范围 -1 ~ 1；正值表示内容向下/向右滚动。

### 4.3 按键

```json
{"t":"key","key":"back","keycode":4}
```

- 常见 `key`：`back`（4）、`home`（3）、`recents`（187）、`power`（26）、`volup`（24）、`voldown`（25）、`notif`（83）、`settings`（176）、`collapse`（278）、`rotate`（暂无固定 keycode）。
- `keycode` 同时携带 Android KeyEvent 数值，手机可优先按 `key` 映射到平台动作。

### 4.4 文本输入

```json
{"t":"text","text":"你好 Lumferry"}
```

向手机当前焦点输入框插入文本（Android 通过无障碍 `ACTION_SET_TEXT`/粘贴；鸿蒙通过无障碍节点或剪贴板粘贴）。

### 4.5 剪贴板

```json
{"t":"clipboard","text":"来自电脑的剪贴板","paste":false}
```

- 写入手机剪贴板；`paste=true` 时电脑期望同时粘贴到手机当前焦点输入框。
- 电脑端可能发送 `{"t":"getclipboard"}` 请求手机回传剪贴板。

### 4.6 其他

```json
{"t":"power","on":true}
{"t":"resetvideo"}
```

- `power`：亮屏/熄屏；`resetvideo`：通知手机编码器重新输出关键帧（旋转或分辨率变化后）。

### 4.7 远程控制就绪状态（手机 → 电脑）

```json
{"t":"control","ready":false,"hint":"手机端尚未开启无障碍控制：请在手机「光埠快传」点「开启电脑控制」开启后即可用鼠标操作"}
```

- 手机端在 `welcome` 后、无障碍服务连接/断开时以及每次因未开启控制而丢弃触摸指令前（2.5 秒节流）上报。`ready:true` 表示手机端无障碍手势派发可用；`ready:false` 时电脑端 `/api/state` 的 `mirror.controlReady=false`、`mirror.controlHint` 为提示文案，投屏页会拦截鼠标触摸并提示原因。
- 电脑端不需要该消息也会根据 `touch` 的结果；旧版手机端未上报时默认按 `ready:true` 处理。

## 5. 手机 → 电脑：文本消息

| 消息 | 说明 |
| --- | --- |
| `{"t":"ping"}` | 心跳，电脑回复 `{"t":"pong"}`（建议 20–30 秒一次） |
| `{"t":"clipboard","text":"..."}` | 手机剪贴板内容，电脑写入系统剪贴板并记入剪贴板历史 |
| `{"t":"size","w":720,"h":1280}` | 屏幕旋转/分辨率变化通知 |
| `{"t":"bye"}` | 主动结束协同；电脑收尾当前会话并通知投屏页面 `end` |
| `{"t":"unpaired","reason":"..."}` | 电脑 → 手机：该设备已被电脑端解除配对，当前会话即将结束；手机端应清除本地令牌并退出协同 |

## 6. 文件传输（双向）

1. 电脑先发送：

```json
{"t":"file-begin","id":1,"name":"报告.pdf","size":1048576}
```

2. 随后是若干二进制分块（每块≤32 KB），每个分块作为加密信封 `kind=0x02` 的明文部分传输，解密后帧格式：

| 偏移 | 长度 | 含义 |
| --- | --- | --- |
| 0 | 1 | 固定 `0x40`，标识文件分块帧 |
| 1 | 4 | `fileId`，无符号 32 位大端，与 `file-begin.id` 对应 |
| 5 | N | 文件字节 |

3. 电脑发送结束标记：

```json
{"t":"file-end","id":1}
```

手机端按 `id` 建临时文件，全部收完后重命名为 `name`（重名自动加序号），保存到「下载/Lumferry」（Android）或应用接收目录并在界面提示位置（HarmonyOS）。

手机 → 电脑方向使用同一套消息与 `0x40` 分块格式（`/ws/app` 与 `/ws/transfer` 均支持）：电脑端收到 `file-begin` 后在当前接收目录创建文件（重名自动加序号）并新增一条 `receiving` 传输动态；`0x40` 分块按大端 `id` 追加写入并节流刷新进度；`file-end` 关闭文件、把传输动态置为 `done` 并回复：

```json
{"t":"file-result","ok":true,"id":1,"name":"报告.pdf","size":1048576,"path":"D:\\Lumferry\\接收\\报告.pdf"}
```

失败时回复 `{"t":"file-result","ok":false,"id":1,"error":"..."}` 并清理半截文件；连接中断时未完成文件标记为 `failed`。

手机端 App 内新增「文件互传 → 选择文件发送到电脑」：选取一个或多个文件后沿当前协同的加密 `/ws/app` 连接依次发送 `file-begin`（`id` 从 `100000` 起递增）→ 32 KB `0x40` 分块 → `file-end`，并等待电脑 `file-result` 更新卡片与通知。电脑端推送到手机的文件由手机 `FileReceiver` 落盘到 `Download/Lumferry/`，手机端在 `file-begin`/分块/`file-end` 时通过界面进度卡、Toast 与高优先级通知提示「正在接收 / 已收到文件」，接收失败也会提示原因。

## 7. 网址链接互传（电脑 ⇄ 手机）

两台设备连接后可以在不生成文件的情况下来回发送网页链接（仅支持 `http` / `https`，单次最多 10 条，最近保留 60 条内存历史）。粘贴分享文案时会自动提取其中第一个有效链接；微信、浏览器等系统分享面板也可直接分享文本到手机端「光埠快传」。

### 7.1 手机 → 电脑：link

```json
{"t":"link","url":"https://example.com/article","title":"文章标题"}
```

- `url` 必须是 `http` / `https`；`www.` 开头会自动补 `https://`，裸域名同样处理。
- `title` 可省略，电脑端为空时使用域名作为标题。
- 电脑端成功写入历史后回复：

```json
{"t":"link-result","ok":true,"id":"lnk1798391066209-1","url":"https://example.com/article"}
```

- 无有效链接或存储失败时回复 `{"t":"link-result","ok":false,"error":"..."}`。

### 7.2 电脑 → 手机：link

```json
{"t":"link","url":"https://example.com/article","title":"文章标题","from":"我的电脑","ts":1798391066209}
```

- 手机端收到后加入本地记录列表，可一键用系统浏览器打开或复制链接；电脑端同时通过 `/api/events` SSE 发送 `{"type":"link","data":{"action":"in"|"out","item":{...}}}` 给电脑界面刷新。
- 电脑界面也可调用本机接口 `GET /api/links`、`POST /api/links/send`、`POST /api/links/open`、`POST /api/links/clear`；首页发送台输入框识别网页链接后直接调用 `/api/links/send` 发送，不再单独设置「链接互传」入口。

### 7.3 电脑端主动邀请已配对手机（UDP 53321）

- 已配对手机在电脑首页雷达中显示为可拖拽的「已配对 App」圆圈；把它拖到本机圆圈（或点击圆圈）后，电脑端调用 `POST /api/app/invite`，请求体 `{"id":"<deviceId>"}`。
- 电脑端校验 `id` 属于当前已配对设备后，在 `53321/udp` 广播邀请包（发往 `255.255.255.255` 与每个局域网广播地址，共 2 轮）：

```json
{"t":"lumferry-invite","v":1,"deviceId":"<id>","name":"电脑名称","port":53319,"ws":"/ws/app","nonce":"<随机数>","e2ee":true}
```

- 邀请包不包含令牌、密钥或配对码；手机端收到后仅在本地已保存该 `ip:port` 对应的 `token_*` 时才主动回连 `/ws/app`，并继续执行完整 ECDH-AES-GCM 握手（协议 v3）与令牌认证。4 秒内重复邀请会被手机端忽略，未配对设备不会响应。
- 响应示例：`{"ok":true,"invited":"<id>","name":"设备名","sent":4}`；`sent` 为成功发出的 UDP 数据报份数，为 0 时电脑端仍会保留 15 秒呼叫状态等待手机端点击「一键连接」。

### 7.4 系统分享轻量通道 `/ws/transfer`

手机端在系统分享面板选中「光埠快传」后，由官方 `ShareExtensionAbility` 分享详情页（`LumferryShareAbility` → `systemShare.getSharedData(want)` → `pages/ShareTarget`）展示分享条目与已配对电脑，再用 `ShareSender` 连接电脑 `ws://<ip>:53319/ws/transfer`，复用与 `/ws/app` 完全相同的 E2EE v3 握手：`hello`（带临时公钥）→ `e2ee`（电脑公钥 + SAS）→ 加密 `auth`（已保存的设备令牌）。区别如下：

- 仅接受已配对令牌；未配对、令牌失效或为空时回复加密 `reject`（`code:"pair"`，提示先在 App 内完成配对），不生成 6 位配对码、不切换电脑端投屏页。
- 认证通过后回复 `{"t":"welcome","mode":"transfer","paired":true,"e2ee":true,...}`；不创建 `mirrorSession`、不占用当前投屏会话，也不要求手机录屏授权。
- 之后可直接发送 `link`（等待 `link-result`）、`clipboard`（文字写入电脑剪贴板）、`file-begin` → `0x40` 分块 → `file-end`（等待 `file-result`），完成后发送 `bye`。
- 文件分块建议 32 KB；手机端逐块 `await ws.send()` 并在收到 `file-result` 后再关闭连接，确保电脑端落盘完成。

安卓端由 `ShareTargetActivity`（`ACTION_SEND` / `ACTION_SEND_MULTIPLE`）注册系统分享面板入口，读取 `EXTRA_TEXT`、`EXTRA_STREAM` 与 `ClipData`，展示底部卡片式分享详情页（分享条目、已配对电脑选择、进度与结果）；用户在任意应用点「分享 → 光埠快传」即可选电脑直接发送。发送由 `TransferSender` 复刻同一套 `/ws/transfer` 协议（复用 `E2ee` / `MiniWs`），支持文件（32 KB `0x40` 分块）、链接与文字；原 `MainActivity` 的 `text/plain` 分享入口已移除，避免分享面板出现两个入口。

Windows 端在资源管理器右键「用光埠快传发送」的基础上，随右键菜单开关同步在 `%APPDATA%\Microsoft\Windows\SendTo\光埠快传.lnk` 创建「发送到」快捷方式；`--send` 将文件放入独立的分享窗队列（`/api/send/share-enqueue`、`/api/send/share-pending`、`/api/send/share-ack`，不经过主界面待发送队列），并拉起紧凑的置顶迷你分享窗（`-share-child` → `/share-popup`）：展示待发送文件、列出局域网 / 华为分享 / ADB 直推设备，选中后一键调用原有 `/api/send` 或 `/api/mirror/push-device` 发送。

### 7.5 电脑直发文件与手机确认（`/api/app/send` → `/ws/transfer`）

- `POST /api/app/send`（主界面 API 端口，请求体 `{"id":"<已配对设备 ID>","files":[...]}`）：若该设备当前有 `/ws/app` 协同会话，直接复用该加密会话逐个发送文件；否则登记一次性文件任务 `job`（`j<UnixNano>`）并向设备 UDP 53321 端口发送邀请 `{"t":"lumferry-invite",...,"purpose":"files","job":"<job>","count":<文件数>,"bytes":<总字节>,"port":<协同端口>}`，最多等待手机确认 120 秒。
- 手机端收到邀请后先展示确认卡片（电脑名、文件数、总大小、保存位置），**不会自动连接或接收**。点「接收」后凭已保存的配对令牌回连 `ws://<ip>:<port>/ws/transfer` 完成 E2EE v3 握手；电脑端收到回连后取走该设备的一次性任务并开始发送。点「接收」后电脑端不再受 120 秒确认等待限制。
- 手机端与电脑端之间的进度：邀请 `bytes` 提供总大小（旧版电脑未带时可从 `file-begin.size` 累加兜底），手机端按 `file-begin` / `0x40` 分块 / `file-end` 计算总进度、平滑速度与剩余时间；全部发送完成由电脑端发送加密 `files-done`，失败发送 `files-error`，手机端据此结束进度卡片。
- `POST /api/app/decline`（同时注册在主界面 API 端口与协同端口 53319，手机端使用邀请包里的协同端口）：请求体 `{"job":"<job>"}`，电脑端按 `job` 移除一次性任务并立即结束对应 `/api/app/send`，返回 `{"ok":false,"error":"手机已忽略本次接收"}`；未知 `job` 返回 `{"ok":true,"ignored":true}`。
- 安卓 1.0.6 后台提醒：App 不在前台时进入 `FileOfferNotifier` 分支，把邀请 JSON（`pc`/`ip`/`port`/`count`/`bytes`/`job`）存入 `lumferry_offer_prefs`（120 秒过期），并发布高优先级通知渠道 `lumferry_file_offer`（ID 20601，标题「电脑「设备名」想发送文件」）。通知主体 PendingIntent 拉起 `MainActivity`（extra `offer_json`、`accept_now=false`）→ `onResume` 取出待确认邀请并展示确认卡片；「接收」动作（`accept_now=true`）直接进入接收进度；「忽略」动作发送 `com.lumferry.app.FILE_OFFER_DECLINE` 广播到 `FileOfferReceiver`，取消通知、清除待确认存储并调用 `/api/app/decline`。若 App 进程被划掉或杀掉，邀请监听结束，无法再收到通知。
- 安卓 1.0.7–1.0.9 权限与配对恢复：启动/回前台检查 `POST_NOTIFICATIONS`（Android 13+）、`NotificationManager.areNotificationsEnabled()` 与 `lumferry_file_offer` 渠道 importance；未开启时显示顶部提示条并可弹系统权限申请或跳 `ACTION_APP_NOTIFICATION_SETTINGS` / `ACTION_CHANNEL_NOTIFICATION_SETTINGS`。邀请监听在 `purpose:"files"` 且当前 `ip:port` 无令牌时，会按电脑名/唯一令牌/同网段/同主机/同端口给已有令牌打分并复制最相近的一条到当前地址（1.0.8 起只要本机存在任意配对记录就不会误报配对失效）；仍无任何令牌时前台弹配对失效说明卡片、后台发 ID 20602 的「配对信息已失效」通知，不再静默忽略。1.0.9 起卡片按钮「手机端重新配对」直接以 `ACTION_PAIR_ONLY` 连接 `/ws/app`（不申请录屏），电脑自动生成并展示 6 位配对码、手机自动弹出 6 格输入框；`hello` 新增稳定随机 `clientId`，配对成功后电脑按 `clientId`（旧记录按同名同型号同平台）替换这台手机的旧配对记录，`pair-required` 的 `name` 为电脑名。

## 8. 会话与重连

- 同一时间电脑端只保留一个手机协同会话；新手机连入会先以 `已切换投屏设备` 收尾旧会话。
- 手机端断开或发送 `bye` 后，电脑端以 `已断开协同（手机端）` 收尾；若手机处于首次配对等待阶段，断开同时会取消该待配对请求并刷新电脑端页面。
- 手机端建议：前台服务保持连接、心跳 25 秒、断线后 2 秒起指数退避重连（最长 15 秒）；每次重连重新做 ECDH 握手并在加密 `auth.token` 中携带已保存的令牌免配对；网络切换或亮屏时立即重连。
- 电脑端未打开投屏页时连接仍保持；页面收到状态推送后会自动切换到「投屏 → 调试投屏」实时协同画面，待页面打开后继续显示后续画面。

## 9. 安全说明（v3）

- **传输加密**：每次连接使用临时 ECDH P-256（前向保密）+ HKDF-SHA256 派生方向独立的 256 位会话密钥；所有业务内容（视频帧、触控/键盘指令、剪贴板、链接、文件名与文件分块、配对码、设备令牌）使用 AES-256-GCM 加密并认证，密文、nonce 或 AAD 被篡改会立即断开。明文仅限 `hello`（设备信息 + 临时公钥）、`e2ee`（电脑临时公钥 + SAS）与早期 `reject`；`hello` 与 `e2ee` 不包含令牌、配对码或业务数据。
- **首次配对认证**：连接建立后用户在电脑页面读出 6 位配对码并在手机 App 输入（加密传输），配对码 2 分钟有效、输错 5 次作废；之后签发的 24 字节随机令牌仅以 SHA-256 摘要保存在 `%LOCALAPPDATA%\Lumferry\app_pairs.json`，比较使用常数时间比较。`welcome` 中的 `sas` 由双方公钥与共享密钥派生，两端一致可辅助发现中间人。
- **令牌与解绑**：已配对设备自动重连免配对；在电脑端「App 协同设备」弹窗解除配对后，对应令牌摘要立即删除，正在进行的会话收到加密 `unpaired` 后被结束。
- **已知边界**：首次配对只依赖 6 位短配对码，和多数局域网直连方案一样未使用 PAKE；若用户处于高度对抗网络且尚未配对，建议先核对手机与电脑日志/状态中的 6 位加密校验码 `sas` 一致后再完成配对；不要在不信任的公共 Wi-Fi 下解除配对或首次配对。后续可升级为 PAKE 并增加界面级 SAS 核对。

## 10. 附近匿名发现（Android 1.1.0 / 新版 Windows 桌面端）

- **本机身份**：每台设备首次启用时用密码学随机数生成 16 字节 ID 与 32 字节密钥（`NearbyIdentity` / `nearby_identity.go`），不读取任何硬件标识，不上传服务器。Android 存应用私有 `SharedPreferences("lumferry_nearby")`（`allowBackup=false`），卸载即删除；Windows 存 `%LOCALAPPDATA%\Lumferry\nearby\identity.json`，便携绿色版需清除本机应用数据目录。
- **轮换标签**：`tag = HMAC-SHA256(secret, "lumferry-nearby-v1:<unixSec/600>")` 前 8 字节（小写 16 位十六进制），每 600 秒轮换；同一时间片 Wi-Fi 与 BLE 共用同一标签。固定测试向量（secret 全 0、epoch 100）：`c794affdc7fc20e1`。信标不携带设备名、型号、平台或稳定 ID。
- **Wi-Fi 匿名协议**：手机向 UDP 53320 广播 `LUMFERRY_NEARBY_V1:{"v":1,"t":"phone","tag":"<16hex>","e":<epoch>,"proto":3}`，并另发裸 `LUMFERRY_DISCOVER_V1` 兼容旧电脑端（不带名称）。电脑端对匿名协议与裸探测只回最小匿名握手：`{"t":"lumferry-pc","v":3,"port":<port>,"ws":"/ws/app","proto":1,"tag":"<电脑匿名tag>","e":<epoch>,"e2ee":true,"pair":true,"nearby":true}`，不含电脑名、型号、平台、caps；仅对携带 `name/model/platform` 的旧版带 JSON 广播保留旧版完整回复。电脑回复后手机显示「光埠快传电脑 · 标签前 4 位」。
- **BLE 匿名信标**：传统广播只使用厂商数据 `Company ID 0xFFFF` + `4C 46 01` + 8 字节标签（`LF` + 版本 1 + 标签），不放 128 位服务 UUID（31 字节广播限制）。Windows 由 `blebeacon.exe` 调用 WinRT `BluetoothLEAdvertisementPublisher` 发布、`blewatch.exe` 扫描；Android 由 `NearbyBle` 使用 `BluetoothLeAdvertiser` / `BluetoothLeScanner` 过滤 `4C 46` 前缀。扫描到的标签先进入临时 `blePeers`，只有当同一时间片收到该标签的 Wi-Fi 匿名探测时才与对应设备合并显示为 `via:"wifi+ble"` 并附 `bleRssi`；单纯听到陌生 BLE 标签不会伪造可连接设备。
- **权限**：Android 12+ 需要 `BLUETOOTH_SCAN`（`neverForLocation`）/`BLUETOOTH_ADVERTISE`/`BLUETOOTH_CONNECT`，首次启动在通知权限结果后自动申请一次；Android 11 及以下广播只需安装期蓝牙权限，扫描需要 `ACCESS_FINE_LOCATION`，由用户在附近发现弹窗内主动开启时申请并说明仅用于读取蓝牙广播。蓝牙关闭或设备无 BLE 时退回仅 Wi-Fi，不阻断发现。
- **后续连接**：匿名发现只用于互相识别与展示；点击/拖拽建立连接仍走原有 `/ws/app` 的 ECDH P-256 + AES-256-GCM（E2EE v3）与 6 位配对码/已保存令牌流程。关闭手机端附近发现总开关会停止 Wi-Fi 与 BLE 广播/监听，但不影响已配对设备邀请与直连。
- **共享 socket 注意**：Windows 发现 UDP socket 同时用于 `activeSeekLoop` 广播与 `serveDiscovery` 单播回复，`broadcastSeekOnce` 设置的 400ms 写超时会在 400ms 后让后续回复全部 `i/o timeout`；`serveDiscovery` 每次回复前必须重新设置新鲜写超时（已有回归测试）。
- **信标子进程清理**：`startNearbyDiscovery` 启动前调用 `cleanupStaleNearbyBeacons`（隐藏窗口执行 `taskkill /F /IM blebeacon.exe`），清掉上次崩溃或强制结束时遗留的旧信标进程；正常退出与跨时间片换标签由发布循环主动结束子进程。