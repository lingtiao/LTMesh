# ltmesh iOS 客户端（P6B 界面，P4C 架构）

P4C 实现个人使用的 iOS 客户端：SwiftUI App + PacketTunnel NetworkExtension，Go 核心编译为 iOS static c-archive，由 Swift 直接静态链接。目标是 TrollStore 可安装 IPA，并可选提供用户自带企业证书签名路径；不做 App Store、TestFlight、产品化发布或 macOS 桌面客户端。

本项目许可证为 MITNC-1.0；iOS 代码为 ltmesh 独立实现，没有复制 gullix-lt 的 AGPL 源码。仅参考其已验证的构建/签名模式：c-archive、`NEPacketTunnelFlow` 与 Unix socketpair、macOS `codesign` ad-hoc 签名及 synthetic entitlements。

## 1. 架构

```text
SwiftUI App (top.lt12138.ltmesh)
  ├─ Go c-archive: identity/config/validate (不启动 core)
  ├─ NETunnelProviderManager / providerConfiguration(vpn config JSON)
  └─ App Group: group.top.lt12138.ltmesh (identity.json, config.json, networks.json)
             │
             ▼
PacketTunnel.appex (top.lt12138.ltmesh.tunnel)
  NEPacketTunnelProvider
    ├─ Go c-archive (ioslib)
    │    identity/config → control acquire → PrepareVPN
    │    StartWithFD(packet socketpair fd) → mesh/relay/p2p/ACL
    │    ATTACH/Bridge: Unix SOCK_DGRAM read/write
    ├─ AF_UNIX SOCK_DGRAM socketpair
    │    Swift fds[0] ↔ Go fds[1]
    └─ NEPacketTunnelFlow.readPackets/writePackets
         ├─ readPackets: OS IP packets → socketpair → Go core
         └─ Go core IP packets → socketpair → writePackets
```

- `ioslib` 是 `package main` 的 cgo 导出包；`go build -buildmode=c-archive -o ios/PacketTunnel/libltmeshcore.a ./ioslib` 生成 `.a` 与 `libltmeshcore.h`。
- `ioslib/engine.go` 复用现有 `identity`、`config`、`control`、`mesh`、`manage` 包；`StartWithFD` 只把 socketpair fd 包成 `internal/tun/ios_packet.go` 的 `IOSPacketDevice`，不创建 `/dev/net/tun`、不执行 `ip`、不启动外部 `ltmeshd`。
- `internal/mesh/android_mesh.go` 的移动端 adapter 增加 `ios` build tag（并保留 `android`/`androidtest`），复用 `PrepareAndroidTUN`/`RunWithTUN` 的 mesh/ACL/relay/tunnel/control 逻辑；iOS 只作客户端。
- `internal/tun/ios_packet.go` 仅在 `ios`（Linux 测试用 `iostest` tag）编译；`internal/tun/ios_tun_open.go` 在 iOS 上让通用 `tun.Open` 明确失败，防止误走 TUN 驱动。
- iOS 上 `NEPacketTunnelNetworkSettings` 只设置 IPv4 本地 `/32`、MTU、peer `/32` 和授权 LAN CIDR 的 `includedRoutes`；**不安装 `0.0.0.0/0`，不设置 DNS**。LAN/forwarding/NAT 不属于 iOS；iOS 可作为客户端访问 Linux/OpenWrt 网关发布的授权 CIDR。

## 2. Go c-archive C API

所有返回字符串的函数都返回由 Go 分配的 JSON；调用方用 `ltmesh_free_string` 释放。错误通过 `{"ok":false,"error":"..."}` 返回，不暴露私钥、E2E 会话密钥、token 或明文载荷。

| C API | 用途 |
|---|---|
| `ltmesh_engine_new(config_path, identity_path, name)` | 加载/创建 App Group 内的 Ed25519 身份；不启动 core |
| `ltmesh_engine_free()` | 停止并释放进程内的唯一 Engine |
| `ltmesh_engine_load_config()` / `ltmesh_engine_save_config(json)` | 读取/原子保存配置（严格校验、0600） |
| `ltmesh_engine_export_public_key()` | 只返回 64-hex 公钥 |
| `ltmesh_engine_validate_config(json)` | 校验静态/control 配置，返回 `"config OK"` |
| `ltmesh_engine_control_acquire_config(json)` | 连接 control、获取 lease/members、发布服务/路由，返回 effective JSON |
| `ltmesh_engine_prepare_vpn(effective)` | 返回 `{"virtual_ip","mtu","routes","allow_no_peers"}`；拒绝默认路由 |
| `ltmesh_engine_start_with_fd(effective, fd)` | 接管 packet fd 并运行进程内 mesh；失败时关闭 fd |
| `ltmesh_engine_stop()` | 取消 core/control、关闭 socket/fd、等待清理 |
| `ltmesh_engine_status_json()` / `ltmesh_engine_logs_json(limit)` | 安全状态/有界脱敏日志 |
| `ltmesh_engine_state()` / `ltmesh_engine_error_message()` | 生命周期/安全错误文本 |
| `ltmesh_free_string(ptr)` | 释放 C 字符串 |

C API 构建与符号检查由 workflow 执行（`nm -gU` 检查 `ltmesh_engine_new`、`ltmesh_engine_start_with_fd`、`ltmesh_engine_status_json`、`ltmesh_engine_logs_json`）。同一套 Go Engine 逻辑在 Linux 上通过 `-tags iostest` 单测（身份、配置、`PrepareVPN`、日志不泄露私钥）和 `internal/tun` socketpair 单测验证。

## 3. PacketBridge

`PacketTunnel/TunnelProvider.swift`：

1. 从 `NETunnelProviderProtocol.providerConfiguration["config_json"]` 读取配置；若缺失则尝试 App Group 的 `config.json`。
2. 用 App Group 路径初始化 Go Engine；调用 `controlAcquireConfig` 得到 effective config，再调用 `prepareVPN` 得到虚拟 IP/MTU/routes。
3. 校验/拒绝 `0.0.0.0/0`，构造 `NEPacketTunnelNetworkSettings`：`NEIPv4Settings` 本地 `/32`、`MTU`、每个 peer/LAN prefix 的 `NEIPv4Route`；`dnsSettings=nil`。
4. `setTunnelNetworkSettings` 成功后创建 `socketpair(AF_UNIX, SOCK_DGRAM, 0, &fds)`；两端设非阻塞、`SO_NOSIGPIPE`、1 MiB `SO_RCVBUF`/`SO_SNDBUF`；`fds[1]` 交给 Go `startWithFD`，`fds[0]` 留给 Swift。
5. `packetFlow.readPackets` → Swift 将每个 IP 包写入 fds[0] → Go `IOSPacketDevice.ReadPacket`；Go `WritePacket` → Swift DispatchSource 读取 fds[0] → 按首字节 IP version 选择 `AF_INET`/`AF_INET6` → `writePackets`。
6. 错误、丢包计数通过 `NSLog` 和 `sendProviderMessage("status")` 返回；App 不在 `providerConfiguration` 中保存私钥。`stopTunnel`/失败路径取消读循环、调用 Go `stop` 并关闭 Swift fd。
7. 没有自动重连、没有 on-demand；扩展被系统终止、网络切换或 core 失败时不会伪装为 connected，用户需在 App 重新 Connect。

## 4. App/Extension 共享配置与身份

- App Group：`group.top.lt12138.ltmesh`。路径 `identity.json`、`config.json`、`networks.json`，0600。
- 自 0.4.6 起 Bundle ID/App Group 改为 `top.lt12138.ltmesh` / `group.top.lt12138.ltmesh`（原 `com.ltmesh.ios` 下的旧身份与 0.4.6 新容器不共享，需用新数字码/邀请重新加入）。`networks.json` 保存多个网络 profile，`config.json` 保存当前网络。
- App 通过 Go c-archive 初始化身份、校验/保存配置、显示公钥/状态；App 不启动 core、不建立 TUN。
- Extension 的 `providerConfiguration` 传配置 JSON（无身份私钥）；App Group 是主路径。
- 如果 TrollStore 上 App Group 容器不可用，Extension 记录错误并使用 `providerConfiguration` 的配置 + Extension 自己的 identity 容器（通过 `FileManager` 的 applicationSupport 路径），App 也会显示 warning；不会静默丢失配置。此时 App 与 Extension 的身份可能不同，需要在设备上查明并让 control 成员使用 Extension 公钥；该 fallback 尚未在真实设备上验证。
- `NETunnelProviderProtocol.providerConfiguration` 不含身份私钥或 E2E 密钥。自 P5B 起，导入邀请的配置 JSON **含 invite token**，会由原有保存流程写入配置文件并传入 `providerConfiguration`。不要分享配置、邀请链接或包含它们的截图；P6B 的界面隐藏不等于删除已保存的 token。

## 5. TrollStore 签名

`ios/App/App.entitlements` 和 `ios/PacketTunnel/PacketTunnel.entitlements` 都包含：

- `com.apple.application-identifier`: `LTMESH01.top.lt12138.ltmesh` / `LTMESH01.top.lt12138.ltmesh.tunnel`
- `com.apple.developer.team-identifier`: `LTMESH01`
- `com.apple.developer.networking.networkextension`: `packet-tunnel-provider`
- `com.apple.security.application-groups`: `group.top.lt12138.ltmesh`

Workflow 先 `xcodebuild` 以 no-codesign 构建 App/Extension，然后 `ios/scripts/sign_trollstore.sh`：

1. 对嵌套框架（当前无）签名；
2. 用 Extension entitlements 对 `PacketTunnel.appex` 做 `codesign --force --sign -`；
3. 用 App entitlements 对 `ltmesh.app` 做 `codesign --force --sign -`；
4. `codesign --verify --deep --strict --verbose=2`；
5. `ios/scripts/check_entitlements.py` 读取 `codesign -d --entitlements :-`，断言 application-identifier/team/networkextension/app group，以及 Info.plist bundle ID/NSExtension；
6. 复制 `Payload/ltmesh.app` 并 zip 成 `ltmesh-<version>-ios-trollstore.ipa`，输出 `.sha256`。

不使用 `ldid`、不交付 unsigned IPA。ad-hoc entitlements 已在 iPhone 14 Pro Max / iOS 16.6.1 / TrollStore 2 上被接受并启动 PacketTunnel；其他 iOS/TrollStore 版本仍需验证。

## 6. GitHub Actions

`.github/workflows/ios.yml` 仅支持 `workflow_dispatch`，输入：

- `signing_mode`: `trollstore`（默认）/ `enterprise`
- `version`: 默认 `0.4.0`
- `runner`: 默认 `macos-15-intel`
- `release_tag`: 可选；为空不创建 Release；拒绝覆盖 `v0.4.0`

步骤：Go c-archive → XcodeGen 2.49.1 (pinned release) → XcodeGen 生成项目 → no-codesign xcodebuild → ad-hoc codesign/entitlements/IPA → 检查 IPA → 上传 artifact；可选 `gh release create`。TrollStore artifact 名称 `ltmesh-<version>-ios-trollstore`。

企业签名分支只在 `signing_mode=enterprise` 时执行；需要 GitHub Secrets：
`IOS_ENTERPRISE_P12_BASE64`、`IOS_ENTERPRISE_P12_PASSWORD`、`IOS_ENTERPRISE_TEAM_ID`、`IOS_ENTERPRISE_APP_PROFILE_BASE64`、`IOS_ENTERPRISE_EXT_PROFILE_BASE64`，可选 `IOS_ENTERPRISE_SIGNING_IDENTITY`。它导入临时 keychain、安装 profile、检查 profile 的 networkextension/app group，然后 `xcodebuild archive` + `-exportArchive method=enterprise`。

**本仓库没有企业证书/profile；企业分支仅实现、未实际运行。** 没有企业 secrets 时 TrollStore 分支仍可正常构建；企业模式不会伪造签名。

## 7. 实际验证状态

### 已执行

- Linux 上 `go vet ./...`、`go test ./...` 通过；`go test -tags iostest ./internal/tun ./ioslib` 通过（packet socketpair 读写/非阻塞/关闭、Go 身份/配置/PrepareVPN/日志脱敏）。
- GitHub Actions run [51564556705](https://github.com/lingtiao/LTMesh/actions/runs/51564556705)（commit `d656f16`）成功：实际 runner 为 macOS ARM64 GitHub Actions runner，Xcode 16.4（16F6），iPhoneOS18.5 SDK；`macos-15-intel` 排队/不可用后改用 workflow input `runner=macos-15`，并记录该替代。Go c-archive、XcodeGen 2.49.1、无签名 App/Extension 构建、ad-hoc codesign、entitlements 检查、IPA 检查和 artifact 上传均成功。
- 实际 IPA：`dist/ios/ltmesh-0.4.0-ios-trollstore.ipa`，7,050,593 字节，SHA-256 `030e0aa0eddd2ebeda40274c09e4bf4486024396c893a484ffe06156b929539a`；app bundle `com.ltmesh.ios`、extension `com.ltmesh.ios.tunnel`、版本 0.4.0、最低 iOS 15.0。IPA 含 `Payload/ltmesh.app/ltmesh` 与 `Payload/ltmesh.app/PlugIns/PacketTunnel.appex/PacketTunnel`；未含 identity/config/token/profile/p12/Wintun/log。
- CI entitlements 检查输出：app `identifier=LTMESH01.com.ltmesh.ios team=LTMESH01 networkextension=['packet-tunnel-provider'] app_groups=['group.com.ltmesh.ios']`；extension `identifier=LTMESH01.com.ltmesh.ios.tunnel team=LTMESH01 networkextension=['packet-tunnel-provider'] app_groups=['group.com.ltmesh.ios']`；`codesign --verify --deep --strict` 通过。
- **TrollStore 真机关键验收通过（iPhone 14 Pro Max、iOS 16.6.1、TrollStore 2）**：通过 BHF-b 公网 control（`203.88.112.227:8780`）/relay（`203.88.112.227:8779`，force relay）和 Linux `host-peer`（`10.240.0.11`）测试网络，App Group `group.com.ltmesh.ios` 共享身份，iOS 取得 `10.240.0.10`。观察到 control lease、relay 会话、host-peer `peer connected`；Linux 对端 ping 3/3 成功（约 170–240 ms）；Safari 经 overlay 访问 `http://10.240.0.11:9090/` 返回 200（TCP/ACL 数据面）。App 内 Disconnect 与 iOS 设置中关闭 VPN 均导致 host-peer disconnected、relay session closed、ping 失败；两次重新 Connect 成功；App 进程重建后 VPN 仍保持连接且 ping 仍通。该结果同时确认 App Group 身份共享和 synthetic entitlements 在此 iOS/TrollStore 环境被接受。

### 仍未验证/边界

- 未验证 iOS 网络切换、直连或 rendezvous（本轮仅 force relay）、客户端访问 OpenWrt/Linux LAN 网关、真实 App Store/TestFlight；未做 iOS instrumentation/自动化测试。
- synthetic entitlements/App Group 的接受仅在该 iPhone 14 Pro Max、iOS 16.6.1、TrollStore 2 上验证，其他设备/iOS/TrollStore 版本未知。
- 企业签名分支未实际运行（无证书/profile）。
- Swift 运行时行为仅通过真实设备手工流程和 CI 编译验证，没有单元测试；Go 侧有 iostest 单测。
- 无 macOS 客户端、iOS LAN 网关/forwarding/NAT、服务代理、账号/自动更新/云托管、自动重连。

## 8. 用户侧安装步骤（已在 iPhone 14 Pro Max / iOS 16.6.1 / TrollStore 2 验证）

1. 从 GitHub Actions artifact 下载 `ltmesh-<version>-ios-trollstore.ipa` 和 `.sha256`。
2. 核对 SHA-256；在已安装 TrollStore 的 iPhone 上通过 TrollStore 打开 IPA 安装。
3. 启动 App，保存 control/relay 配置（或高级 JSON）；记录 App 显示的 64-hex 公钥。
4. 在 control 网络中把该公钥加入成员；点击 Connect 并允许 VPN 配置。
5. 若连接失败，检查 Extension 日志（App 的 Refresh extension status/logs）以及是否出现 App Group 不可用 warning；如 App Group 不可用，使用 Extension 自身公钥完成 control 成员配置。
6. 验证与 Linux/OpenWrt 节点直连或 relay、授权 TCP/ICMP、Stop/断开后的 TUN/扩展清理。

以上流程已在 iPhone 14 Pro Max（iOS 16.6.1、TrollStore 2）上完成安装、PacketTunnel 连接、overlay ICMP/TCP、断开/系统关闭 VPN 清理、重连和 App 进程重建验证；未验证项见上一节。

## 9. P5B 一键入网（代码已加入，构建/验收待执行）

- App `Info.plist` 注册 `ltmesh://` URL scheme；SwiftUI `.onOpenURL` 和 App 内“One-click join”粘贴入口解析 `ltmesh://join?profile=...`。
- 解析 profile 后构建设置 `invite` 的控制配置，调用既有 `validateConfig`/保存并自动 `Connect`；冷启动时先保存待导入配置，`prepare()` 完成后再连接。
- 导入后在 App 内只显示直接状态；邀请 token 不写日志。已存在成员的失效/已用邀请由 control `Join` 按已授权成员处理；仍会走系统 VPN 授权。
- 本阶段只完成 Swift 源码接入和 Go 侧 profile/control 测试；尚未通过 GitHub Actions 重新构建/签名 IPA，也未在 iPhone 上执行一键入网实机验收。不得将源码接入声明为真机通过。
- P5.1 修订：join profile 的 `force_relay` 现在是可选字段，缺省 false；导入不再自动强制 relay。App 重连通过 `control.AcquireOrJoin` 优先 `Acquire`，仅在 unauthorized 时回退 `Join`；邀请失效不影响已加入成员。P5.1 iOS CI 构建与真机一键入网验收仍待完成，旧 P4C 结果不能当作 P5B 通过。

## 10. P6B SwiftUI 首页与设置

- 首页使用系统蓝色、动态分组背景、16 pt 卡片圆角和 8 pt 间距网格。顶部主按钮随系统 VPN 状态切换 Connect / Disconnect；系统 VPN 与扩展 Core 状态分别显示。
- 连接后，点刷新按钮、返回前台或在前台每 15 秒读取扩展 `status`。Virtual IP 是实际地址而非用户填写的首选值；Control / lease 展示网络和快照中的剩余秒数，静态模式显示 Static。当前扩展不单独返回 `control_connected`，不能据此判断 control 实时连通性。Peers / relay 显示在线数/总数以及实际走 relay 的在线数，不将 Force relay 开关当作实际路径。断开后清空快照；无响应时显示不可用。
- One-click join 支持粘贴邀请链接或由系统打开 `ltmesh://join?profile=...`，不集成扫码或相机权限。保留 P5B 验证、保存、自动发起连接及系统授权流程。粘贴字段掩码显示，导入配置不回填到 JSON 编辑器；如需手工修改，断开后点 Switch to manual settings，再保存或连接（手工表单不带邀请）。
- Settings 下的 Identity 只展示公钥并可设置节点名；Network 配置 control、网络、地址和 rendezvous/relay；Routes 设置 Force relay 并列出运行中的 peer、路径及授权 LAN 前缀；Advanced JSON 非空时覆盖手工表单；Logs → Refresh extension logs 按需获取扩展脱敏日志，不随状态轮询读取。
- **验证边界**：Windows 上通过 App 三个 Swift 文件的 Tree-sitter 语法解析、两份 Info.plist 和两份 entitlements 的 plist 解析、URL scheme、App Group、PacketTunnel 权限、导入与连接入口静态检查。语法解析不做 Swift 类型检查。[P6B GitHub Actions](https://github.com/lingtiao/LTMesh/actions/runs/51753538116) 在 macOS 15 Intel 上编译 Release、生成 ad-hoc 签名 TrollStore IPA 并检查主程序、PacketTunnel.appex、App Group 和 packet-tunnel-provider；验证分支相对 edf8a09 仅增加临时 workflow，未发布 Release。iPhone 实机测试按要求暂缓，仍需在真机复核冷/热启动链接、粘贴入网、系统 VPN 授权、断开重连、租约更新、静态模式、路由与日志、深浅色及大字号布局。

## 11. P7：多网络与数字加入码（0.4.6）

- 源文件 `ios/App/NetworkProfiles.swift` 维护多个网络 profile 并存于 App Group 的 `networks.json`；首页「网络」区可选择当前网络并切换（同一时间只保留一个 VPN 连接，切换即替换配置并重连）。
- 数字加入码：输入 10 位数字码，经 `GET https://control.lt12138.top/api/join-codes/{码}` 取得 join profile 后按原流程加入；旧 `ltmesh://join?profile=…` 长链接仍兼容。
- 状态/日志通过 App Group 文件通道在 App 与 Extension 之间共享。
- 0.4.6 Bundle ID `top.lt12138.ltmesh`、Extension `top.lt12138.ltmesh.tunnel`、App Group `group.top.lt12138.ltmesh`；新 Bundle/App Group 产生新身份，加入网络需要新数字码。
- CI：[run 51915209790](https://github.com/lingtiao/LTMesh/actions/runs/51915209790)（commit 3b7c534）成功，产出 artifact `ltmesh-0.4.6-ios-trollstore`（7.77 MB，Actions 页面显示的 artifact digest 为 `sha256:24647291ae60945b6ee9e751de34a853f948a4b74cefd0ca395894a72d04c911`）。artifact 下载需要 GitHub 登录，当前本地 `dist/ios` 仍为最新 0.4.5，尚未取得 0.4.6 IPA 做 bundle/extension/App Group 本地检查。
- 真机多网络/数字码验收未完成。
