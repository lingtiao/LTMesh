# ltmesh Android 客户端（P6B / P6C）

当前使用与验收见[第 9 节](#p6-android)。第 6、8 节保留历史版本结果，不代表本轮重测范围。

Android 客户端在 App 进程内运行现有 Go 核心，通过 `android.net.VpnService` 获取 TUN fd，再把 fd 交给 Go。它不启动 `ltmeshd` 外部进程，不使用 `/dev/net/tun`、不执行 `ip` 命令、不要求 root；协议、控制面、rendezvous、relay、E2E、mesh/ACL 逻辑全部复用现有 Go 包。

## 1. 架构

```text
Android app (Java, android/app)
  MainActivity 配置/身份/状态/日志
  LtmeshVpnService + foreground notification
        │ VpnService.prepare / Builder.establish
        ▼
  tun fd (VpnService TUN)
        │ startWithFD
        ▼
Go bridge (mobile/androidbridge)
  Engine config/identity/status/logs
  ControlAcquireConfig (control lease/member sync + renew loop)
  PrepareVPN (virtual IP/MTU/peer+LAN routes)
        │ mesh.RunWithTUN
        ▼
existing Go core
  config → control → rendezvous/relay/p2p/tunnel → mesh/ACL → tun.Device
        │ tun.OpenAndroidFD
        ▼
Android fd-backed tun.AndroidDevice
```

关键边界：

- `internal/tun/android_tun.go`（build tag `android` 或 Linux 测试用 `androidtest`）只封装 `VpnService` 提供的 fd：非阻塞 read/write/poll 和 close；不调用 `/dev/net/tun` 或 `ip`。
- `internal/tun/tun_linux.go` 等桌面实现不会在 Android 编译；`internal/gateway/android_gateway.go` 明确拒绝 Android LAN 网关配置。Android 只是客户端，不安装 forwarding/NAT 后端。
- `internal/mesh/android_mesh.go` 复用现有 `Node`、路由表、ACL、peer/relay/tunnel 逻辑，只把 TUN 来源换为调用方传入的 `tun.Device`；没有新增 wire format、服务 ACL 或控制面语义。
- Android 上若配置 `lan_interface`/`lan_routes`，bridge 和 gateway Android 后端都明确失败；Android 可读取 Linux/OpenWrt/桌面网关发布并由控制面同步的 LAN CIDR，作为客户端安装到 `VpnService.Builder`。

## 2. Go 库接口（gomobile）

构建命令：

```sh
gomobile bind -target=android -androidapi 24 \
  -javapkg=com.ltmesh.android \
  -o android/app/libs/androidbridge.aar ./mobile/androidbridge
```

gomobile 生成 Java 包 `com.ltmesh.android.androidbridge`，Go 包 `androidbridge` 生成 `Androidbridge` 类，构造/函数 `NewEngine` 生成 `Androidbridge.newEngine(String configPath, String identityPath, String name)`，类型 `Engine`。方法名按 gomobile 规则首字母小写（如 `startWithFD`、`controlAcquireConfig`、`statusJSON`、`logsJSON`）。

主要 Go 方法：

| Go 方法 | 用途 |
|---|---|
| `NewEngine(configPath, identityPath, name)` | 加载或在 app 私有目录创建 Ed25519 身份；返回 `*Engine` |
| `LoadConfig()` / `SaveConfig(json)` | 读取/严格校验后原子保存配置（0600）；Android 只接受客户端配置 |
| `ValidateConfig(json)` | 严格校验，返回 `"config OK"` 或错误 |
| `ControlAcquireConfig(json)` | 连接 control，获取 lease/members，发布/同步服务与路由，返回 effective static JSON；control 连接保持供后续续租 |
| `PrepareVPN(effective)` | 返回 `{"virtual_ip","mtu","routes","allow_no_peers"}`；绝不返回默认路由 |
| `StartWithFD(effective, fd)` | 接管 VpnService fd，启动进程内 mesh 核心；错误/Stop 时关闭 fd |
| `Stop()` | 取消 core/control、等待清理、关闭 fd；不自动重连 |
| `State()` / `ErrorMessage()` | connecting/connected/disconnected/error 与安全错误文本 |
| `StatusJSON()` | name/public key/virtual IP/lease TTL/members/peer/path/service/LAN route/错误状态 |
| `LogsJSON(limit)` | 有界、脱敏日志（最多 1000 条请求上限，Android UI 显示 120） |
| `ExportPublicKey()` | 只返回 64 hex 公钥，不提供私钥读取/导出 |

`ControlAcquireConfig` 会为 control 模式保持一个 `control.Client`；`StartWithFD` 复用该连接建立 control 续租循环（约 TTL/3、上限 30 秒），续租失败、lease IP 改变、控制连接关闭或路由集合变化会取消核心并进入 `error`。静态模式不建立 control 连接。核心退出或显式 `Stop` 会关闭 connection/socket/fd。

`StartWithFD` 的 fd 所有权：调用后由 Go 核心拥有，任何错误路径和 `Stop` 都会关闭；Java 不得重复关闭。`VpnService` 使用 `ParcelFileDescriptor.detachFd()` 转移原始 fd。

## 3. Android TUN、路由与 DNS

`LtmeshVpnService` 在 `Builder` 中设置：

- `setSession("ltmesh")`
- `setMtu(1200)`（配置 MTU 来自 Go `PrepareVPN`）
- `addAddress(virtualIPv4, 32)`
- 对每个 `/32` peer 和授权 LAN CIDR 调用 `addRoute`
- 不调用 `addRoute("0.0.0.0", 0)`；不接管 DNS

因此默认系统路由/WAN 不由 ltmesh 接管；Android 上正常 DNS 保留给系统，除非操作系统/用户另行要求 DNS，本项目不要求 DNS，也不做 DNS 代理。LTmesh 的 overlay/LAN 流量只匹配显式 peer `/32` 和授权 LAN CIDR。`VpnService.Builder` 的 MTU 使用现有默认 1200，避免超过 Go E2E 明文上限。

`Builder.establish()` 返回 null（用户拒绝、无权限、另一 VPN 占用等）时：关闭/清理已建立的资源、停止核心并显示错误；不会把失败伪装为已连接。Android 的 VPN 路由由 `VpnService.Builder` 管理，核心不会在 Android 调用 `ip route`。

## 4. 身份、配置与权限模型

- Go bridge 在 `filesDir/identity.json` 创建/加载 Ed25519 身份，文件权限 0600；已有文件不覆盖。私钥只保留在 app 私有目录，bridge 无读取/导出私钥接口，UI 只显示/复制公钥。
- 配置在 `filesDir/config.json`，`SaveConfig` 先严格解析（拒绝未知字段、非法 key/地址、LAN 字段），再同目录临时文件、fsync、原子 rename、0600；不写外部存储。
- `AndroidManifest.xml`：`allowBackup=false`、`fullBackupContent=false`；身份、配置、日志/token（Android 无 P3E token 文件）不进入公共备份或外存。
- 权限：`INTERNET`、`FOREGROUND_SERVICE`、`FOREGROUND_SERVICE_SPECIAL_USE`、`POST_NOTIFICATIONS`；`LtmeshVpnService` 声明 `foregroundServiceType="specialUse"`、`BIND_VPN_SERVICE` 权限。
- 连接前必须经过 `VpnService.prepare()` 用户授权；没有授权不启动服务。Android 不要求 root，也不调用 shell。
- 日志由 Go 侧 `manage.LogRing` 捕获、限制条数/行数并脱敏（本地私钥 hex、`private_key/session_key/e2e_key/secret/password/token/authorization`），不输出明文载荷。Android `Log` 仅记录安全错误文本。

## 5. 前台服务、生命周期与清理

- `MainActivity` 只配置/展示/请求权限；连接始终由 `LtmeshVpnService` 持有，旋转屏幕或 Activity 重建不会断开 VPN，退出 Activity（`onDestroy`）也不会停止服务。
- `Connect`：请求通知权限（Android 13+）→ `VpnService.prepare` → `RESULT_OK` 后 `startForegroundService`；用户拒绝/取消不启动。
- `onStartCommand` 立即 `startForeground` 通知（Connecting/Connected/Stopping/Error）再在单线程 executor 执行连接；通知含 Stop action。
- 只有一个活动 VPN 会话：服务检测 Go `state`，已连接/连接中时不会启动第二个；系统层面另一个 VPN 占用时 `establish()` null 或 prepare 流程失败会报错。`CoreHolder` 在进程内只持有一个 `Engine`。
- `onRevoke()`：系统/用户撤销 VPN 时立即取消 core、关闭 fd、停止 foreground/self，状态置为 disconnected 并记录“VPN permission revoked”。
- `Stop`/Disconnect：取消 Go core，等待 mesh、control、UDP/QUIC、TUN fd 清理；停止前台通知/服务，不自动重连。
- `START_NOT_STICKY`：进程被系统杀死/强制停止后不静默重连；Android 只保留应用私有配置/身份，用户重新打开并点击 Connect。网络切换/control 失败/核心退出由 monitor 检出并清理，需用户重新连接（本轮不做自动重连）。
- `Builder.establish()` null、权限拒绝、配置缺失/非法、control 获取失败、核心错误均显示 error 状态并清理，不会残留 TUN/service。
- 保存配置不会热重载运行中的核心；需要先 Disconnect/Stop 再 Connect 应用新配置。

## 6. 构建与验证（P4B.1 实际结果）

### 6.1 工具链与产物

隔离构建主机为 Ubuntu 22.04.5、root、2 CPU、1.9 GiB RAM + 4 GiB swap、`/dev/kvm`。实际工具链：

- Go 1.27.0：`/usr/local/go`
- OpenJDK 17.0.21.1：`/usr/lib/jvm/java-17-openjdk-amd64`
- Android SDK：`/opt/ltmesh-p4b1/android-sdk`；cmdline-tools 12.0、platform `android-35`、build-tools `35.0.0`（Gradle 另自动安装 `34.0.0`）、NDK `27.0.12077973`、platform-tools、emulator `37.3.10`
- Gradle 8.9：`/opt/ltmesh-p4b1/gradle/gradle-8.9/bin/gradle`
- gomobile/gobind：`/opt/ltmesh-p4b1/gopath/bin/`，`v0.0.0-20261210021432-8278c22f72ca`
- 实际 AAR：构建主机路径 `/opt/ltmesh-p4b1/repo/android/app/libs/androidbridge.aar`（测试后清理），本地交付副本 `dist/android/ltmesh-0.4.0-androidbridge.aar`，27,947,478 字节，含 `armeabi-v7a`、`arm64-v8a`、`x86`、`x86_64` 四个 `libgojni.so`
- 实际 APK：`dist/android/ltmesh-0.4.0-android-debug.apk`，36,065,752 字节，SHA-256 `80ecd46685ad159f54f2bbff9f5b2f9b0459c5778ec293ca63948b64645532fd`（debug 签名）
- 构建日志（构建主机临时文件，不提交）；成功日志记录 `BUILD SUCCESSFUL`、`BUILD_RC=0`。AAR 生成命令：
  `gomobile bind -target=android -androidapi 24 -javapkg=com.ltmesh.android -o android/app/libs/androidbridge.aar ./mobile/androidbridge`
- `go.mod` 含 `tool golang.org/x/mobile/cmd/gobind`；`go get -tool golang.org/x/mobile/cmd/gobind@latest` 引入 x/mobile 及 x/mod/x/tools/x/sync 等构建期依赖，并升级 x/crypto/x/net；这些不进入 Android App 运行时逻辑，AAR 仍只包含 ltmesh Go 代码与现有 Go 依赖。

APK 检查通过：`aapt2 dump badging` 显示 package `com.ltmesh.android`、versionName `0.4.0`、compile/targetSdk 35、minSdk 24、四个 ABI、debuggable；`apksigner verify` 显示 Android Debug 证书、APK Signature Scheme v2 通过（v1/v3 未启用）；`unzip -l` 未见 `identity.json`、`config.json`、`management.token`、日志、`wintun`、`.pem`/`.key`。Manifest 确认 `INTERNET`、`FOREGROUND_SERVICE`、`FOREGROUND_SERVICE_SPECIAL_USE`、`POST_NOTIFICATIONS`，service `exported=false`、`BIND_VPN_SERVICE`、`foregroundServiceType=specialUse` 和 `PROPERTY_SPECIAL_USE_FGS_SUBTYPE`。

### 6.2 自动测试与实际设备/模拟器验证

- `go vet ./...`、`go test ./...` 通过；`mobile/androidbridge` 仅在 `androidtest` tag 下编译，`go test -tags androidtest ./mobile/androidbridge`、`go test -race ./internal/mesh ./internal/gateway`、`go test -race -tags androidtest ./mobile/androidbridge` 通过。
- 覆盖：fd 读写/非阻塞/Close；`VpnService.Builder` 参数、peer `/32`/LAN 路由、拒绝 `0.0.0.0/0`；control lease/成员获取、保持连接、Start/Stop 清理；control 获取失败；配置原子保存/0600；私钥不入日志/状态。
- 实际 Android 14（API 34）x86_64 模拟器（emulator 37.3.10）验证：
  - 首次启动生成 Ed25519 身份，显示 64-hex 公钥，identity/config 权限 0600；
  - 配置加载、保存、非法高级 JSON 被拒绝且旧文件不损坏；
  - Android 13+ 通知权限弹窗（授权流程）；`VpnService.prepare` 授权弹窗，拒绝后没有 service/TUN；
  - 允许后 `establish()` 建立 `tun0` 10.200.0.10/32、MTU 1200；specialUse 前台通知显示 Connected，通知含 Stop；
  - 通知 Stop：TUN、service、通知均清理；UI Disconnect：TUN、service、通知均清理；
  - 屏幕旋转（display rotation 1）后 TUN/service 保持，Linux 对端 ping 仍成功；
  - 进程强停：TUN/service 清理且无自动重连；
  - 用临时第二 VPN App 触发 `onRevoke`：`LtmeshVpnService`、TUN、通知清理，UI 状态记录 `VPN permission revoked`；
  - 经 control 获取租约、强制 relay 连接 Linux 对端 10.200.0.11：双向 ICMP、Android 访问该对端授权的 TCP 9090 服务成功；UI 显示 `peer host-peer 10.200.0.11 connected path=relay`，relay 日志有会话建立/关闭。
- 未执行/未通过：Android 15（API 35）模拟器因宿主 1.9 GiB 内存下系统服务/UI 不稳定，未作为通过依据；真实设备/OEM、Android 直连、网络切换、`establish()` 被其他 VPN 占用、Android 仪器测试、客户端访问 Linux LAN 网关未验证。临时测试工具、身份、配置、控制/relay/peer 进程和模拟器测试文件不进入仓库。

### 6.3 复现构建

```sh
export JAVA_HOME=/path/to/jdk17
export ANDROID_HOME=/path/to/android-sdk
export ANDROID_NDK_HOME="$ANDROID_HOME/ndk/27.0.12077973"
export PATH="$HOME/go/bin:$ANDROID_HOME/platform-tools:$PATH"
go install golang.org/x/mobile/cmd/gomobile@v0.0.0-20261210021432-8278c22f72ca
go install golang.org/x/mobile/cmd/gobind@v0.0.0-20261210021432-8278c22f72ca
gomobile init
sh scripts/build-android.sh 2>&1 | tee /tmp/ltmesh-android-build.log
# or: BUILD_LOG=/tmp/ltmesh-android-build.log sh scripts/build-android.sh
```

脚本先 `clean` 再 `assembleDebug`，生成 `android/app/libs/androidbridge.aar`（不提交）并输出 `dist/android/ltmesh-0.4.0-android-debug.apk`（debug 签名，仅调试）。`compileSdk/targetSdk=35`、`minSdk=24`。APK 不包含真实身份、私钥、测试 token、日志或测试配置；构建产物目录已 gitignore。构建前需保证 `go.mod` 中存在 `tool golang.org/x/mobile/cmd/gobind`；本仓库已提交该工具依赖。

## 7. 已知限制

- 无 Android LAN 网关/forwarding/NAT；只有客户端。无 LuCI、无服务 owner 发布 UI、无默认 WAN 出口/公网 NAT。
- 不接管/代理 DNS；只安装 peer `/32` 和授权 LAN 前缀路由，不安装默认路由。
- 没有自动重连、自动更新、账号/云托管、好友系统、精细流量统计 UI、复杂隧道协议设置；不做 iOS/macOS/Windows 网关。
- Android 进程死亡/强制停止后不保留 VPN 会话；只有 Service 存活期间保持连接。P4B.1 已在 Android 14 模拟器验证 `onRevoke`/通知权限/通知 Stop/UI Disconnect/旋转；真实设备/OEM、`establish()` 返回 null、VPN 被其他应用占用时的失败路径、网络切换和 Android 直连路径仍需补验。Android 15 模拟器在 1.9 GiB 宿主上不稳定，未作为通过依据。
- gomobile 生成的 Java 名称按 gomobile 当前规则（类 `Androidbridge`、方法首字母小写）；若工具版本变化，用 `scripts/build-android.sh` 重新生成 AAR 并以生成的 API 为准，不手改生成类。

## 8. P5B 一键入网（Android 已在本地模拟器验证；iOS 仍待构建/真机验收）

- `AndroidManifest.xml` 增加 `ltmesh://join` VIEW/BROWSABLE intent filter；`MainActivity` 处理冷启动/`onNewIntent`，解析 `ltmesh://join?profile=...`，生成控制模式配置并保留本地身份。
- 客户端 `invite` 字段贯穿配置校验/保存；`mobile/androidbridge` 在配置含 `invite` 时先调用 control `Join`，已存在成员时由服务端按成员返回且不消耗邀请。
- 导入后自动保存配置并请求 `VpnService` 授权；仍需要用户系统 VPN/通知授权弹窗。邀请 token 只保存在 app 私有配置/内存，不写日志，不在表单中显示。
- P5.1 修订：导入不再隐式强制 relay；`force_relay` 仅当 profile 显式设置时生效。重连优先 control `Acquire`，仅 unauthorized 时回退 `Join`。Android 本机工具链和 APK 已重建，一键入网已在 Windows 10（19045）的 Android 14（API 34）x86_64 模拟器验证。
- 2026-12-25 本机 Android 验收：安装 AEHD 2.2 后启动 emulator 37.3.10 AVD `ltmeshwin`；使用 JDK 17.0.21.1、cmdline-tools 12.0、platform 35、build-tools 35.0.0、NDK 27.0.12077973、Gradle 8.9 和 gomobile 构建 debug APK（SHA-256 `7146c83895c16eec0502fc659c6add3beb1d43d321d1948d050dce0504264244`）。清空 app 数据后通过 `ltmesh://join` deep link 导入邀请；管理员未手工添加客户端公钥，客户端自动 Join 为动态成员并取得 `10.200.0.11`，`VpnService` 建立 `tun0`，状态为 `phase: connected`，peer `linux-peer 10.200.0.10 connected path=relay`；Android 对 10.200.0.10 连续 ping 3/3 成功（约 176 ms），随后进程强停观察到 `tun0` 移除、VPN 断开。
- 本次验收使用 `appops set com.ltmesh.android ACTIVATE_VPN allow` 预授权，未在本轮重新点击系统 VPN/通知授权弹窗；P4B.1 已覆盖首次弹出/拒绝路径。UI Disconnect 在本轮一键入网链路中未重新点击，清理验证使用进程强停；P4B.1 已验证 UI Disconnect。真实 Android 设备/OEM、Android 直连、网络切换、客户端使用的 LAN 网关路由仍未验证。iOS 构建与真机一键入网、OpenWrt 包/LuCI VM 仍待验收。
- fca5df4 修复：`ApplyLease`/`ApplyRoutes` 生成静态有效配置时清除 `invite`，避免 `control` 字段已清空但 `invite` 仍触发 control 模式校验；否则一键加入后会出现 `validate control-synced config: control is required when control-mode fields are set`。

<a id="p6-android"></a>

## 9. P6B / P6C：加入网络、日常操作与验收

1. **加入**：长按输入框粘贴管理员给出的完整 `ltmesh://join?profile=…`，点「导入并连接」。也可在系统中打开同格式链接。两条路径共用 `Androidbridge.parseJoinLink` → `joinprofile.ParseLink`，限制 4096 字节，校验版本、网络、地址、公钥及邀请。仅接受可信来源，核对确认框中的网络与控制地址；已有配置需确认覆盖。取消不会保存或连接。不自动读取剪贴板，不含扫码或相机权限；建议导入后清理系统剪贴板。
2. **状态**：首次连接按系统提示处理通知权限和 VPN 授权。连接后查看虚拟 IP、租约剩余与总时长、对端及直连/中继路径、本机服务和对端发布的 LAN 路由。无对端时即使已获得租约也不代表端到端连通。点「断开连接」并确认，或使用原前台通知的 Stop；重新连接使用已保存配置。
3. **设置**：可复制本机公钥，配置名称、control、网络、首选 IP、rendezvous、relay 与强制中继。先断开再修改；高级 JSON 非空时优先于表单，按核心校验规则保存。已有配置保存需确认，控制地址、公钥、网络变化不会自动携带旧邀请。清除仅删除本机配置，不删除身份，也不撤销服务端成员。配置读写与核心状态、日志采集在后台线程执行。
4. **日志**：手动刷新查看近期记录；界面再过滤凭证关键词和长标识。请勿公开原始日志、配置、身份、剪贴板内容或带邀请的截图。界面跟随系统深浅色；未调整 `LtmeshVpnService`、通知或路由策略。

**2026-12-25 验收**：Linux 上 `go test -tags androidtest ./mobile/androidbridge ./internal/joinprofile` 通过（含有效邀请往返及超长、错误输入不回显）。按第 2 节重新生成四 ABI AAR，Gradle 8.9 / JDK 17 `assembleDebug` 和 `apksigner verify` 通过。调试包 `dist/android/ltmesh-p6-debug.apk`，SHA-256 `69e65ae9e818bbac4bf7ddb341b6f5771bf322294e4173cc40e7a01f796c581f`；不用于生产分发。不要复用旧 AAR，新界面依赖新增桥接方法。

Android 14（API 34，x86_64）只读模拟器全新安装，使用宿主环回临时 control/relay 和测试网络：验证空邀请拒绝、系统剪贴板粘贴、确认导入、通知与 VPN 授权、动态租约及 `tun0`（`10.201.0.10/32`，MTU 1200）、日志刷新且无本次邀请或链接、切深色后 TUN 保持、断开取消/确认、TUN 移除、设置保存、运行中 VIEW 深链触发覆盖确认并取消、原配置重连、清除取消/确认及身份文件保留。结束时没有残留 VPN service，事件缓冲中未见本应用 ANR 或 crash。

**本轮边界**：单客户端，只验证了对端、服务、LAN 的空状态；未复测跨端流量、真实中继/直连路径、非空服务和 LAN 路由、冷启动深链、通知 Stop、权限撤销、设备切网、Android 15 或 OEM 真机。

## 10. P7：多网络与数字加入码（0.4.6）

- 源码 `NetworkProfiles.java` 负责保存多个网络 profile（`networks.json`）；`MainActivity` 首页「网络」卡片提供 Spinner 切换 + 数字码添加。
- 同一时间只有一个 VPN：切换当前网络即替换配置并重启/切换核心，不并行连两个网络。
- 数字加入码：输入 10 位数字码，经公开接口 `GET https://control.lt12138.top/api/join-codes/{码}` 解析为 join profile 再走原有加入流程；旧的 `ltmesh://join?profile=…` 长链接仍可用。
- 新身份/新网络需要对应网络的新数字码；换 profile 不改变本机身份。
- 版本：`versionName 0.4.6` / `versionCode 6`。
- 构建：`scripts/build-android.sh`（需要 Go、JDK 17、Android SDK 35、build-tools 35.0.0、NDK 27、Gradle 8.9、`gomobile`/`gobind`）。0.4.6 debug APK 已构建：`dist/android/ltmesh-0.4.6-android-debug.apk`（SHA-256 `c9c0797dbf9a6c195e1a66453dd1d65f39c35068bb6bba90a00d490c78d84715`），`aapt2 dump badging` 校验 package `com.ltmesh.android`、versionName `0.4.6`、versionCode `6`、label `LTMesh`，含 `arm64-v8a`/`armeabi-v7a` `libgojni.so`，debug 签名（不用于生产分发）。
- 未完成：真机多网络/数字码/切换验收；模拟器验收未重跑。
