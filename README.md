# ltmesh

`ltmesh` 是一个独立实现的轻量 P2P 虚拟组网项目，目标平台为 Windows、Linux、OpenWrt、Android 和 iOS。

**使用说明**：见 [docs/USAGE.md](docs/USAGE.md)。

**P6 界面更新**：控制面按网络管理成员、邀请和租约；Linux 节点与 OpenWrt LuCI 提供页面内 One-click join。Android 在「加入网络」粘贴链接，iOS 在 App 内导入链接，两端也支持系统深链。只有管理后台生成邀请二维码，客户端不提供相机扫码。详见[界面、入口与验收边界](docs/UI.md)。

**P7 多网络**：管理后台可新建网络（`POST /api/networks`，写回 `control.json`）；邀请 token 改为 10 位数字加入码（旧长链接兼容），新增公开解析接口 `GET /api/join-codes/{10 位数字}`；iOS/Android 0.4.6 支持保存多个网络 profile 并在当前网络间切换（同一时间单 VPN）；Linux/Windows 通过多实例脚本（`ltmesh-networks.sh` / `ltmesh-networks.ps1`）在同一主机运行多个网络，详见[使用说明](docs/USAGE.md#51-多网络同一台-linux--windows-同时运行多个网络)。

**历史里程碑**：在 P0/P1 的 QUIC/TLS 固定公钥直连、Linux/Windows TUN、P2A 的 rendezvous/UDP 打洞、P2B 的自建认证 relay/E2E 回退、P3A 的单 TUN 多 peer 组网、P3B 的自建网络控制面、P3C 的服务发布/发现/数据面 ACL、P3D/P3D.1 的 LAN 网关/子网路由、P3E 的本地管理/交付和 P4A 的 OpenWrt 24.10/25.12 网关与打包之上，完成 Android 客户端：Java/Gradle App、`VpnService` 前台服务、`VpnService.Builder.establish()` 的 TUN fd 适配，以及进程内的 Go 核心桥接（`mobile/androidbridge`）；Go 核心复用现有 identity/control/rendezvous/relay/p2p/tunnel/mesh/config/ACL，Android 只作客户端，不实现 LAN 网关。P4B.1 已在隔离 Linux 构建主机安装 Java 17、Android SDK platform 35/build-tools 35.0.0/NDK 27、Gradle 8.9 和 gomobile，实际生成 AAR 与 debug APK，并在 Android 14（API 34）x86_64 模拟器验证 VPN 授权/拒绝、`onRevoke`、前台通知及 Stop、UI Disconnect、身份/配置、旋转/进程强停清理，以及经 relay 与 Linux 对端的 ICMP/TCP 服务访问。Android 15 模拟器在 1.9 GiB 宿主上不稳定，未作为通过依据；真实设备/OEM、Android 直连、网络切换和客户端 LAN 网关访问尚未验证，APK 为 debug 签名，不可作为生产发布。P4C 新增 iOS 客户端：Go `ioslib` c-archive、SwiftUI App 与 PacketTunnel Extension、`NEPacketTunnelFlow`/`AF_UNIX SOCK_DGRAM socketpair` 桥、App Group 与共享配置、TrollStore ad-hoc codesign 与企业签名可选 workflow；GitHub Actions macOS runner 已成功生成并签名 TrollStore IPA；并在 iPhone 14 Pro Max（iOS 16.6.1、TrollStore 2）上完成真实安装、PacketTunnel 启动与连接、control/relay、Linux 对端 overlay ping、TCP/ACL、Disconnect/系统关闭 VPN 清理、重连和 App 进程重建验证。网络切换、iOS 直连、LAN 客户端访问和企业签名仍未验证。P5A 已实现控制面管理后台、邀请/动态成员加入协议和 join profile；P5B 已加入 iOS/Android 深度链接、Linux 节点 WebUI 的邀请导入；P5C 已加入 OpenWrt 原生 LuCI 页面/helper。P5B 的 Android 构建和本机一键入网已在 Windows Android 14 模拟器验证；P5C 的 OpenWrt 24.10/25.12 包构建和 VM 验收见 [OpenWrt 文档](docs/OPENWRT.md)。iPhone 真机一键入网暂缓。桌面/服务器 Linux 继续使用 systemd + iptables 网关，OpenWrt 继续使用 procd + fw4/nftables，Windows 安装脚本和 Wintun 客户端行为保持不变。`ltmeshd --manage` 提供只监听 loopback 的本地 Web 管理 API 和内嵌静态 UI，管理节点状态/peer/服务/LAN 路由、配置、日志和核心启停；Linux 提供 systemd unit、root 安装脚本和发布 tar.gz，Windows 提供管理员安装/卸载脚本、开机 logon task 和发布 zip；版本由 `VERSION` 统一。安装包不包含身份、配置、日志、状态、测试 key 或 `wintun.dll`。默认仍然优先直连；直连失败时才使用 relay。账号、断线重连、默认出口/WAN 代理、公网 NAT、服务代理/用户态 TCP 栈、远程管理/云托管、macOS、Windows 原生托盘/服务和自动升级仍不在当前阶段。项目不复用 Gullix、WireGuard 或其他上游源码；协议、身份、路由、加密和中继逻辑独立实现。

## 许可证与 Wintun 边界

本项目采用 **MIT + NO CLAUDE License (MITNC-1.0)**，SPDX：`LicenseRef-MITNC-1.0`。完整条款见 `LICENSE`。它不是 OSI 认可的开源许可证，包含针对 Anthropic/Claude 相关主体的排除条款；分发时请保留完整条款。

Windows TUN 通过用户在运行环境中提供的 `wintun.dll` 动态接入：

- Wintun 源码采用 **GPL-2.0**；官方发布包中的 `wintun.h` 标注 `GPL-2.0 OR MIT`；官方 ZIP 中的预编译已签名 DLL 另有 **Prebuilt Binaries License**（详见官方 ZIP 内 `LICENSE.txt`）。
- 本仓库**不包含、不提交、不分发** `wintun.dll`、`wintun.h`、Wintun 源码或其 ZIP 包。
- 如果未来要随产品一起分发 `wintun.dll`，必须由项目方先完成相关许可证评估或另行取得授权；本轮不做该判断，也不擅自更改本项目许可证。
- 完整事实记录和放置方式见 [`docs/WINTUN.md`](docs/WINTUN.md)。

## 当前范围（P0 + P1 + P2A + P2B + P3A + P3B + P3C + P3D + P3D.1 + P3E + P4A + P4B + P4B.1 + P4C）

- Ed25519 设备身份（公钥即节点身份）与 `--print-key`
- 自签 Ed25519 证书，TLS 1.3 双向认证，公钥固定校验
- 控制流握手：客户端发送 `LTMESH/0\n`，服务端回复 `OK\n`，之后进入数据面；握手读取受 context/显式 deadline 约束
- `quic-go` QUIC datagram 承载原始 IPv4 包
- Linux `/dev/net/tun` TUN：`/32` 虚拟地址、对端 `/32` 路由、MTU 1200、退出清理
- Windows Wintun TUN：动态加载用户提供的 `wintun.dll`，创建适配器，通过 Windows IP Helper API 配置 `/32` 地址、对端 `/32` 路由和 MTU 1200，退出时清理
- 手工 `--listen` / `--connect`、`--peer-key` / `--peer-ip` 单对端直连（P0/P1 兼容模式）
- 自建 rendezvous 服务 `ltmesh-server`：独立 Ed25519 身份、TLS 1.3 客户端证书认证、注册/查询、TTL、限流和连接/注册上限
- 客户端通过 `--rendezvous` / `--server-key` 注册和查询对端；同一 UDP socket 用于 rendezvous、打洞探测和 peer QUIC
- 认证的 UDP 打洞探测、observed/listen/reflexive 候选地址、确定性发起方、直接 QUIC/TLS 固定公钥连接
- 自建 relay 服务 `ltmesh-relay`：独立 Ed25519 身份、TLS 1.3 客户端证书认证、注册 TTL/刷新、按节点公钥路由、会话生命周期、资源限制和清理
- relay 只转发不透明的端到端加密帧；中继进程无法读取 TUN 业务 IP 明文、E2E 会话密钥或明文载荷
- 客户端 `--relay` / `--relay-key` 在直连失败后自动回退；`--force-relay` 是纯 relay 测试模式；未配置 relay 时保持原有 `direct connection failed` 行为
- 端到端加密：每会话临时 X25519、Ed25519 身份签名绑定、HKDF-SHA256、AES-256-GCM、双向独立 nonce/序列和重放拒绝
- 多 peer JSON 配置模式 `--config`：一个 TUN、一个本地虚拟 IP、多个 peer 虚拟 IP、每 peer 独立 `/32` 路由、直连/relay 混合和每 peer 独立链路
- 一个共享 UDP socket / QUIC transport、一个多 peer 直连 listener、一个 rendezvous 连接和一个 relay 连接；relay 连接可承载多个并发 E2E 会话，节点只注册一次
- 多 peer 路由按目的 IPv4 精确查找；未知目的地址丢弃并计数，不广播、不跨 peer 转发；每 peer 独立发送队列、统计和清理
- 自建控制服务 `ltmesh-control`：独立 Ed25519 身份、TLS 1.3 双向认证、独立 ALPN `ltmesh-control/1`；管理一个或多个隔离的虚拟网络，显式成员授权，自动虚拟 IP 分配/租约/续租/回收，成员与 IP 同步，服务登记/发现，以及原子持久化的控制状态文件
- 自动模式 `--config`：节点从控制服务获取虚拟 IP 和 peer 配置后先校验再打开 TUN；静态 `peers`/`virtual_ip` 配置继续保留，自动模式与静态 peer 列表互斥；`preferred_virtual_ip` 仅作为分配请求
- 服务发布 `services`：节点显式发布 TCP/UDP 服务及每 peer 公钥授权；控制服务按 TLS owner 身份登记/替换/撤销服务并提供受限服务发现；静态与自动模式均支持
- 共享 mesh 层数据面 ACL：源/目标虚拟 IP 校验、ICMPv4 Echo 连通性、已发布 TCP/UDP 服务与 peer 授权、默认拒绝、分片/其他协议丢弃、有界 TCP/UDP 返回状态表、限速元数据日志；Linux/Windows 共用同一逻辑
- LAN 网关 `lan_interface`/`lan_routes`：网关发布 LAN CIDR 和显式 `allowed_peers`；控制面按 owner 身份登记/同步/替换路由；客户端自动安装授权 LAN 路由，静态模式可从 peer 本地 `lan_routes` 获取；支持最长前缀匹配和未知目标丢弃
- Linux 网关转发/NAT：按授权 peer、目标 LAN CIDR 和 `lan_interface` 安装有界 FORWARD/NAT 规则，按需启用 `ip_forward`，退出回滚/清理且不修改 WAN 默认路由；Windows 仅支持客户端 LAN 路由，网关功能明确未实现
- P3E 管理界面与交付：`--manage` 本地管理 API/内嵌 Web UI（loopback + bearer token + CSRF/同源 + CSP）、安全配置保存/校验/备份/回滚、脱敏有界日志、核心启动/停止/重启、服务/路由/peer 状态；Linux systemd/tar.gz 安装脚本、Windows 管理员安装/卸载/开机任务；可重复发布构建与包内容检查
- P4A OpenWrt 网关与打包：24.10 opkg `.ipk`、25.12 apk-tools `.apk`（未签名，官方 SDK 打包）；procd 服务、`/etc/ltmesh` 持久配置/身份/token、loopback 管理经 SSH 隧道；fw4 原生 UCI include 的 nftables forward/srcnat 网关后端（授权 peer → 显式 LAN CIDR、按需 NAT、peer 来源兜底 DROP、`ip_forward` 保存/恢复、fw4 reload 保留规则、崩溃/停止/卸载清理）；桌面 Linux 仍为 iptables 网关
- P4B Android 客户端：`VpnService` 前台服务与通知、`VpnService.Builder.establish()` fd 适配、app 私有目录身份/配置（0600、禁止备份/外存）、Go 进程内核心桥接 `mobile/androidbridge`（control 获取/续租、`PrepareVPN` 路由/MTU、`StartWithFD`/Stop、状态/脱敏日志、公钥导出）、基本配置/状态界面；Android 只作客户端，不运行 `ltmeshd` 外部进程、不用 `/dev/net/tun` 或 `ip`、不接管 DNS/默认路由。P4B.1 完成真实工具链构建：生成 `androidbridge.aar` 与 debug APK；APK 含 `armeabi-v7a/arm64-v8a/x86/x86_64`，已在 Android 14 模拟器验证 VPN 授权/拒绝、`onRevoke`、前台通知 Stop、UI Disconnect、relay ↔ Linux 对端 ICMP/TCP 服务访问
- P4C iOS 客户端：Go `ioslib` static c-archive（不通过 gomobile）、SwiftUI App + PacketTunnel Extension、`NEPacketTunnelFlow` + `AF_UNIX SOCK_DGRAM` socketpair、App Group/`providerConfiguration` 共享配置、TrollStore ad-hoc `codesign` 与企业签名可选路径；GitHub Actions macOS runner 已生成并签名 TrollStore IPA；并在真实 iPhone 14 Pro Max（iOS 16.6.1、TrollStore 2）验证安装、PacketTunnel、control/relay、overlay ping、TCP/ACL、断开/系统关闭 VPN 清理、重连和 App 进程重建。iOS 仅作客户端，不实现 LAN 网关

- P5A 控制面管理后台与一键加入：`ltmesh-control --admin-listen` 本地/LAN WebUI/API、邀请（SHA-256 hash、TTL、一次性/有限次数、撤销）、`join` 协议、动态成员/撤销/lease 持久化、加入链接/二维码 profile；管理后台 token 与节点 manage token 分离。测试通过；P5.1 真实浏览器页面点击验收已通过。
- P5B 客户端/节点一键配置：iOS `ltmesh://` URL scheme 与邀请链接导入、Android deep link、Linux `ltmeshd --manage` WebUI 邀请导入；客户端加入后自动获取 IP/启动 VPN/核心。Go 测试通过；Android 已在 Windows Android 14 模拟器完成本机一键入网（新身份、无管理员预添加、lease、VPN、relay 对端 ping）；P6B 的 iOS IPA 已[构建并检查签名权限](https://github.com/lingtiao/LTMesh/actions/runs/51753538116)，真机一键入网暂缓。
- P5C OpenWrt 原生 LuCI：菜单/ACL/JS 视图、本机 helper（node manage token 不暴露浏览器）、邀请导入、状态/启停/日志；包依赖与内容检查脚本已更新。OpenWrt 24.10.8 `.ipk` 与 25.12.7 `.apk` 已用官方 SDK 构建，均通过包检查，并在 QEMU 24.10.8/25.12.7 VM 中完成 LuCI 登录、邀请导入、control/lease、启停和日志验收（见 docs/OPENWRT.md）。

- P5.1 验收闭环：管理后台已用 Chrome/Playwright 真实验收（登录、邀请 QR/链接、撤销、成员移除/恢复、过期/已用状态、CSP/CSRF/CORS、无控制台错误）；join profile `force_relay` 默认为 false，客户端重连优先 Acquire、仅 unauthorized 回退 Join；a3d183b 的移除成员旧邀请拒绝回归通过。iOS CI 构建/iPhone 真机一键入网仍需补齐；Android 已在本机 Windows Android 14 模拟器验证一键入网；OpenWrt 24.10.8/25.12.7 SDK 包构建和 QEMU LuCI 验收已完成；修复了 `ApplyLease` 残留 `invite` 这一有效配置校验问题（fca5df4），以及 OpenWrt 无 config 时 manager 不启动和 helper 退出码问题（8f87186、566bc10）。

当前**不包含**：账号/激活、断线重连、默认出口/WAN 代理、公网 NAT、服务代理/用户态 TCP 栈、远程管理/云托管、Windows 原生托盘/服务、自动升级、iOS 生产化发布/App Store/TestFlight、macOS 桌面；Android 和 iOS 都不实现 LAN 网关；单个 `ltmeshd` 进程本轮只加入一个控制面网络，服务端可以管理多个网络且网络间隔离；运行中成员列表变化需重启节点生效。relay 不是通用代理，不按任意 `IP:port` 转发；多 peer 模式使用节点级单 relay 连接上的多个会话，不做跨节点路由；Windows 作为 LAN 网关的 IPv4 forwarding/NAT 未实现；OpenWrt 原生 LuCI 已构建并在 QEMU 24.10.8/25.12.7 VM 验证；`.apk` 未签名（需 `--allow-untrusted` 或管理员自签）。

## 平台矩阵

| 平台 | 客户端 | LAN 网关 | 实现/打包 | 当前验证 |
|---|---|---|---|---|
| Windows | 是（Wintun 客户端） | 否 | 管理员安装脚本 + logon task，zip | 单元测试/交叉编译通过；真实管理员 TUN 受环境限制 |
| Linux（systemd） | 是 | 是（iptables） | systemd unit、tar.gz、iptables 网关 | netns/单元/race 回归通过 |
| OpenWrt 24.10 / 25.12 | 是 | 是（fw4/nftables） | 官方 SDK `.ipk` / 未签名 `.apk`、procd | 24.10.8/25.12.7 x86_64 真 VM 通过 |
| Android | 是（VpnService） | 否 | Java/Gradle App + gomobile AAR 桥接；debug APK 已构建 | Go Android-tag 测试、真实 AAR/APK、Android 14 x86_64 模拟器 VPN 授权/拒绝、onRevoke、通知 Stop、UI Disconnect、旋转/强停及 relay ↔ Linux 服务访问通过；Android 15 模拟器不稳定，真实设备/直连/网络切换/LAN 未验证 |
| iOS / iPhone（TrollStore 个人版） | 是（PacketTunnel） | 否 | Go c-archive + SwiftUI App/PacketTunnel + XcodeGen + macOS runner | CI 构建、ad-hoc codesign、entitlements/IPA 检查通过；iPhone 14 Pro Max / iOS 16.6.1 / TrollStore 2 真机安装、PacketTunnel、relay/control、overlay ping、TCP/ACL、断开/VPN 关闭清理、重连和 App 重建通过；网络切换/直连/LAN/企业签名未验证 |
| macOS 桌面 | 不支持 | 不适用 | 不新增 macOS 支持 | 本阶段不实现 |

## 构建

需要 Go 1.27+（`go.mod` 使用 Go 1.27，`quic-go v0.67.0`）。

```sh
# Linux
go build -o bin/ltmeshd ./cmd/ltmeshd
go build -o bin/ltmesh-server ./cmd/ltmesh-server
go build -o bin/ltmesh-relay ./cmd/ltmesh-relay
go build -o bin/ltmesh-control ./cmd/ltmesh-control

# Windows（在 Windows 上执行）
go build -o bin\ltmeshd.exe .\cmd\ltmeshd
go build -o bin\ltmesh-server.exe .\cmd\ltmesh-server
go build -o bin\ltmesh-relay.exe .\cmd\ltmesh-relay
go build -o bin\ltmesh-control.exe .\cmd\ltmesh-control

# 从 Linux 交叉编译 Windows 可执行文件
GOOS=windows GOARCH=amd64 go build -o bin/ltmeshd.exe ./cmd/ltmeshd
GOOS=windows GOARCH=amd64 go build -o bin/ltmesh-server.exe ./cmd/ltmesh-server
GOOS=windows GOARCH=amd64 go build -o bin/ltmesh-relay.exe ./cmd/ltmesh-relay
GOOS=windows GOARCH=amd64 go build -o bin/ltmesh-control.exe ./cmd/ltmesh-control

# OpenWrt 静态核心（fw4/nftables 后端由 openwrt build tag 选择）
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -tags openwrt -o bin/ltmeshd-openwrt ./cmd/ltmeshd

# 用官方 OpenWrt SDK 生成 24.10 .ipk / 25.12 .apk（需对应 SDK）
sh scripts/build-openwrt.sh --sdk /path/to/openwrt-sdk-24.10.8 --version 24.10 --goarch amd64 --arch x86_64 --out dist/openwrt
sh scripts/build-openwrt.sh --sdk /path/to/openwrt-sdk-25.12.7 --version 25.12 --goarch amd64 --arch x86_64 --out dist/openwrt
```

OpenWrt 的安装、procd、SSH 隧道、fw4 规则、升级/卸载和真实验证记录见 [`docs/OPENWRT.md`](docs/OPENWRT.md)。

Android 客户端需要 Java 17、Android SDK platform 35/build-tools、NDK、Gradle 8.9+、Go 1.27 和 gomobile（均为开发构建工具，不是运行时依赖）。P4B.1 实际使用 OpenJDK 17.0.21.1、Android cmdline-tools 12.0、platform 35、build-tools 35.0.0（Gradle 另自动安装 34.0.0）、NDK 27.0.12077973、Gradle 8.9、gomobile/gobind `v0.0.0-20261210021432-8278c22f72ca` 和 emulator 37.3.10。`go.mod` 用 `tool golang.org/x/mobile/cmd/gobind` 固定 gobind；升级 gomobile 后须重新生成 AAR 并校对生成 API：

```sh
export JAVA_HOME=/path/to/jdk17
export ANDROID_HOME=/path/to/android-sdk
export ANDROID_NDK_HOME="$ANDROID_HOME/ndk/27.0.12077973"
go install golang.org/x/mobile/cmd/gomobile@v0.0.0-20261210021432-8278c22f72ca
go install golang.org/x/mobile/cmd/gobind@v0.0.0-20261210021432-8278c22f72ca
gomobile init
sh scripts/build-android.sh 2>&1 | tee /tmp/ltmesh-android-build.log
# or: BUILD_LOG=/tmp/ltmesh-android-build.log sh scripts/build-android.sh
```

脚本先 `clean` 再 `assembleDebug`，生成 `android/app/libs/androidbridge.aar`（不提交）与 `dist/android/ltmesh-0.4.0-android-debug.apk`（debug 签名，仅调试；不提交）。构建日志、产物和 SHA-256 见 [`docs/ANDROID.md`](docs/ANDROID.md)。Android 的 VpnService、配置/状态界面、架构、权限、生命周期和限制见 [`docs/ANDROID.md`](docs/ANDROID.md)。Go 侧 Android 适配可用 Linux 主机测试：

```sh
go test -tags androidtest ./internal/tun ./internal/mesh ./internal/gateway ./mobile/androidbridge
go test -race -tags androidtest ./mobile/androidbridge
```

iOS 客户端不依赖本地 macOS：由 [`.github/workflows/ios.yml`](.github/workflows/ios.yml) 的 macOS runner 构建 Go c-archive、XcodeGen 项目、无签名 App/PacketTunnel，再用 `codesign` ad-hoc 签名并打包 TrollStore IPA。当前默认首选 `macos-15-intel`；本次实际使用 `runner=macos-15`（ARM64，Xcode 16.4）。架构、C API、PacketBridge、App Group、entitlements、构建/签名、真机验证与限制见 [`docs/IOS.md`](docs/IOS.md)。

## Windows 依赖：wintun.dll（用户自备）

1. 从 <https://www.wintun.net/builds/wintun-0.14.1.zip> 下载官方 Wintun 0.14.1（SHA-256：`07c256185d6ee3652e09fa55c0b673e2624b565e02c4b9091c79ca7d2f24ef51`），自行核对。
2. 按上面“许可证与 Wintun 边界”的说明确认许可义务；不要提交到版本库。
3. 选择与进程架构一致的 DLL，例如 amd64 节点使用 `wintun/bin/amd64/wintun.dll`。
4. 将 DLL 放到以下任一位置：
   - `ltmeshd.exe` 同目录；
   - `%SystemRoot%\System32\wintun.dll`；
   - 启动时通过 `--wintun-dll <路径>` 指定。

在 Windows 上创建适配器、配置虚拟地址/路由和 MTU 需要管理员权限：请从“以管理员身份运行”的 PowerShell 启动 ltmeshd。`--print-key` 不需要 TUN 或管理员权限。`ltmesh-server`、`ltmesh-relay` 和 `ltmesh-control` 只监听 UDP/QUIC，不需要 TUN 或管理员权限。缺少 DLL、DLL 路径错误、非管理员、非法虚拟 IP 等情况会输出明确错误。

## 自建 rendezvous 服务

`ltmesh-server` 只交换节点地址和在线元数据，不转发任何业务 IP 数据。

在可被节点访问的公网/测试主机上生成服务端身份并启动：

```sh
./bin/ltmesh-server --identity server.identity --print-key
# 把输出的 64 位十六进制公钥作为客户端的 --server-key

./bin/ltmesh-server --identity server.identity --listen 0.0.0.0:7778
```

需要允许节点访问 UDP 7778（或你指定的端口）。服务端使用独立的 ALPN `ltmesh-rendezvous/1`，与数据面 `ltmesh/0` 分离。客户端必须通过 `--server-key` 固定服务端公钥；服务端要求客户端提供有效的自签 Ed25519 证书，并从 TLS 连接状态取得节点公钥，不信任请求中声称的节点 ID。

服务端默认限制：单条控制消息最大 4096 字节；每连接令牌桶 10 请求/秒、突发 20；最多 1024 个并发连接、4096 个在线注册；单连接最多 8 条入站流；单请求读写超时 5 秒；注册 TTL 90 秒，客户端每 30 秒刷新。查询前必须先注册；查询只按精确公钥返回元数据，不提供节点列表。

## 自建 relay 服务

`ltmesh-relay` 是独立的认证中继进程，与 rendezvous 使用不同 ALPN（`ltmesh-relay/1`）和默认端口（UDP 7779）。它只按**目标节点公钥**把已认证节点的不透明 E2E 帧转发给已注册连接，不按任意 `IP:port` 转发，也不接受未认证客户端。

在可被节点访问的公网/测试主机上生成 relay 身份并启动：

```sh
./bin/ltmesh-relay --identity relay.identity --print-key
# 把输出的 64 位十六进制公钥作为客户端的 --relay-key

./bin/ltmesh-relay --identity relay.identity --listen 0.0.0.0:7779
```

relay 可以独立部署，也可以让 rendezvous 和 relay 使用同一个身份文件（此时客户端的 `--relay-key` 与 `--server-key` 相同），但二者仍是不同进程、不同端口、不同 ALPN。需要允许节点访问 relay 的 UDP 端口。

可用服务端参数（默认值）：`--registration-ttl 90s`、`--max-connections 1024`、`--max-registrations 4096`、`--max-sessions 1024`、`--session-setup-timeout 10s`、`--session-idle-timeout 2m`、`--max-session-bytes 67108864`。服务端默认还会限制：单条控制消息 4096 字节、单帧 8192 字节、每方向队列 32 帧、每连接控制令牌桶 10 请求/秒（突发 20）、每节点数据 2000 帧/秒（突发 4000）和 4 MiB/s（突发 8 MiB）、会话建立超时 10 秒、注册 TTL 90 秒且客户端每 30 秒刷新。

relay 的认证与路由：

- 客户端使用自己的自签 Ed25519 证书连接；relay 从 TLS 连接状态取得节点公钥，不接受请求中自称的节点 ID。
- 节点必须先 `register`；同一公钥的新连接注册会替换旧连接并关闭旧连接。
- `session_open` 必须携带目标节点公钥；relay 只在该公钥已注册时向对应连接发送 `session_request`，不解析或使用任意 IP:port。
- 目标节点必须由客户端 `--peer-key`（多 peer 配置为其 peer 允许集合）授权；目标客户端在收到 `session_request` 时会拒绝非授权发起方，因此 relay 不能把任意已注册节点变成开放代理。
- 多 peer 节点只建立一条 relay 连接并只注册一次；同一连接上可为不同 peer 建立多个并发会话，不会为每个 peer 重复注册导致旧连接被替换。relay 服务端并发处理同一连接上的多个控制请求。
- relay 日志只记录节点公钥、会话 ID、打开/关闭原因等元数据，不记录载荷、私钥、E2E 会话密钥或 TUN 明文。
- 节点断开、注册过期/替换、会话超时、目标拒绝、服务端关闭或退出时，relay 会关闭相关会话、关闭数据流并清理注册。

relay 的数据面使用每会话的 QUIC 流：客户端发送 `LTM1` + 16 字节会话 ID 后，服务端配对双方的流并逐帧转发。帧内是 E2E 握手消息或 AEAD 密文；relay 只校验版本、类型、会话 ID、序列号、长度和资源限制，不解析载荷。

## 客户端 relay 参数与回退行为

在 rendezvous 模式上增加：

```sh
--relay <RELAY_HOST:PORT>       # relay UDP 地址，启用直连失败后的 relay 回退
--relay-key <64位十六进制公钥>   # 固定 relay 服务端 Ed25519 公钥，必须与 --relay 一起使用
--relay-wait 30s                # 等待对端在 relay 注册/建立会话的时间
--force-relay                   # 跳过 rendezvous/直连，纯 relay 测试模式
```

行为：

1. 未配置 `--relay`：保持 P2A 行为。直连失败返回 `direct connection failed`，不会静默降级。
2. 配置 `--relay`（未加 `--force-relay`）：必须同时配置 `--rendezvous` 和 `--server-key`。先走 P2A rendezvous/打洞/直连；若在 `--punch-timeout` 内失败，自动关闭 rendezvous 连接并用同一个共享 UDP socket 连接 relay。
3. 直连成功：不连接 relay，relay 日志中不应出现该节点的会话。
4. `--force-relay`：纯 relay 测试模式，跳过 rendezvous 和直连；必须配置 `--relay`、`--relay-key`、`--peer-key` 和 TUN 参数。它不能与 `--direct`、`--listen`、`--connect` 同时使用；如果同时传入 `--rendezvous`/`--server-key`，这些 rendezvous 参数会被忽略。
5. relay 模式下，双方按公钥字典序确定会话发起方；发起方重试 `session_open` 直到对端注册或 `--relay-wait` 超时；响应方等待 `session_request`。
6. 会话建立后，双方在 relay 数据流上进行 3 条 E2E 握手消息（Hello/Reply/Confirm），然后才允许 TUN 数据帧；E2E 握手总超时默认 20 秒。E2E 失败、序列错误、重放、认证失败或超时都会关闭会话，不会降级为明文。

`--relay-key` 必须与 `--relay` 一起使用；`--relay`（非 `--force-relay`）必须与 `--rendezvous` 一起使用；`--force-relay` 必须与 `--relay` 一起使用。`--relay` 和 `--force-relay` 不能与 `--direct` 或手工 `--listen`/`--connect` 同时使用。

示例（两个节点都配置 rendezvous + relay，直连失败时回退）：

```sh
sudo ./bin/ltmeshd \
  --identity a.identity --name node-a \
  --rendezvous <RENDEZVOUS_ADDR>:7778 --server-key <SERVER_PUBLIC_KEY> \
  --relay <RELAY_ADDR>:7779 --relay-key <RELAY_PUBLIC_KEY> \
  --peer-key <B_PUBLIC_KEY> --udp-listen 0.0.0.0:0 \
  --punch-timeout 20s --relay-wait 30s \
  --tun ltmesh0 --local-ip 10.200.0.1 --peer-ip 10.200.0.2
```

纯 relay 测试（跳过 rendezvous/直连）：

```sh
sudo ./bin/ltmeshd \
  --identity a.identity --name node-a \
  --force-relay --relay <RELAY_ADDR>:7779 --relay-key <RELAY_PUBLIC_KEY> \
  --peer-key <B_PUBLIC_KEY> --udp-listen 0.0.0.0:0 \
  --tun ltmesh0 --local-ip 10.200.0.1 --peer-ip 10.200.0.2
```

## 多 peer 配置模式（P3A）

单 peer CLI 仍然保留；需要同时连接多个 peer 时使用 JSON 配置模式：

```sh
sudo ./bin/ltmeshd --identity a.identity --config a.json
```

Windows 管理员 PowerShell 中额外传入 `--wintun-dll`：

```powershell
.\bin\ltmeshd.exe --identity a.identity --config a.json --wintun-dll .\wintun.dll
```

`--config` 与单 peer 模式互斥：配置模式下只允许 `--config`、`--identity`、`--wintun-dll` 和 `--print-key`；任何单 peer flag（`--name`、`--listen`、`--connect`、`--peer-key`、`--local-ip`、`--peer-ip`、`--tun`、`--mtu`、`--rendezvous`、`--server-key`、`--udp-listen`、`--direct`、`--rendezvous-wait`、`--punch-timeout`、`--relay`、`--relay-key`、`--force-relay`、`--relay-wait`）与 `--config` 同时使用（且未使用 `--print-key`）会直接报错。`--print-key` 仍然优先执行，不需要 TUN、管理员权限或读取配置。配置校验在打开 TUN 之前完成；错误会指出字段路径，例如 `peers[1].public_key duplicates peers[0]`。

示例配置（节点 A 同时连接 B、C；A-B 直连，A-C 可强制 relay）：

```json
{
  "name": "node-a",
  "virtual_ip": "10.200.0.1",
  "tun": "ltmesh0",
  "mtu": 1200,
  "udp_listen": "0.0.0.0:0",
  "rendezvous": "203.0.113.10:7778",
  "server_key": "<SERVER_PUBLIC_KEY>",
  "relay": "203.0.113.10:7779",
  "relay_key": "<RELAY_PUBLIC_KEY>",
  "rendezvous_wait": "30s",
  "punch_timeout": "20s",
  "relay_wait": "30s",
  "peers": [
    {
      "name": "node-b",
      "public_key": "<B_PUBLIC_KEY>",
      "virtual_ip": "10.200.0.2"
    },
    {
      "name": "node-c",
      "public_key": "<C_PUBLIC_KEY>",
      "virtual_ip": "10.200.0.3",
      "force_relay": true
    }
  ],
  "services": [
    {
      "name": "web",
      "protocol": "tcp",
      "port": 8080,
      "allowed_peers": ["<B_PUBLIC_KEY>"]
    },
    {
      "name": "dns-lab",
      "protocol": "udp",
      "port": 5353,
      "allowed_peers": ["<B_PUBLIC_KEY>", "<C_PUBLIC_KEY>"]
    }
  ]
}
```

字段说明：

- 节点级：`name`（1..64 Unicode 字符）、`virtual_ip`（本地虚拟 IPv4）、`tun`（默认 `ltmesh0`）、`mtu`（默认 1200，范围 68..4096）、`udp_listen`（默认 `0.0.0.0:0`）、`rendezvous`/`server_key`、`relay`/`relay_key`、`rendezvous_wait`（默认 30s）、`punch_timeout`（默认 20s）、`relay_wait`（默认 30s）、`force_relay`。
- `peers`：1..64 项；每项必须有 `name`、`public_key`、`virtual_ip`；可选 `relay`（布尔，覆盖节点级 relay 可用性）和 `force_relay`（布尔，跳过该 peer 的直连）。
- `services`：0..16 项；每项必须有 `name`、`protocol`（`tcp`/`udp`）、`port`（1..65535）和 `allowed_peers`（显式 peer 公钥列表，默认空表示不授权任何 peer）。服务名称在节点内唯一；同一 `protocol+port` 不能重复，`tcp` 与 `udp` 同端口可共存；`allowed_peers` 只能包含当前配置/同步 peer 列表中的公钥，不能包含本地公钥，不能重复。静态模式在配置校验时检查成员关系；自动模式先做格式校验，控制面同步出 peer 列表后再在 `ApplyLease`/有效配置校验中检查成员关系。
- `lan_interface` / `lan_routes`（P3D，仅网关节点）：`lan_interface` 是真实存在的本机 LAN 接口名（不能是回环或 TUN）；`lan_routes` 0..16 项，每项有 `name`、`cidr`（IPv4，前缀 1..32，禁止 `0.0.0.0/0`/保留范围）、`allowed_peers` 和 `masquerade`。`lan_interface` 与 `lan_routes` 必须同时出现/同时省略；同一网关的同一 CIDR 不能重复，不同网关的重叠 CIDR 在控制面同步/静态 peer 配置校验时明确报错；CIDR 不能包含本地/peer 虚拟 IP 或 control/rendezvous/relay 端点地址。
- Peer 的 `lan_routes`（P3D，仅静态客户端本地路由配置）：客户端可在 `peers[i].lan_routes` 中显式列出该 gateway peer 后面可访问的 LAN CIDR，用于无控制服务的静态模式；自动模式由 `sync_routes` 自动填充。不同 peer 的 LAN 路由不能重叠，同一 peer 可配置嵌套 CIDR 供最长前缀匹配。
- 节点级 `relay`/`relay_key` 必须成对出现；`rendezvous`/`server_key` 必须成对出现。`force_relay`、peer 级 `relay: true` 或 peer 级 `force_relay: true` 都需要节点级 `relay` 和 `relay_key`。没有配置 rendezvous 时，每个 peer 必须启用 relay；否则配置错误。
- peer 公钥不能等于本地公钥，不能重复；peer 虚拟 IP 不能等于本地虚拟 IP，不能重复；peer 名称唯一；虚拟 IP 必须是合法 IPv4，拒绝回环、组播、广播和未指定地址。
- 配置模式仍使用 `--identity` 指定身份文件；`--wintun-dll` 仍由 CLI 提供，不写入 JSON。未知 JSON 字段、尾随 JSON、非法时长、非法 MTU 和重复/缺失字段都会报错。

运行时语义：

- **一个 TUN**：只创建一个本地 TUN，配置一个本地 `/32` 虚拟 IP；为每个 peer 创建独立的 `/32` 路由（Linux 使用 host route，Windows 使用 IP Helper API 的非持久路由）。进程退出时删除本进程创建的这些路由、地址和适配器；不会删除其他进程创建的项。
- **按目的 IP 分发**：从 TUN 读到的 IPv4 包按目的地址精确查找 peer；命中则进入该 peer 的独立发送队列，未知目的地址直接丢弃并计数/限速日志，绝不广播、不发给未配置 peer，也不做内核转发。各 peer 收到的包写入同一个 TUN。
- **每 peer 独立链路**：每个 peer 独立查询 rendezvous、尝试确定性直连和打洞；直连失败且该 peer 允许 relay 时，独立回退 relay。一个 peer 走直连、另一个走 relay 可以同时存在；一个 peer 的建立失败、断开或发送阻塞不会取消其他 peer。
- **共享资源**：一个节点只绑定一个共享 UDP socket / QUIC transport、一个 rendezvous 连接和一个 relay 连接。直连接收方只创建一个多 peer listener，TLS 认证后按客户端公钥映射到配置 peer；未配置公钥被拒绝。relay 连接只注册一次，节点在该连接上为不同 peer 建立多个并发 E2E 会话，避免重复注册替换旧连接。
- **每 peer 队列与故障隔离**：每个 peer 有独立的 probe 事件流、候选地址表、发送队列和统计；TUN 写路径也使用有界队列。慢 peer 或已断开 peer 只造成该 peer 丢包，不阻塞其他 peer。未知目的地址和队列满会分别计数。
- **清理**：peer 断开只清理该 peer 的链路和会话；进程退出时关闭所有 peer 链路、relay 多会话、rendezvous、共享 socket、多 peer listener 和 TUN，并删除本进程创建的每 peer 路由。Linux TUN 读取使用可中断的 poll 路径，退出时不会因阻塞读而挂住。

配置模式日志会显示：TUN 与 peer 数量、共享 UDP socket、多 peer listener、rendezvous/relay 注册（每节点一次）、每个 peer 的直连候选/relay 会话、peer connected/disconnected 和收发统计。日志只包含公钥、地址、会话 ID、状态和错误，不输出私钥、E2E 会话密钥或 IP 包明文。

## 自建控制服务与自动模式（P3B）

`ltmesh-control` 是独立的网络控制面进程，与 rendezvous 和 relay 分离：它处理成员授权、虚拟 IP 租约、peer 配置同步和服务元数据登记/发现，不转发任何 TUN、relay 或服务数据。它有自己的 Ed25519 身份、独立 UDP 端口（默认 7780）和独立 ALPN `ltmesh-control/1`；客户端通过 `control_key` 固定服务端公钥，服务端要求自签 Ed25519 客户端证书并从 TLS 连接状态取得节点公钥。

启动控制服务：

```sh
./bin/ltmesh-control --identity control.identity --print-key
# 把输出的公钥作为客户端的 control_key

./bin/ltmesh-control \
  --identity control.identity \
  --config control.json \
  --state control-state.json \
  --listen 0.0.0.0:7780
```

`control.json` 示例（一个服务可配置多个网络，网络之间状态、地址池和成员列表隔离）：

```json
{
  "lease_ttl_seconds": 300,
  "networks": [
    {
      "id": "net-a",
      "name": "Office",
      "cidr": "10.200.0.0/24",
      "pool_start": "10.200.0.10",
      "pool_end": "10.200.0.100",
      "reserved": ["10.200.0.1"],
      "members": [
        {"name": "node-a", "public_key": "<A_PUBLIC_KEY>"},
        {"name": "node-b", "public_key": "<B_PUBLIC_KEY>"},
        {"name": "node-c", "public_key": "<C_PUBLIC_KEY>"}
      ]
    }
  ]
}
```

- `lease_ttl_seconds` 默认 300 秒，允许 1..86400；CIDR 必须是 IPv4 `/8`../`30`；地址池必须在 CIDR 内、排除网络地址/广播地址/保留地址，大小不超过 65536；一个网络最多 64 个成员，一个服务最多 64 个网络。
- 成员只能来自管理员显式写入的 `members`；公钥重复、名称重复、非法公钥/IP、未知字段和越界配置都会在启动前报错。服务端不信任请求中自称的节点 ID。
- 状态文件默认 `control-state.json`，包含网络、成员公钥、分配的虚拟 IP、租约到期时间以及服务 owner/name/protocol/port/allowed_peers 元数据，不保存私钥、E2E 会话密钥或明文流量；写入使用临时文件 + `fsync` + 原子替换，并在支持的平台上设置 0600。
- `--state` 指向的状态文件在重启后恢复仍有效、仍属于已授权成员的租约/IP 映射；过期租约、已移除成员、越界/保留 IP 和冲突 IP 会被丢弃或重新分配。
- 移除成员：从 `control.json` 删除该成员并重启控制服务（或代码层调用 `Reload`）。被移除成员的租约被撤销，之后 `acquire`/`renew`/`sync` 返回 `unauthorized_member`，不再出现在任何成员的同步列表中，状态文件也会移除该成员。已建立的数据链路不会被控制服务主动强拆；运行中的其他节点需要重启/下一次同步应用新的 peer 列表，被移除节点自身在下一次续租或控制连接断开时退出并清理 TUN；它无法再通过控制服务启动新进程。

自动模式的客户端配置（不再手写 `virtual_ip` 和 `peers`）：

```json
{
  "name": "node-a",
  "tun": "ltmesh0",
  "mtu": 1200,
  "udp_listen": "0.0.0.0:0",
  "control": "203.0.113.10:7780",
  "control_key": "<CONTROL_PUBLIC_KEY>",
  "network": "net-a",
  "preferred_virtual_ip": "10.200.0.10",
  "rendezvous": "203.0.113.10:7778",
  "server_key": "<RENDEZVOUS_PUBLIC_KEY>",
  "relay": "203.0.113.10:7779",
  "relay_key": "<RELAY_PUBLIC_KEY>"
}
```

- 自动模式要求 `control`、`control_key`、`network` 成组出现，`peers` 必须省略；静态模式要求 `virtual_ip` 和 `peers`，不能带 control 字段。两者互斥；`preferred_virtual_ip` 仅作请求，不保证分配；控制模式下 `virtual_ip` 可作为 preferred 的兼容写法，但最终以控制服务返回为准，二者不能同时设置。
- 控制模式下 `rendezvous`/`server_key` 与 `relay`/`relay_key` 保持 P3A 语义，可分别使用不同服务身份；必须至少配置 rendezvous 或 relay（否则没有 peer 连通路径，配置报错）；节点级 `force_relay` 可让该节点的所有同步 peer 跳过直连。同步 peer 的每 peer `relay`/`force_relay` 不来自控制面，使用节点级策略。
- 客户端先完成控制面认证并调用 `acquire`，再校验控制面返回的租约和成员列表（公钥/名称/IP 唯一、IP 合法、不包含本地地址、成员数上限、自己出现在成员列表且 IP 与租约一致），并把结果转换为静态 peer 配置再次 `Validate`，最后才打开 TUN。`--print-key` 仍然不需要控制服务、TUN 或管理员权限。
- 控制连接使用独立 QUIC 连接；节点在启动后按 `min(lease_ttl/3, 30s)`（最低 100ms）续租并刷新成员列表。续租/同步结果会再次校验；租约 IP 变化、租约过期、成员被移除、控制连接断开或续租失败时，节点终止本次运行，取消 mesh 并清理 TUN、路由、socket 和所有 peer 链路，返回明确错误；**不做自动重连**。
- 节点正常/异常退出时停止续租、不主动释放租约（避免在退出/重启期间立刻丢失稳定 IP）；服务端在 TTL 到期后回收租约，因此租约有效期内的客户端重启会重新获得同一 IP。需要立刻腾出地址时等待 TTL 或由管理员调整配置/等待清理。
- 自动模式的 peer 列表在启动时应用；运行中续租发现成员列表变化时只记录日志并要求重启节点应用新列表。一个 peer 失败只影响该 peer 的链路，不影响其他 peer 或控制面续租。网络当前只有本地一个成员时，节点仍可创建仅含本地虚拟 IP 的 TUN、续租等待成员，不建立 peer 链路。
- 控制服务地址只用于 IPAM/成员/peer 配置；节点间直连仍使用 P2A 共享 UDP socket 打洞，直连失败仍走 P2B relay 与 E2E 加密。控制服务不可用时不分配 IP、不打开 TUN；控制服务不是 rendezvous、不是 relay，也不是开放代理。
- 单个 `ltmeshd` 进程本轮只加入一个 `network`；服务端可同时管理多个网络，同一公钥可在多个网络中拥有各自独立的地址池和租约。自动同步结果中的网络内成员 IP 由控制服务保证唯一和隔离；当前不提供跨网络互通。

## 服务发布与访问控制（P3C）

节点可以在自己的配置中显式发布 TCP/UDP 服务，并只允许指定 peer 访问。服务定义属于当前节点，不能为其他节点发布；`allowed_peers` 是显式公钥列表，默认不授权任何 peer。示例：

```json
{
  "name": "node-b",
  "virtual_ip": "10.200.0.11",
  "services": [
    {
      "name": "web",
      "protocol": "tcp",
      "port": 8080,
      "allowed_peers": ["<A_PUBLIC_KEY>"]
    },
    {
      "name": "dns-lab",
      "protocol": "udp",
      "port": 5353,
      "allowed_peers": ["<A_PUBLIC_KEY>", "<C_PUBLIC_KEY>"]
    }
  ]
}
```

- 服务数量上限为每节点 16 个、每控制网络 256 个；每个服务最多 64 个 `allowed_peers`。服务名称规则与节点/peer 名称一致；`protocol` 只接受 `tcp`/`udp`；端口范围 1..65535；同一节点同一 `protocol+port` 不能重复，`tcp` 与 `udp` 同端口可共存。
- 静态模式和自动控制模式都支持 `services`。静态模式要求 `allowed_peers` 全部出现在本地 `peers` 中；自动模式在控制面同步出成员列表后再次校验，未同步的 peer 会导致启动失败，不会打开 TUN。
- **服务必须由本机真实监听在节点的 `virtual_ip:port` 或 `0.0.0.0:port` 上**。ltmesh 不创建服务监听、不做 `localhost:port` 透明代理、不做端口映射；如果应用只绑定 `127.0.0.1`，它不会通过 overlay 被访问。ltmesh 只负责服务登记、发现、权限和访问过滤。
- 自动模式下，节点在取得租约并校验同步结果后、打开 TUN 之前，把自己的完整服务列表提交给控制服务；空列表也会提交，用于清除该节点之前登记的服务。控制服务从 TLS 连接身份取得 owner 公钥，只允许节点替换自己的服务列表；请求中可选的 `owner_public_key` 必须为空或等于认证身份，否则返回 `forbidden`。
- 控制服务持久化网络、owner 公钥、服务 `name/protocol/port` 和 `allowed_peers`；状态文件仍使用临时文件 + `fsync` + 原子替换和 0600 权限，不保存私钥、会话密钥或流量。服务列表是完整替换语义：重新提交会移除旧服务，提交空列表会撤销该节点全部服务；非法/超限提交不会修改旧列表。
- 服务发现只返回调用者有权看到的服务：调用者是 owner，或调用者在该服务的 `allowed_peers` 中。发现响应只包含 `owner_public_key/name/protocol/port`，不返回 `allowed_peers`；未授权成员看不到该服务元数据。发现结果不授予数据面权限，ACL 始终由本机配置强制。
- 服务所有者断开控制连接或重启时，控制面中的服务元数据不会自动删除（持久化语义）；节点重启后会在启动时重新提交本地服务列表，从而替换旧列表。所有者从网络配置中移除时，控制服务会删除其服务；从其他服务的 `allowed_peers` 中移除的成员会在重载/重启时被过滤。控制服务不可用时，服务发现可以失败，但本机 ACL 仍按本地配置强制执行；静态模式不依赖控制服务。
- 数据面 ACL 位于共享 mesh 层，Linux/Windows 行为一致。对每个 peer 的入站包：源 IPv4 必须等于该 peer 的虚拟 IP，目标 IPv4 必须是本节点虚拟 IP，否则丢弃；IPv4 分片、畸形包、非 ICMPv4 Echo Request/Reply 的 ICMP 和其他协议默认丢弃。ICMPv4 Echo Request/Reply 保持可用，保证现有 ping 测试继续工作。
- TCP 新连接必须从 SYN（不带 ACK）开始，且目标端口是本节点已发布服务、该 peer 在 `allowed_peers` 中；未发布端口、未授权 peer、未授权服务一律丢弃。TCP 连接建立后使用有界状态表，但每个后续包仍会重新检查当前服务/peer 授权，撤销授权后新包不会绕过 ACL。
- UDP 入站数据每个数据报都检查目标服务端口和 peer 授权；未发布/未授权 UDP 丢弃。本机主动发起的 TCP/UDP 连接会在发送队列接受后登记有界返回状态，允许对端返回流量进入本地临时端口；本机主动连接对端已授权服务的返回流量正常。已授权 peer 到本地服务的 TCP 连接也会登记入站状态，用于后续包和返回流量。
- 状态表上限 4096 项；TCP 状态超时 2 分钟，UDP 状态超时 30 秒；清理在数据包路径上按 10 秒间隔机会式执行，并在表满时先回收过期项。表满时新的 TCP 状态/返回流量会被丢弃（fail closed）；UDP 服务授权仍按每个数据报检查。状态表不会无限增长。
- ACL 丢弃日志只记录 peer 名称、原因、协议、源/目标端口和计数，不记录载荷、私钥或会话密钥；日志按前 5 次和每 1000 次限速。未授权包不会写入 TUN，也不会被广播或转发给其他 peer；目标不是本节点虚拟 IP 的包直接丢弃，避免把节点变成转发器。

## LAN 网关与子网路由（P3D）

网关节点把指定 LAN IPv4 子网按 peer 授权共享给 overlay。示例（node-b 是网关，LAN 接口 `lan0`，把 `192.168.2.0/24` 授权给 node-a，启用 MASQUERADE）：

```json
{
  "name": "node-b",
  "lan_interface": "lan0",
  "lan_routes": [
    {
      "name": "office-lan",
      "cidr": "192.168.2.0/24",
      "allowed_peers": ["<A_PUBLIC_KEY>"],
      "masquerade": true
    }
  ]
}
```

- `lan_interface` 必须是节点所在系统中真实存在、处于 UP 状态且带 IPv4 地址的本机接口，且不能是 `lo` 或 TUN 接口；该接口及 LAN 路由必须在本机路由表中解析到 `lan_interface`，否则启动时明确失败。`lan_routes` 每节点最多 16 条、每路由最多 64 个 allowed peer、每控制网络最多 256 条；CIDR 必须是 IPv4 `/1`..`/32`，禁止 `0.0.0.0/0`，禁止回环、组播、link-local、CGNAT、文档/保留范围；不能包含本地/peer 虚拟 IP 或 control/rendezvous/relay 端点地址。
- 同一网关重复的 CIDR 明确拒绝；同一网关的嵌套 CIDR（例如 `/24` 与 `/25`）允许，路由按最长前缀匹配，网关 ACL 对同一网关的嵌套路由取授权并集。不同网关之间相同/重叠 CIDR 在控制面当前 active 路由之间拒绝；持久化但已断开的历史 metadata 不会阻塞新的当前发布，也不会被当作当前授权。
- **在线/当前发布语义（P3D.1）**：控制服务将持久化的最近一次发布元数据与当前 active 授权分开。`publish_routes` 必须来自 owner 当前最新控制连接；新控制连接认证后，旧连接发布的路由立即可见性失效（不是当前授权），直到新连接重新 `publish_routes` 完整替换。网关断开时其 active 路由立即不再由 `sync_routes` 返回；控制服务重启后没有网关连接时，持久化旧路由不会返回给客户端，必须等网关重新连接并发布。旧连接在新连接发布后断开不会删除新连接的 active 发布；旧连接再发布返回 `stale_connection`。持久化状态文件仍保留各网关最近发布 metadata（不含 active/connection 标记）供管理与恢复参考，但持久化不等于当前可下发授权。
- 网关 ACL：从 peer 进入网关 TUN 的包必须源 IP 等于该 peer 虚拟 IP；目标若为本节点虚拟 IP，继续按 P3C 的本地 ICMP/服务 ACL 处理；目标若属于本网关发布且该 peer 被授权的 LAN CIDR，则按 LAN 级授权放行 TCP/UDP/ICMP Echo，不做 LAN 内端口过滤；未授权 peer、未授权/未发布 CIDR、其他目标、其他协议、分片/畸形包丢弃。网关不会转发 `0.0.0.0/0`、overlay、WAN 或其他未发布 LAN。
- 网关返回路径：Linux 只为已发布 LAN CIDR/`lan_interface` 安装定向 FORWARD 规则，并在 LAN 返回时按 `(lan interface, LAN CIDR, peer virtual IP, TUN)` 放行；对已配置 peer 来源在 TUN 侧增加显式 DROP 兜底，避免用户原有宽松 FORWARD 策略把 overlay 流量转到 WAN。LAN 主机返回包不会绕过网关的 NAT/转发规则。
- **Linux 网关转发/NAT**：启动时在网关 netns/主机上确认 `lan_interface` 存在/UP/IPv4 且每个 LAN CIDR 的路由经该接口解析；必要时把 `/proc/sys/net/ipv4/ip_forward` 从 0 置为 1，并记录原值，退出时恢复。`masquerade=true` 时只对 `把授权 peer 虚拟 IP 作为源、目标为指定 LAN CIDR、出接口为 lan_interface` 的流量安装 MASQUERADE 规则；`masquerade=false` 时不安装 NAT，文档要求 LAN 主机能通过网关路由回 peer overlay 地址。
- Linux 规则使用独立 `LTM3D-F...`/`LTM3D-N...` 链和唯一跳转，只新增本进程链、FORWARD/POSTROUTING 跳转及指定规则；不会 flush 用户已有链或设置 WAN 默认路由。所有 `iptables` 命令通过 `exec.Command` 参数数组执行，不拼接 shell；命令失败、接口不存在、路由不可达、`iptables` 缺失都会在启动/安装阶段明确报错并回滚。进程退出时删除自己的链/跳转并恢复 `ip_forward`，集成测试验证无残留。
- **客户端自动模式**：节点在 `acquire`/`ApplyLease` 后发布自己的 LAN 路由并调用 `sync_routes`，取得当前 active 且 owner 为本地或 `allowed_peers` 包含本地的路由；自动把非本地 owner 的授权 CIDR 合并到对应 peer 的 `lan_routes`，重新校验有效配置，然后在 TUN 上安装 CIDR 路由（Linux `ip route replace <cidr> dev <tun>`；Windows IP Helper 非持久前缀路由）。网关自身发布的 LAN 路由不会被当成本地客户端的 TUN 路由。启动时只安装控制面当前返回的 active 路由；为同时启动的网关留出最多 2 秒的发现重试窗口，但窗口内不会把网关持久化旧路由当授权。续租时若授权路由集合发生变化或发现失败，节点明确失败并清理 TUN/路由，要求重启后按新集合启动，避免保留已撤销路由。
- **静态模式**：网关继续在 top-level `lan_routes` 发布/授权；客户端可在对应 peer 的 `lan_routes` 中本地配置允许安装的 LAN CIDR。静态模式不依赖控制服务；控制服务不可用时网关转发和本机 ACL 仍按本地配置生效。客户端路由由本进程记录，退出/失败只删除本进程安装的项；不覆盖系统默认路由；未知目标在 mesh 路由表无匹配时丢弃并计数/限速日志。
- **TUN 路由与最长前缀**：客户端路由表同时包含 peer `/32` 与 peer LAN CIDR，使用最长前缀匹配（/32、/24、/25 等）；同一前缀指向不同 peer 的冲突由配置/控制面校验拒绝，路由表遇到仍未定义的相同前缀歧义时返回无匹配，不会静默选错。网关自己的 LAN CIDR 通过 `lan_interface`/内核路由转发，不安装到自身 TUN。
- 客户端 ACL 对 LAN 返回流量的要求：源必须属于该 gateway peer 被授权的 LAN CIDR（或 gateway 虚拟 IP），目标必须是本地虚拟 IP，且必须匹配本机已记录的有界 outbound flow（TCP/UDP 5 元组或 ICMP Echo id/seq）。没有 outbound 状态的 LAN 源包、未授权 gateway/LAN CIDR 的返回包、跨 gateway link 的 LAN 源包都丢弃；原本的 peer 服务访问、ICMP Echo、本机主动访问 peer 服务返回流量保持 P3C 行为。
- 已建立连接最低策略：网关 ACL 对每个入站包按当前本地 `lan_routes`/`allowed_peers` 检查；网关重启/配置重载后旧连接状态消失，新连接按新配置检查。控制面撤销/网关断开/新连接尚未发布时 active 路由不再返回；自动客户端启动不会安装持久化旧路由，运行中发现 active 路由集合变化或发现失败会失败并清理 TUN/路由；未重启的网关/客户端旧进程不会被控制面强拆，需要立即隔离时必须重启网关/相关客户端并删除旧路由。
- **Windows**：Windows 客户端支持从控制面/静态 peer `lan_routes` 安装 CIDR 前缀路由和共享 ACL；Windows 作为 LAN 网关的 IPv4 forwarding/NAT **未实现**，配置 `lan_routes` 的 Windows 节点在启动时明确报错，不会伪装成功。Windows 真实 TUN 互通仍需要管理员权限和用户提供的 `wintun.dll`。

## 管理界面、服务化与安装（P3E）

- **启动方式**：`ltmeshd --manage --config <config.json> --identity <identity.json>` 启动本地管理界面/API 和受管核心。管理进程默认只监听 `127.0.0.1:7781`；`--manage-addr` 只接受字面 loopback IP，非 loopback 会在启动前明确失败。`--manage-state-dir` 保存 token/settings，默认是配置文件所在目录；`--manage-token-file` 可显式指定 token 文件；`--manage-log-file` 可额外写受限、轮转的脱敏日志；`--manage-no-auto-start` 可用于只启动 UI。管理进程内部通过现有 `mesh.RunWithStatus`/`runControlMode` 启动核心，不复制协议逻辑；核心停止/重启使用 context 取消并等待现有 TUN、路由、NAT/iptables、peer 清理完成。
- **访问与认证**：浏览器打开 `http://127.0.0.1:7781/`，在登录框输入管理 token。token 首次启动随机生成（32 字节随机数的 64 位十六进制），保存在 `--manage-token-file`（默认 `<state-dir>/management.token`，权限 0600），日志/API/静态资源不展示 token。所有 `/api/*`（除 `/api/health`）要求 `Authorization: Bearer <token>`；写请求还要求 `X-LTmesh-CSRF: 1`，带 `Origin` 时只接受当前 loopback origin，`Sec-Fetch-Site` 跨站会被拒绝；不发送任何 `Access-Control-Allow-Origin`，`OPTIONS` 返回 405。停止/重启核心和配置回滚要求 `X-LTmesh-Confirm: true` 或 `?confirm=1`，UI 另有确认框。当前不提供远程/公网监听；如自行反向代理，token 和 TLS 边界由管理员负责。
- **状态页**：显示 name、identity public key、virtual IP、control/lease（网络、虚拟 IP、TTL/剩余 TTL）、core 运行/启动时间/上次操作/错误、每个 peer 的 direct/relay/离线状态、连接状态、tx/rx 包/字节和丢包、当前已发布服务与 LAN 网关路由、未知目标丢弃计数。数据由核心 reporter 从 `mesh.Snapshot`（原子 peer 计数）和 control lease 状态合并，API 不返回私钥、E2E/session key、token 或数据载荷。
- **配置页**：支持 control/auto 与 static 模式、网络/control/rendezvous/relay/TUN/MTU/UDP/超时、peer 表、services 与 LAN routes（allowed_peers 多选）、高级 JSON、校验、保存、恢复上一备份。配置写入先通过现有 `config.Parse`（严格 unknown-field 拒绝、完整 config 语义），保存为 0600，原子替换前把旧文件保存为 `<config>.bak`；失败/校验错误不修改旧文件。身份文件由 `--identity` 独占加载/创建，`/api/identity` 只读返回路径和公钥，没有覆盖身份的 API；安装器只在身份文件不存在时创建。
- **日志页/API**：有界内存 ring（默认最多 2000 行，`/api/logs` 最多返回 1000 行，默认 200 行）按 info/warn/error 过滤；API/日志文件写出前脱敏本地私钥 hex、`private_key/session_key/e2e_key/secret/password/token/authorization` 形式的赋值。可选日志文件使用 0600、大小上限和轮转备份。日志不记录载荷、密钥、token 或管理认证头。
- **管理设置**：`GET/PUT /api/settings` 单独保存 `wintun_dll` 路径（`<state-dir>/settings.json`，不放进会严格校验的节点 config），Windows 用户无需手写完整命令行；修改后需重启核心。
- **API 摘要**：`GET /api/status`、`GET /api/identity`、`GET/PUT /api/config`、`POST /api/config/validate`、`POST /api/config/rollback`、`POST /api/core/start|stop|restart`、`GET /api/logs`、`GET /api/services`、`GET /api/routes`、`GET/PUT /api/settings`、`GET /api/health`。详细字段见 [`docs/PROTOCOL.md`](docs/PROTOCOL.md) 第 14 节和 [`docs/DEPLOYMENT.md`](docs/DEPLOYMENT.md)。
- **Linux 安装**：发布 tar.gz 包含 Linux/amd64 二进制、systemd unit、`install.sh`/`uninstall.sh`、示例 config、README/LICENSE/部署文档。`sudo ./share/ltmesh/install.sh` 安装到 `/usr/bin`、`/etc/ltmesh`（配置/示例）、`/var/lib/ltmesh`（身份/token/settings/状态，0700）、`/lib/systemd/system/ltmesh.service`、`/usr/share/doc/ltmesh`；systemd 以 root 运行以创建 TUN 和 Linux 网关 iptables/ip_forward，日志走 journald。`--prefix DIR --no-systemd` 可用于隔离安装验证；`uninstall.sh` 默认保留配置/身份/状态，`--purge` 才会删除。也可不启用 systemd 直接用 `ltmeshd --manage` 或仅用 CLI 运行。
- **Windows 安装**：发布 zip 包含 Windows/amd64 二进制、`install.ps1`/`uninstall.ps1`、示例 config 和文档。管理员 PowerShell 执行 `install.ps1` 安装到 `%ProgramFiles%\ltmesh`、配置目录 `%ProgramData%\ltmesh`、受限状态目录 `%ProgramData%\ltmesh\state`（Administrators/SYSTEM，含身份/token/settings/log）；创建 `ltmesh Management` 开机 logon task（最高权限）和 Start Menu URL 快捷方式。**不提供原生 Windows 服务或托盘**：本阶段用管理员 logon task 后台运行管理/核心，网页界面访问 loopback；退出任务或卸载前脚本会先请求 `/api/core/stop` 做 TUN/路由清理。Wintun DLL 不入库、不打包；用户在 UI settings 配置路径或安装时传 `-WintunDll`；TUN 仍需管理员权限。卸载默认保留配置/身份/状态，`-Purge` 删除。
- **构建与包检查**：`sh scripts/build-release.sh` 读取根 `VERSION`，统一注入 `internal/version.Version`，构建 Linux/Windows 二进制并生成 `dist/ltmesh-<version>-linux-amd64.tar.gz` 和 `dist/ltmesh-<version>-windows-amd64.zip`；`scripts/check-release.py` 校验包内必需文件和禁止项（无 `wintun.dll`、无 `config.json`/identity/日志/token/state/测试文件、示例配置不含真实 64-hex key）。发布脚本不包含身份、测试 key、日志、状态或 Wintun DLL。
- **安全边界与当前限制**：管理 API 只监听 loopback；token 只存在受限本地文件，不写日志；配置/身份/日志/状态权限受限；不修改 WAN 默认路由或用户防火墙（Linux 网关仍只操作自己命名的 LTM3D 链）；远程管理、账号体系、自动升级、GUI 原生托盘、Windows 服务、其他移动端（Android 见 P4B、iOS 见 P4C）、动态热更新和断线重连不在本阶段。P3D 的 Windows 网关 forwarding/NAT 未实现限制保持不变。

## 手工直连（P0/P1 兼容模式）

不提供 `--rendezvous` 且不提供 `--relay`/`--force-relay` 时，原有 `--listen` / `--connect` 手工直连继续工作。`--direct` 可显式强制该模式；`--listen`/`--connect` 不能与 `--rendezvous`、`--relay` 或 `--force-relay` 同时使用。

先分别在两台机器上生成身份并打印公钥（这一步不需要管理员权限）：

```sh
# Linux
./bin/ltmeshd --identity linux.identity --print-key

# Windows PowerShell
.\bin\ltmeshd.exe --identity win.identity --print-key
```

交换两个 64 位十六进制公钥。在 Linux 节点 A（服务端）上：

```sh
sudo ./bin/ltmeshd \
  --identity linux.identity --name node-linux \
  --listen 0.0.0.0:7777 \
  --peer-key <WINDOWS_PUBLIC_KEY> \
  --tun ltmesh0 --local-ip 10.200.0.1 --peer-ip 10.200.0.2
```

在 Windows 节点 B（客户端，管理员 PowerShell）上：

```powershell
.\bin\ltmeshd.exe --identity win.identity --name node-windows `
  --connect <LINUX_ADDR>:7777 --peer-key <LINUX_PUBLIC_KEY> `
  --tun ltmesh0 --local-ip 10.200.0.2 --peer-ip 10.200.0.1 `
  --wintun-dll .\wintun.dll
```

## 经 rendezvous 的打洞直连

两个节点都使用同一个 rendezvous 服务，并显式配置对端公钥；不会自动连接未配置的节点。relay 参数是可选的；不配置 relay 时就是纯 P2A。

节点 A（例如公网 Linux）：

```sh
sudo ./bin/ltmeshd \
  --identity a.identity --name node-a \
  --rendezvous <RENDEZVOUS_ADDR>:7778 \
  --server-key <SERVER_PUBLIC_KEY> \
  --peer-key <B_PUBLIC_KEY> \
  --udp-listen 0.0.0.0:0 \
  --tun ltmesh0 --local-ip 10.200.0.1 --peer-ip 10.200.0.2
```

节点 B（例如 NAT 后的 Linux，或管理员 PowerShell 中的 Windows）：

```sh
sudo ./bin/ltmeshd \
  --identity b.identity --name node-b \
  --rendezvous <RENDEZVOUS_ADDR>:7778 \
  --server-key <SERVER_PUBLIC_KEY> \
  --peer-key <A_PUBLIC_KEY> \
  --udp-listen 0.0.0.0:0 \
  --tun ltmesh0 --local-ip 10.200.0.2 --peer-ip 10.200.0.1
```

Windows 节点额外传入 `--wintun-dll .\wintun.dll`（若 DLL 已在可执行文件同目录可省略）。`--udp-listen` 是**同一个** UDP socket：它既连接 rendezvous，也发送/接收打洞探测，并承载最终 peer QUIC 连接；配置 relay 后，它还被 relay 客户端用于连接 relay。服务端观察到的源地址就是该 socket 的 NAT 映射地址，因此可以用于后续打洞；客户端还会把实际绑定的 listen 地址作为候选（`0.0.0.0` 通配地址会被跳过）。如果希望额外通告某个局域网地址，可把 `--udp-listen` 设为具体本地 IP 和端口。

节点启动后日志会显示：UDP socket 本地地址、rendezvous 连接、注册成功及 observed/listen 地址、查询到的对端地址、打洞候选、探测来源、拨号/接受结果和最终直连地址。配置 relay 后还会显示 direct 失败原因、relay 注册、relay 会话 ID、发起方/响应方角色和最终 `remote=relay:<session-id>`。默认等待对端注册 30 秒（`--rendezvous-wait`），打洞/直连超时 20 秒（`--punch-timeout`），relay 等待 30 秒（`--relay-wait`）。直连失败且未配置 relay 时返回明确的 `direct connection failed` 并清理 TUN、路由和 socket；配置 relay 时先尝试 relay，relay 也失败才返回错误。

验证连通性：

```sh
# Windows（管理员 PowerShell）
ping 10.200.0.1
ping -l 1172 10.200.0.1

# Linux
ping -c 2 10.200.0.2
ping -c 1 -s 1172 10.200.0.2
```

1172 字节 ping payload 加上 8 字节 ICMP 头和 20 字节 IPv4 头正好是 1200 字节 IP 包。默认 TUN MTU 为 1200。

按 `Ctrl+C` 退出后，进程会停止转发、关闭数据面/relay 会话、结束 rendezvous/relay 注册、关闭共享 UDP socket、关闭 TUN/Wintun 适配器，并删除本进程创建的每 peer `/32` 路由、虚拟地址和适配器。Windows 防火墙不由 ltmesh 修改；若 Linux→Windows 的 ping 被防火墙阻断，请在测试环境中按需允许该虚拟适配器上的入站 ICMPv4 Echo。

## 测试

```sh
go vet ./...
go test -count=1 ./...
go test -race -count=1 ./internal/e2e ./internal/relay ./internal/p2p ./internal/rendezvous ./internal/tunnel ./internal/config ./internal/mesh ./internal/control
```

Linux 隔离网络演示：

```sh
# P0/P1 手工直连回归
sudo sh scripts/demo-netns.sh

# P2A：rendezvous + 单侧 NAT 打洞 + TUN 双向 ping
sudo sh scripts/demo-rendezvous-netns.sh

# P2A 诊断：双方都在 Linux MASQUERADE NAT 后（端口受限 NAT，预期失败）
sudo sh scripts/demo-rendezvous-double-nat.sh

# P2B：双侧 NAT，直连失败后自动 relay 回退
sudo sh scripts/demo-relay-double-nat.sh

# P2B：--force-relay 强制走 relay
sudo sh scripts/demo-relay-force.sh

# P2B：直连成功时不建立 relay 会话
sudo sh scripts/demo-relay-direct.sh

# P2B：relay 关闭后双方失败并清理 TUN
sudo sh scripts/demo-relay-shutdown.sh

# P3A：三节点多 peer（A 同时连接 B/C；A-B 直连；A-C 使用 per-peer force_relay 确定性 relay；B-C ping；停止 B 后 A-C 仍可用）
sudo sh scripts/demo-multipeer-netns.sh

# P3B：控制服务 + 三节点自动虚拟 IP/成员同步（A-B 直连；A-C/B-C relay；客户端与控制服务重启、未授权节点、成员移除）
sudo sh scripts/demo-control-netns.sh

# P3C：三节点服务发布/发现/ACL（TCP/UDP、直连与 relay、本机主动连接、撤销授权、控制服务不可用时的静态 ACL）
sudo sh scripts/demo-services-netns.sh

# P3D：LAN 网关 + 真实 LAN 主机（直连/relay 授权访问、未授权/未发布/默认路由、NAT 与无 NAT、撤销、控制面不可用、规则清理）
sudo sh scripts/demo-gateway-netns.sh

# P3E：本地管理 API/内嵌 UI（token/CSRF/loopback、配置保存/备份、日志脱敏、核心启停/重启、TUN/iptables/ip_forward 清理）
sudo sh scripts/demo-manage-netns.sh

# P3E：构建 Linux tar.gz 与 Windows zip 并检查包内容（无 wintun.dll/身份/日志/状态/测试文件）
sh scripts/build-release.sh

# P4A：OpenWrt 后端单测（不需要 fw4，只验证 nft 规则生成）
go test -tags openwrt ./internal/gateway
```

这些脚本要求 root、`ip`、`ping` 和 `/dev/net/tun`；double-NAT/单侧 NAT 相关脚本还要求 `iptables`，控制面脚本还要求 `timeout`，P3C 服务脚本还要求 `python3`，P3D 网关脚本要求 `python3` 和 `iptables`（网关转发/NAT），P3E 管理脚本要求 `curl`、`python3` 和 `iptables`。脚本自行创建/删除 netns、veth、bridge、NAT 规则、临时身份、临时配置、状态文件和日志，退出时清理进程。`demo-relay-*`、`demo-multipeer-*`、`demo-control-*`、`demo-services-*`、`demo-gateway-*` 和 `demo-manage-*` 脚本使用本仓库构建的 `bin/ltmeshd`、`bin/ltmesh-server`、`bin/ltmesh-relay` 和 `bin/ltmesh-control`。

Windows 单元测试覆盖 Wintun DLL 查找、配置校验、IP Helper 行构造（含 LAN 前缀路由）、Wintun packet ring 缓冲区释放和 Windows 网关明确未实现检查，不依赖真实管理员权限。P2B/P3A/P3B/P3C/P3D/P3E 的 e2e、relay、p2p、rendezvous、tunnel、control、gateway、manage、config、mesh 单元测试也可在 Windows 上运行；Windows `ltmesh-relay`、`ltmesh-control` 和 `ltmeshd --manage` 可在非管理员会话启动管理监听/管理 API。真实 Windows/Linux 双机 TUN 联调（单 peer、多 peer、自动 IP/配置同步、服务授权或 LAN 路由/网关）需要在管理员 PowerShell 中手动执行。

## 当前验证状态

- Linux `go vet ./...`、`go test -count=1 ./...`、`go test -tags openwrt ./internal/gateway` 通过；`-race` 在 `e2e`、`relay`、`p2p`、`rendezvous`、`tunnel`、`config`、`mesh`、`control`、`gateway`、`manage`、`version` 上通过。
- Linux netns 手工直连回归通过：双向 ping 与 1172 字节 payload。
- Linux netns 单侧 NAT 集成通过：公网节点 + MASQUERADE 后的节点经 rendezvous 注册/查询、UDP 打洞、QUIC 固定公钥认证，双向 ping 和 1172 字节 payload 通过。日志显示公网节点先尝试 observed 地址失败，随后从对端探测包学习到 reflexive 地址并直连成功。
- Linux netns 双侧 NAT 集成通过：直连在 `--punch-timeout` 内失败后自动回退 relay；relay 认证/注册/会话/E2E 握手成功；双向 ping 和 1172 字节 payload 通过。日志显示 direct 失败原因、relay session ID 和最终 `remote=relay:<session-id>`。
- Linux netns `--force-relay` 通过：两个节点在同一个可直连的 L2 上，仍只使用 relay 会话，双向 ping 和 1172 字节 payload 通过。
- Linux netns 直连优先通过：配置了 relay，但直连成功；relay 日志没有 `relay session opened`。
- Linux netns relay 关闭清理通过：杀掉 relay 进程后双方转发失败并退出，netns 内 `ltmesh0` 已被删除。
- Linux netns 三节点 P3A 集成通过：A 同时连接 B、C；A-B 走直连，A-C 使用 per-peer `force_relay` 确定性走 relay；B-C 可 ping（必要时可回退 relay）；每个节点都有两个独立 `/32` peer 路由；A↔B、A↔C、B↔C 双向 ping 和 1172 字节 payload 通过；停止 B 后 A-C 仍可通信，B 的 TUN 已清理；进程和 netns 无残留。
- Linux netns P3B 控制面集成通过：控制服务启动并按显式成员表分配 10.200.0.10/.11/.12，A/B/C 自动获得不同虚拟 IP、同步 3 个成员并建立 A-B 直连和 A-C/B-C relay 链路；双向 ping 和 1172 字节 payload 通过；客户端重启保持虚拟 IP；停止控制服务后节点退出并清理 TUN，重启控制服务后租约/成员关系保持；未授权节点 D 在打开 TUN 前失败；移除 C 后 A/B 仍保持原 IP 且同步列表变为 2 个成员，状态文件不再包含 C，C 的新连接在打开 TUN 前返回 `unauthorized_member`；进程和 netns 无残留。
- Linux netns P3C 服务 ACL 集成通过：自动模式下 B 发布 TCP 8080（仅 A）、TCP 8081（仅 C）、UDP 5353（A/C）和 UDP 5354（仅 A），A 发布 TCP 9090（仅 B）；A 经直连访问 B 的 8080/5353 成功，C 经 relay 访问 B 的 8081/5353 成功；C 访问 B 的 8080/5354、A 访问 B 的 8081、A/C 访问未发布端口 9999 均被丢弃；B 主动连接 A 的 9090 返回流量正常；撤销 C 的授权并重启节点后，C 访问已移除的 8081 和已撤销的 5353 失败，A 仍可访问；停止控制服务后，静态模式 A/B/C 仍按本地 ACL 放行 A、拒绝 C，且未发布端口被丢弃；进程、TUN、netns 和临时文件无残留。
- P3C 服务配置/控制面单元测试覆盖：重复服务名/端口、非法 protocol/port、服务数量上限、allowed_peers 不在成员列表/重复/包含 owner、owner 字段越权、服务发布替换/空列表撤销、服务发现仅返回 owner 或授权 peer 且不返回 allowed_peers、服务状态在拒绝/重启后的持久化、成员移除后 allowed_peers 过滤和 owner 服务清理、多网络隔离、网络服务总数上限、控制服务不可用时 ACL 独立生效。
- P3C ACL 单元测试覆盖：源 IP 伪造、目标 IP 非本地、分片/畸形包、ICMP Echo 放行/其他 ICMP 丢弃、TCP SYN 授权/未授权/未发布端口、TCP 非 SYN 无状态丢弃、已授权 TCP 连接后续包、撤销授权后的已建立状态、UDP 授权/未授权/未发布端口、本机主动 TCP/UDP 返回流量、已授权服务返回流量、状态超时/上限/清理、未发布端口即使本机有监听仍丢弃、并发/race 和状态表上限。
- relay 单元测试覆盖：服务端/客户端 TLS 固定公钥与自签证书、未认证客户端拒绝、非自签客户端拒绝、未注册目标拒绝、错误 peer key 拒绝、单节点单连接多会话、目标映射、会话关闭隔离、控制与帧封装、消息/帧大小、控制限流、最大连接/注册/会话、会话建立/空闲超时、会话字节预算、数据速率、队列容量、转发载荷不包含 TUN 明文、关闭后资源清理和 goroutine 检查。
- Linux netns P3D 网关集成通过：网关 B 在真实 LAN 接口 `lan0` 上发布 `192.168.2.0/24`，A（直连）和 C（relay）获授权后可访问 LAN 主机 `192.168.2.50/.51` 的 TCP/UDP/ICMP；未发布 `192.168.3.0/24`、无默认路由的公网目标和未授权流量被丢弃；撤销阶段确定性复现“C 在 B 重新发布前先启动并完成路由同步”：控制服务确认 B 旧连接断开后 C 未得到旧路由，B 重连发布仅允许 A 的新列表后 A 获得路由、C 不得路由；C 强制本地路由仍被网关 ACL 拒绝；停止控制面后静态模式 A 通过本地 peer `lan_routes` 在 `masquerade=false` 下访问 LAN，C 本地配置的路由仍被网关 ACL 拒绝；网关退出后 `LTM3D-*` FORWARD/NAT 链和跳转清理、`ip_forward` 恢复原值、客户端 TUN 清理；进程、netns、LAN 服务无残留。
- P3D.1 active 路由生命周期单元测试通过：网关断开后 `sync_routes` 立即不返回其路由但持久化 metadata 保留；重连未发布前不可见；控制服务重启后仅有持久化 state、无 active，客户端不获得旧路由；重连发布新 allowed_peers 完整覆盖旧授权；新连接认证后旧连接路由隐藏且旧连接发布返回 `stale_connection`；旧连接断开不删除新连接发布；旧持久化 CIDR 不阻塞其他网关当前发布，但 active 网关重叠被拒绝；state 不含 active/connection 标记；路由过滤/多网络/成员移除/Reload 保留 active 语义不回退。
- P3D 配置/控制面/路由单元测试覆盖：`lan_interface`/CIDR/保留范围/默认路由/重叠/嵌套/数量上限与 allowed_peers；最长前缀 `/16` 与 `/24`、同前缀不同网关歧义不静默选路、未知目标丢弃；网关 ACL 授权/未授权 peer、发布/未发布 LAN、源伪造；客户端 LAN 返回源地址 + outbound 状态、无状态/跨网关 LAN 源丢弃、gateway 虚拟 IP 返回、ICMP Echo id/seq、与 P3C 服务 ACL 不冲突；Linux 网关规则生成、失败回滚、链/跳转清理；控制面 route 发布/同步/撤销/持久化/owner 认证/多网关冲突/网络路由上限；客户端 ApplyRoutes 清除旧路由与路由集合变化检测；Windows 网关显式未实现和客户端前缀路由行构造。
- Linux netns P3E 管理集成通过：隔离 netns 中启动 control/rendezvous/relay、manager 和 peer；manager 拒绝 `0.0.0.0` 管理监听，创建 0600 token/identity/日志/config，loopback API 对无 token 返回 401、跨源/缺 CSRF 返回 403、无 CORS 头；内嵌 UI/JS 可访问且显示状态、lease、已连接 peer（direct/relay 路径与统计）、LAN route；配置 validate/保存/backup/unknown-field 拒绝、运行中保存提示重启；日志 API/文件脱敏并限制行数；API stop 后 TUN、`LTM3D-*` filter/nat 规则和 `ip_forward` 全部清理；API start/restart 重新安装 TUN/规则并使用新配置；manager SIGTERM 后同样清理，token/identity/log/config 权限为 0600。脚本重复通过，无进程/netns 残留。
- P3E 管理单元测试通过：非 loopback 地址拒绝、token/health/CSRF/Origin/Sec-Fetch-Site/CORS、配置未知字段/非法值/原子替换/备份/回滚/0600、身份文件不被 API/配置修改、status 与 fake core 的 lease/peer/service/route 一致、核心启动/停止/重启、settings 持久化、日志脱敏/过滤/轮转、API 不返回私钥/token、版本与 VERSION 一致。
- 发布包验证通过：`scripts/build-release.sh` 生成 `ltmesh-0.4.0-linux-amd64.tar.gz` 与 `ltmesh-0.4.0-windows-amd64.zip`，`check-release.py` 检查必需文件和禁止项（无 wintun.dll/config/identity/日志/token/state/测试二进制，示例配置无真实 64-hex key）；Linux `--prefix` 安装、默认卸载保留 config/identity、`--purge` 删除配置/状态均验证；systemd unit 通过加载/verify（宿主 snapd 的无关警告除外）；PowerShell 脚本语法解析通过，非管理员执行 install.ps1 明确报管理员权限错误。
- P4A OpenWrt 包验证通过：官方 24.10.8/25.12.7 x86_64 SDK 生成 `dist/openwrt/ltmesh-0.4.0-openwrt-24.10-amd64.ipk`（opkg `.ipk`，gzip tar）和 `ltmesh-0.4.0-openwrt-25.12-amd64.apk`（apk-tools ADB，未签名）；`scripts/check-openwrt-package.py` 检查必需文件/无真实 config/identity/token/日志/state/Wintun/64-hex 示例 key、ipk metadata/依赖/conffiles/scripts 和 apk metadata/依赖/scripts，均通过；24.10 还完成 r1→r2 真实 `opkg` 版本升级且 config/identity 不变。
- P4A OpenWrt VM 验证通过（官方镜像 QEMU/KVM，隔离 user-net + hostfwd）：24.10.8 与 25.12.7 均完成真实安装（opkg/apk）、procd 启停/重启/崩溃 respawn、SSH 隧道管理 API/UI、control/relay 自动 IP/peer、服务 ACL、授权 peer 到 LAN 主机 ICMP/TCP/UDP（`masquerade=true`）、未授权 peer/未发布 CIDR/无默认路由拒绝、`fw4 reload` 保规则、停止/崩溃/卸载后 TUN/fw4/UCI/`ip_forward` 清理；首次启动自动创建 0600 identity/token，重启后 config/identity hash 不变；24.10 直接卸载和 25.12 `apk del` 的自定义 prerm 清理 UCI include 通过；25.12 完成 `apk add --allow-untrusted` 与 r1→r2 真实版本升级（配置/身份保留，升级后按 OpenWrt 升级语义重启服务）；包内无真实身份、配置、token、日志或测试 key。详见 [`docs/OPENWRT.md`](docs/OPENWRT.md)。
- P4A 跨架构：`GOOS=linux GOARCH=arm64` 与 `GOARCH=arm GOARM=7` 的 `ltmeshd -tags openwrt` 静态交叉编译通过；未生成/实测 arm64/armv7 OpenWrt SDK/VM 包（需对应目标 SDK）。
- P4B Go/Android 适配：`go test ./...`、`go vet ./...`、`go test -tags androidtest ./mobile/androidbridge` 和 race（mesh/gateway/androidbridge）通过；覆盖 fd 读写/非阻塞/Close、`VpnService` Builder 地址/MTU/路由校验（拒绝 `0.0.0.0/0`）、control lease/成员获取与保持连接、Start/Stop 清理、control 获取失败错误、配置原子保存/0600、日志/状态不含私钥；`GOOS=android GOARCH=arm64 CGO_ENABLED=0 go build ./mobile/androidbridge` 通过。`go vet ./...`/`go test -count=1 ./...` 与 P0–P4A 回归保持通过。
- P4B.1 Android 工具链/APK 验证通过：隔离 Linux 构建主机（Ubuntu 22.04，Go 1.27.0、OpenJDK 17.0.21.1、cmdline-tools 12.0、platform 35、build-tools 35.0.0/34.0.0、NDK 27.0.12077973、Gradle 8.9、gomobile `v0.0.0-20261210021432-8278c22f72ca`、emulator 37.3.10）实际运行 `scripts/build-android.sh`；生成 27,947,478 字节 AAR（4 ABI `libgojni.so`）和 `ltmesh-0.4.0-android-debug.apk`，APK SHA-256 `80ecd46685ad159f54f2bbff9f5b2f9b0459c5778ec293ca63948b64645532fd`。APK 校验：compile/targetSdk 35、minSdk 24、package `com.ltmesh.android`、ABI `armeabi-v7a/arm64-v8a/x86/x86_64`、Android Debug v2 签名、无真实 identity/config/token/log/Wintun/密钥文件；Manifest 含 `BIND_VPN_SERVICE`、`exported=false`、`foregroundServiceType` specialUse 与 FGS subtype。
- P4B.1 Android 14（API 34）x86_64 模拟器验证通过：Go 桥接生成身份且仅显示 64-hex 公钥；配置加载/保存/非法配置拒绝；通知权限授权流程；`VpnService.prepare` 弹窗、拒绝后无 service/TUN；允许后建立 `tun0`（10.200.0.10/32、MTU 1200）、前台 specialUse 通知（Connected + Stop）；通知 Stop、UI Disconnect、进程强停、屏幕旋转后状态检查以及 `onRevoke`（通过第二个测试 VPN 触发）均清理 TUN/service/通知，状态记录 `VPN permission revoked`，无自动重连。经 control 取得租约并强制 relay 连接 Linux 对端 10.200.0.11：双向 ICMP、Android 经授权 TCP 9090 服务访问通过，应用状态显示 `peer host-peer ... connected path=relay`，relay 日志出现会话建立/关闭。验证用临时工具、身份、配置、控制/relay/peer 进程和模拟器均未写入仓库。
- P4B.1 未完成/边界：Android 15（API 35）模拟器在 1.9 GiB 宿主机上系统服务/UI 不稳定，未作为通过依据；未在真实 Android 设备/OEM、Android 直连（模拟器 NAT 仅验证 relay）、网络切换、`establish()` 被其他 VPN 占用、客户端 LAN 网关访问上验证；没有 Android instrumentation 测试；APK 为 debug 签名，不能用于生产分发。P4C 见下。
- P4C iOS 构建/签名/真机验证通过：GitHub Actions run [51564556705](https://github.com/lingtiao/LTMesh/actions/runs/51564556705)（commit `d656f16`），实际 runner macOS ARM64 GitHub Actions、Xcode 16.4（16F6）、iPhoneOS18.5 SDK、Go 1.27；`macos-15-intel` 排队/不可用后改用 `runner=macos-15`。成功完成 iOS c-archive（`ioslib`，C 导出符号检查）、XcodeGen 2.49.1、无签名 App/PacketTunnel、`codesign` ad-hoc 签名、entitlements/IPA 检查和 artifact 上传。IPA `dist/ios/ltmesh-0.4.0-ios-trollstore.ipa` 为 7,050,593 字节，SHA-256 `030e0aa0eddd2ebeda40274c09e4bf4486024396c893a484ffe06156b929539a`；app `com.ltmesh.ios`、extension `com.ltmesh.ios.tunnel`、iOS 最低 15.0；IPA 无 identity/config/token/profile/p12/Wintun/log。`codesign --verify --deep --strict` 通过；app/extension entitlements 均含 `LTMESH01` team、`packet-tunnel-provider`、`group.com.ltmesh.ios`，application-identifier 分别为 `LTMESH01.com.ltmesh.ios`/`LTMESH01.com.ltmesh.ios.tunnel`。
- P4C iOS 真机验证通过（关键验收）：iPhone 14 Pro Max、iOS 16.6.1、TrollStore 2；TrollStore 安装 IPA 后 App 启动并生成身份。通过 BHF-b 公网 control/relay（force relay）与 Linux host-peer（10.240.0.11）组成测试网络，iOS 取得 10.240.0.10：control lease、relay 会话、host-peer `peer connected` 均出现；Linux 对端双向 ping 成功（约 170–240 ms），Safari 经 overlay 访问 `http://10.240.0.11:9090/` 返回 200，证明 TCP/ACL 数据面通过。App Disconnect 和 iOS 设置中关闭 VPN 均观察到 host-peer disconnected、relay session closed、ping 失败；两次重新 Connect 均成功；App 进程重建后 VPN 保持连接且 ping 仍通。App Group 共享身份、synthetic entitlements 被 iOS/TrollStore 接受、PacketTunnel/Go core 启动也由此确认。
- P4C 未验证/边界：未测试 iOS 网络切换、直连/rendezvous（本轮仅 force relay）、客户端访问 Linux OpenWrt/LAN 网关、企业证书签名（无 p12/profile）；未做 iOS instrumentation；IPA/app 的 synthetic entitlements 仅在该 iPhone 14 Pro Max/iOS 16.6.1/TrollStore 2 环境验证，其他 iOS/TrollStore 版本/设备未知；未验证 App Store/TestFlight、macOS 客户端、自动重连。`macos-15-intel` 排队/不可用，CI 实际使用 `macos-15`（macOS ARM64、Xcode 16.4）；TrollStore 真机验收已通过，但企业签名仍未实测。
- Windows 交叉编译、`GOOS=windows go vet ./...` 和 Windows 上的 e2e/relay/p2p/rendezvous/tunnel/identity/tun/wintun/control/gateway/manage/config/mesh/version 单元测试通过；Windows `ltmesh-relay` 和 `ltmesh-control` 在非管理员会话启动监听并输出公钥；Windows 非管理员可启动 `ltmeshd --manage` 的管理 API/UI（缺 config 时 core 不启动、start 返回 409），token 文件生成；Windows `ltmeshd` 控制模式非法配置在 TUN 之前失败，自动模式成功连接控制服务并取得 10.200.0.10 租约后，在 TUN 创建阶段明确报告缺少 Wintun DLL/管理员权限。
- 当前开发环境（Windows BHF）是普通权限会话，无法创建 Wintun/真实 TUN 适配器，因此**尚未在本环境实机通过 Windows↔Linux 的 TUN ping/服务/LAN 路由/网关**；Windows 原生托盘/Windows Service 未实现，本阶段使用管理员 logon Scheduled Task。P1 的手工直连 Windows↔Linux TUN 基线此前已由项目方验证；本轮未重新执行该管理员级实机测试。详见 [`docs/WINTUN.md`](docs/WINTUN.md) 和 [`docs/DEPLOYMENT.md`](docs/DEPLOYMENT.md)。
- P3A 单元测试覆盖：配置解析/校验（重复 key/IP、本地同 key/IP、非法 IP、peer 上限、未知字段、时长、MTU、relay/force_relay 组合）、多 peer 路由查找与未知目的丢弃、A→B 不走 C、多 peer probe 允许集合、多 peer listener 按 TLS 公钥分派、共享 socket 反射候选直连、relay 单连接多会话和关闭隔离、并发 map/race 与 goroutine 清理。
- P3B 控制面单元测试覆盖：网络 CIDR/地址池/保留地址/成员上限校验、多网络隔离、稳定 IP、并发获取唯一性、池耗尽、续租/过期回收、preferred 请求、状态文件权限与无私有密钥、服务器重启持久化、重复状态 IP 重分配、未授权成员拒绝、坏服务端公钥/无客户端证书拒绝、成员移除/Reload 撤销、协议消息上限与畸形请求、自动 peer 同步结果校验、静态/自动模式互斥、控制面已知错误码。
- P7 多网络（进行中）：控制面新增 `POST /api/networks` 新建网络（写回 `control.json`，`ltmesh-control` 重启后保留）；邀请 token 改为 10 位数字加入码，旧长链接继续可用；新增公开接口 `GET /api/join-codes/{10 位数字}`；Nginx 在 `control.lt12138.top` 对 `/api/join-codes/` 启用 `limit_req`（需配合 Cloudflare real-IP 才能按真实来源 IP 生效）。iOS/Android 0.4.6 源码支持多网络 profile、数字码添加与当前网络切换（同一时间单 VPN）；Android 0.4.6 debug APK 已构建并校验（`com.ltmesh.android`、versionName 0.4.6/versionCode 6、label LTMesh、arm64-v8a/armeabi-v7a）；iOS 0.4.6 IPA 由 CI run 51915209790 产出（artifact `ltmesh-0.4.6-ios-trollstore`，7.77 MB），因本地无 GitHub 凭据尚未下载到 `dist/ios`。手机端真机多网络/数字码验收未完成。Windows/Linux 多网络使用多实例：`scripts/ltmesh-networks.sh`（systemd 模板 `ltmesh@<net>`，每实例独立 config/identity/state/TUN/管理端口）与 `scripts/ltmesh-networks.ps1`（Windows 计划任务 `ltmesh Management (<net>)`），已通过脚本逻辑测试与两个真实 `ltmeshd --manage` 实例的端口/身份隔离冒烟；未做真实双网络 TUN 联调。

## 安全说明

- TLS 证书从 Ed25519 身份派生并自签；握手时只接受与预先配置公钥完全一致的证书，并通过 TLS 证明对端持有对应私钥。
- 控制握手确认双方已通过固定公钥认证后才进入数据面；错误公钥无法建立数据面。握手读取有 deadline，不会等待 QUIC idle timeout。
- rendezvous 服务端固定公钥由客户端校验；服务端要求客户端证书并验证自签 Ed25519 证书，节点公钥只从 TLS 连接状态取得。服务端只交换元数据，不转发业务数据。
- relay 服务端固定公钥由客户端 `--relay-key` 校验；服务端要求客户端自签 Ed25519 证书，节点公钥只从 TLS 连接状态取得。relay 只按已注册节点公钥路由，不接受任意目标地址。
- relay 只转发不透明帧；TUN 业务 IP 明文只存在于两端 TUN 与 E2E 层之间，relay 进程没有会话密钥。E2E 使用临时 X25519、Ed25519 身份绑定、HKDF-SHA256 和 AES-256-GCM，带独立方向密钥、nonce 前缀、序列号和重放/乱序拒绝。
- 打洞探测包使用 Ed25519 签名，绑定发送方/接收方公钥和时间戳；只接受配置的对端公钥，只对有效请求回复，避免成为开放反射器。
- relay 注册/会话/帧/队列/速率/字节预算有上限；目标节点必须由客户端 `--peer-key`（多 peer 配置为其 peer 允许集合）授权，未授权发起方会被目标拒绝，relay 不会成为开放代理。
- 多 peer 模式只按配置的 peer 公钥建立链路；共享直连 listener 在 TLS 认证后按公钥拒绝未配置节点；probe 允许集合、relay 客户端允许集合和 peer 路由表都只包含配置项。TUN 包按目的 IPv4 精确查找 peer，未知目的地址丢弃，不广播、不跨 peer 发送。
- 多 peer 节点只向 rendezvous/relay 注册一次；relay 连接上的多个会话各自有独立 E2E 握手、密钥、nonce 前缀和序列。每个 peer 的链路、队列、统计和清理独立，慢 peer 或断开 peer 不会阻塞其他 peer。
- 多 peer 配置在打开 TUN 之前完成校验；非法 key/IP、重复项、peer 上限和 relay/force_relay 组合会明确失败，不会留下 TUN、路由或进程。
- 控制服务使用独立 Ed25519 身份、TLS 1.3 双向认证、固定公钥 `control_key` 和独立 ALPN；节点公钥只从 TLS 连接状态取得。未授权成员不能获得虚拟 IP、成员列表或续租；服务 owner 由 TLS 身份取得；控制服务只处理 IPAM/成员/peer 同步和服务元数据，不转发 TUN、relay、E2E 或服务数据。
- 控制面响应在打开 TUN 前再次校验：公钥/名称/IP 唯一、IP 合法且不等于本地、成员数量上限、自己出现在成员列表且 IP 与租约一致，并转换为静态 peer 配置后重新通过 P3A 校验；自动模式与静态 `peers` 互斥。
- 控制状态文件原子写入并限制权限，只保存公钥/IP/租约/成员映射、服务元数据及网关最近发布的路由 metadata，不保存私钥、E2E 会话密钥、明文流量或 active/connection 标记；持久化路由不代表当前授权，当前 active 只绑定于网关最新控制连接，仅在内存中。状态和协议有网络数、成员数、地址池、保留地址、服务数、allowed_peers 数、请求/响应大小上限。
- 续租失败、租约过期、成员被移除、控制响应无效或控制连接断开时，客户端清理 TUN、路由、共享 socket 和所有 peer 链路并返回错误；不做自动重连。运行中 peer 列表变化需重启节点，已建立链路不会被控制面强制拆除。
- 服务登记以 TLS 连接身份作为 owner；节点只能替换自己的服务，`owner_public_key` 不匹配返回 `forbidden`；`allowed_peers` 只能包含当前网络成员且不能包含 owner。服务发现只返回 owner 或 `allowed_peers` 中的调用者可见的服务，不返回 `allowed_peers`；发现结果不能替代数据面 ACL。
- 数据面 ACL 是最终强制点：源 IP 必须等于 peer 虚拟 IP，目标 IP 必须是本节点虚拟 IP；未发布端口、未授权 peer、未授权服务、分片、畸形包、非 Echo ICMP 和其他协议默认丢弃。未授权包不会写入 TUN，也不会被广播或转发给其他 peer。
- ACL 状态表有 4096 项上限、TCP 2 分钟/UDP 30 秒超时和机会式清理；表满时新 TCP 状态/返回流量 fail closed。TCP 后续包和 UDP 每个数据报仍检查当前服务/peer 授权，撤销授权后新包不能绕过 ACL。丢弃日志只记录 peer/原因/协议/端口元数据并限速。
- 服务必须真实监听在节点虚拟 IP 或 `0.0.0.0` 的对应端口；ltmesh 不做 localhost 透明代理、端口映射、默认出口/WAN 代理或服务转发。P3D 的 LAN 网关只转发显式发布且按 peer 授权的 LAN CIDR。控制服务只处理网络/服务/路由元数据，不转发 TUN/服务/LAN 流量。
- LAN 路由登记以 TLS 连接身份作为 gateway owner；只能替换自己的 LAN 路由，`allowed_peers` 只能包含当前网络成员且不能包含 owner；不同网关的重叠 CIDR、默认路由和保留范围被拒绝。状态文件保存 gateway 的 `lan_interface`、route name/CIDR/allowed_peers/masquerade，不保存私钥、会话密钥或流量。
- 客户端只安装控制面/本地静态 peer 配置中授权的 LAN CIDR；不安装 `0.0.0.0/0`，不覆盖默认路由；未知目标丢弃，不广播、不默认发往任一 peer；路由变化（特别是撤销）会使运行中节点明确失败并清理，避免保留可用旧路由。
- 网关 Linux 规则只针对授权 peer 虚拟 IP、目标 LAN CIDR、`lan_interface` 和本进程 TUN 生效；使用独立链/跳转、不 flush 用户规则、不修改默认路由；对已配置 peer 从 TUN 的未匹配转发做 DROP 兜底；`ip_forward` 只按需从 0 置 1 并在退出恢复；规则失败回滚、进程退出清理。
- Windows 不支持 LAN 网关 IPv4 forwarding/NAT，配置 `lan_routes` 会在启动时明确失败；Windows 客户端仍可安装授权 LAN 路由并执行共享 ACL。
- Android 客户端不使用 root、`ltmeshd` 外部进程、`/dev/net/tun` 或 `ip`；仅在用户通过 `VpnService.prepare` 授权后启动前台 VpnService。身份/配置位于 app 私有目录（0600，禁止备份/外存）；桥接只返回公钥、状态和脱敏有界日志，不提供私钥导出；Builder 只安装 peer `/32` 和授权 LAN 路由，不安装默认路由、不接管 DNS；Android 不实现 LAN 网关。
- iOS 客户端同样不使用 root、`ltmeshd` 外部进程、`/dev/net/tun` 或 `ip`；`NEPacketTunnelFlow` 的 socketpair fd 交给 Go `IOSPacketDevice`，不另写 TUN 驱动。身份/配置在 App Group（`group.com.ltmesh.ios`，0600）；App Group 不可用时 Extension 只在日志/App warning 中明确记录并使用 `providerConfiguration` 配置与自身容器身份，不静默丢失配置。C 桥接不提供私钥导出，日志脱敏；`providerConfiguration` 不包含私钥、token 或 E2E 密钥；只安装 peer `/32` 与授权 LAN 路由，不安装默认路由、不接管 DNS。TrollStore IPA 使用 synthetic entitlements 与 ad-hoc `codesign`，不使用 `ldid`；已在 iPhone 14 Pro Max / iOS 16.6.1 / TrollStore 2 上验证该环境接受这些 synthetic entitlements 并启动 PacketTunnel，其他 iOS/TrollStore 版本仍需验证。
- 当前没有中心服务以外的自动发现，公钥通过手工交换；不要在不信任的网络中运行未配置 `--peer-key` 的服务。
- 管理 API 只监听字面 loopback，非 loopback 地址在启动前拒绝；除健康检查外都要求随机 bearer token，写请求要求 CSRF 头和同源检查，不发送 CORS 头，静态 UI 带严格 CSP；token 保存在 0600 本地文件，不写入日志、HTML、URL 或 API。所有管理状态/API 不返回私钥、E2E/session key、载荷或认证头。
- 身份文件只由 `--identity`/安装器在不存在时创建，管理 API 只读返回路径和公钥，没有覆盖身份的端点；配置保存使用严格 `config.Parse`（未知字段拒绝）、旧文件 `.bak`、同目录临时文件/fsync/0600/原子 rename，失败不修改旧文件；`wintun_dll` 是独立 settings，不污染节点 schema。
- 管理日志是有界/限制行数的内存 ring，API 和可选受限轮转日志在写出前脱敏本地私钥 hex、token/password/authorization/private/session/e2e key 赋值；日志不记录载荷或管理 token。核心启停/重启和配置回滚需显式确认；管理界面没有远程监听、云托管、账号或自动升级。
- Linux systemd 以 root 运行以使用 TUN 和网关 iptables/ip_forward，收缩默认 umask 并限制 tmp/home/system；管理 token/state 在 0700 `/var/lib/ltmesh`。Windows 使用受限 ProgramData state（Administrators/SYSTEM）、最高权限 logon Scheduled Task 和 Start Menu URL；不打包/分发 Wintun DLL，不实现原生 Windows Service/托盘。管理界面不修改 WAN 默认路由或用户规则，Linux 网关只操作自己的 LTM3D 链。
- 私钥保存在 `--identity` 指定的本地文件中（权限 0600），管理 token 保存在 `--manage-token-file`/state 目录（0600），不要提交到版本库；日志不输出私钥、管理 token、E2E 会话密钥、TUN 明文或 relay 载荷。
- Windows 上只关闭本进程创建的 Wintun 适配器和路由，不调用 `WintunDeleteDriver`，不影响其他程序创建的适配器。

详见 [`docs/DESIGN.md`](docs/DESIGN.md)、[`docs/PROTOCOL.md`](docs/PROTOCOL.md)、[`docs/WINTUN.md`](docs/WINTUN.md)、[`docs/ANDROID.md`](docs/ANDROID.md)、[`docs/IOS.md`](docs/IOS.md) 和 [`docs/OPENWRT.md`](docs/OPENWRT.md)。
