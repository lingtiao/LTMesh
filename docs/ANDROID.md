# ltmesh Android 客户端（P4B）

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

## 6. 构建与测试

### 当前环境结果

- Go 侧 Android 模拟构建（Linux 主机）：`go test -tags androidtest ./internal/tun ./internal/mesh ./internal/gateway ./mobile/androidbridge` 通过，覆盖：
  - fd 读写、非阻塞、Close 后读错误（socketpair 模拟 VpnService fd）；
  - `VpnService.Builder` 参数校验、peer `/32`/LAN 路由、拒绝 `0.0.0.0/0`、无默认路由；
  - control 获取 lease/members、保持 control 连接并由 `StartWithFD` 建立续租循环、Start/Stop 清理；
  - control 获取失败错误；身份/配置原子保存/0600；日志/状态不含私钥。
- 实际 Android 目标编译：`GOOS=android GOARCH=arm64 CGO_ENABLED=0 go build ./mobile/androidbridge` 通过（纯 Go 目标检查；真实 gomobile AAR 仍需 NDK）。
- **APK 未构建**：当前 Windows/Linux 环境没有 Java/JDK、Android SDK、NDK、Gradle、adb、gomobile。没有伪造 APK；`scripts/build-android.sh` 在这些工具缺失时会明确失败。Android 单元/仪器测试、`VpnService.prepare`/`establish()`/onRevoke、前台服务通知、真机/模拟器网络集成均未执行，需在具备 Android 工具链的环境完成。

### 有工具链时构建

```sh
export JAVA_HOME=/path/to/jdk17
export ANDROID_HOME=/path/to/android-sdk
export ANDROID_NDK_HOME=/path/to/android-ndk
go install golang.org/x/mobile/cmd/gomobile@latest
export PATH="$PATH:$(go env GOPATH)/bin"
sh scripts/build-android.sh
```

脚本生成 `android/app/libs/androidbridge.aar`（不提交）并执行 Gradle `assembleDebug`，输出 `dist/android/ltmesh-0.4.0-android-debug.apk`（debug 签名，仅调试）。`compileSdk/targetSdk=35`、`minSdk=24`。APK 不包含真实身份、私钥、测试 token、日志或测试配置；构建产物目录已 gitignore。

## 7. 已知限制

- 无 Android LAN 网关/forwarding/NAT；只有客户端。无 LuCI、无服务 owner 发布 UI、无默认 WAN 出口/公网 NAT。
- 不接管/代理 DNS；只安装 peer `/32` 和授权 LAN 前缀路由，不安装默认路由。
- 没有自动重连、自动更新、账号/云托管、好友系统、精细流量统计 UI、复杂隧道协议设置；不做 iOS/macOS/Windows 网关。
- Android 进程死亡/强制停止后不保留 VPN 会话；只有 Service 存活期间保持连接。首次真实设备验证需覆盖不同 Android 版本/OEM 的 `onRevoke`、通知权限、`establish()` 返回 null、VPN 被其他应用占用、网络切换和直连/relay 路径。
- gomobile 生成的 Java 名称按 gomobile 当前规则（类 `Androidbridge`、方法首字母小写）；若工具版本变化，用 `scripts/build-android.sh` 重新生成 AAR 并以生成的 API 为准，不手改生成类。
