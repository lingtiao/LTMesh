# ltmesh 设计（P0/P1/P2A/P2B/P3A/P3B/P3C/P3D/P3D.1/P3E/P4A/P4B/P4C）

## 1. 目标

做一个独立实现的 P2P 组网：设备间优先直接建立加密链路，把原始 IP 包送入虚拟网卡，让上层应用像在同一局域网/虚拟网络中一样通信。P3D 在 P0/P1 的固定公钥直连、Linux/Windows TUN、P2A 的 rendezvous/UDP 打洞、P2B 的自建认证 relay/E2E 回退、P3A 的单 TUN 多 peer、P3B 的自建控制面/自动虚拟 IP/peer 同步和 P3C 的服务发布/数据面 ACL 基础上，加入 LAN 网关和子网路由：网关显式发布 LAN CIDR 并授权 peer，控制面同步路由元数据；客户端安装授权 LAN CIDR 到 TUN；Linux 网关按 peer/CIDR/接口转发并按路由启用定向 NAT。P3E 在此基础上提供本地 Web 管理界面、loopback 管理 API、systemd/logon-task 后台运行和可重复安装包，让用户不再必须手写全部核心命令行；管理核心仍复用现有 mesh/control/relay/rendezvous/gateway 包。P4A 为 OpenWrt 24.10/25.12 增加 procd 服务和 fw4/nftables 网关后端（官方 SDK 打包 `.ipk`/`.apk`），保留桌面 Linux iptables 后端和 Windows 行为。P4B 为 Android 增加进程内 Go 核心桥接、VpnService fd TUN 适配和前台服务/配置状态 App；Android 只作客户端。P4C 为 iOS 增加 Go static c-archive、SwiftUI App/PacketTunnel Extension、`NEPacketTunnelFlow`/Unix socketpair packet fd 桥和 TrollStore ad-hoc 签名构建；iOS 只作客户端。

```text
节点启动
  ↓ TLS 固定控制服务公钥 + 客户端 Ed25519 证书
ltmesh-control：成员授权 / 虚拟 IP 租约 / peer 配置同步
  ↓ acquire（IP、TTL、当前已授权成员及其 IP）
节点校验同步结果 → 打开 TUN/路由/peer 链路
  ├── A(10.200.0.10/32) ── B(10.200.0.11/32)  直连
  └── A(10.200.0.10/32) ── C(10.200.0.12/32)  relay（可 force_relay）
```

每个 peer 独立选择直连或 relay；一个 peer 失败、断开或发送阻塞不会取消其他 peer。控制服务只做 IPAM、成员授权、peer 配置同步、服务元数据和 LAN 路由元数据登记/发现，不转发 TUN/relay/LAN 数据。单用户 `ltmeshd` 进程只加入一个网络，服务端可管理多个网络并隔离。P3D/P3E 仍不实现账号、断线重连、默认出口/WAN 代理、公网 NAT、服务代理/用户态 TCP 栈、远程管理/云托管、Windows 原生托盘和服务、自动升级；Windows 作为 LAN 网关的 IPv4 forwarding/NAT 未实现。默认仍然优先直连；relay 只在直连失败或显式强制时使用。Android 在 P4B 仅实现客户端，详见第 18 节。

## 2. 身份与信任

- 节点身份是 Ed25519 密钥对；公钥的 64 位小写十六进制作为节点 ID。
- 身份文件为 JSON，权限 0600；首次运行自动生成。
- TLS 证书使用同一 Ed25519 密钥自签，证书仅用于 TLS 握手中的密钥证明，不作为 X.509 公钥基础设施信任链。
- 单 peer 数据面双方预先配置对端公钥（`--peer-key`）；多 peer 配置为每个 peer 配置独立 `public_key`。所有链路都只接受配置列表中的公钥。
- 多 peer 直连 listener 使用服务端 TLS 配置接受自签 Ed25519 客户端证书，随后从 TLS 连接状态取得节点公钥，只允许配置的直连 peer 集合；未配置公钥在控制握手前关闭。发起方仍通过 TLS 固定公钥校验目标。
- rendezvous、relay 和控制服务端都要求客户端提供自签 Ed25519 证书，并验证证书自签名和有效期；节点公钥只从 TLS 连接状态取得，不信任请求中声称的节点 ID。
- rendezvous 服务端有独立 Ed25519 身份，客户端通过 `--server-key` 固定；relay 服务端有独立身份，客户端通过 `--relay-key` 固定；控制服务有独立身份，客户端通过 `control_key` 固定。三者可以使用不同或相同身份文件，但协议、ALPN 和端口独立。
- relay 客户端只允许为配置的 relay peer 打开/接受会话；`session_open` 只接受目标节点公钥，不解析 IP:port；目标客户端再用自己的 peer 允许集合校验发起方。
- 控制服务成员授权是唯一的成员信任边界。控制服务只接受管理员配置的成员公钥；成员列表、虚拟 IP 和租约只对该网络内已授权成员提供。自动同步得到的 peer 仍受本地静态/自动配置互斥、公钥/IP 唯一性和最大 peer 数校验。

## 3. 传输与共享资源

- 数据面使用 `quic-go`，ALPN 固定为 `ltmesh/0`；TLS 1.3、自签 Ed25519 证书和固定公钥校验。
- 单 peer 直连使用 QUIC datagram 承载完整 IP 包；relay 使用每会话 QUIC 双向流承载 E2E 帧。MTU 默认 1200。
- 控制握手仍为 `LTMESH/0\n` / `OK\n`；读取和流打开/接受受 context/显式 deadline 约束，默认 10 秒，调用方更早 deadline 优先。
- rendezvous 使用独立 ALPN `ltmesh-rendezvous/1`；relay 使用独立 ALPN `ltmesh-relay/1`。
- 多 peer 节点共享：
  - 一个 TUN 设备和一个本地虚拟 IP；
  - 一个 UDP socket / `quic.Transport`；
  - 一个多 peer 直连 listener（`tunnel.MultiListener`）；
  - 一个 rendezvous 连接（只注册一次，可查询多个 peer）；
  - 一个 relay 连接（只注册一次，可承载多个并发会话）。
- 每个 peer 独立拥有：链路（直连 QUIC 或 relay E2E）、候选地址表、probe 事件流、发送队列、统计和清理句柄。
- 节点不会为每个 peer 重复向 rendezvous/relay 注册，也不会创建多个 TUN 或每个 peer 一个 QUIC listener。
- P3B 自动模式另有一条独立的控制面 QUIC 连接/transport 用于 `acquire`/`renew`；它与 mesh 共享 UDP socket、rendezvous、relay 和数据链路分离。控制服务不可达时不打开 TUN，运行中控制面失败时清理 mesh。

## 4. TUN 数据面

### 4.1 通用行为

- 一个 TUN 配置一个本地 `/32` 虚拟 IP；每个 peer 配置一个 `/32` 虚拟 IP 和独立 host route。
- 从 TUN 读到的 IPv4 包按目的地址精确查找 peer：
  - 命中：进入该 peer 的独立发送队列，由该 peer 链路发送；
  - 未命中（包括本地 IP、未知 peer、非法/非 IPv4 包）：丢弃并计数/限速日志，不广播、不跨 peer 发送；
  - 各 peer 收到的包写入同一个 TUN。
- 每个 peer 有独立发送队列（有界）和独立接收路径；TUN 写路径使用有界队列。慢 peer 或断开 peer 只造成该 peer 丢包，不阻塞其他 peer。
- 不做内核路由转发/NAT；不引入动态路由协议；不把 peer A 的包从 peer B 链路发送。
- 每个 peer 的入站包在写入 TUN 前经过共享 mesh 层的 `packetACL`：校验源/目标虚拟 IP、ICMPv4 Echo、已发布服务端口和 peer 授权，并维护有界 TCP/UDP 返回状态表。未授权的包不写入 TUN、不广播、不转发给其他 peer。
- 关闭时停止转发、结束链路、清理 TUN 和本进程创建的每 peer 路由。

### 4.2 Linux

- 打开 `/dev/net/tun`，`IFF_TUN|IFF_NO_PI`；设置 MTU、本地 `/32` 地址和每 peer `/32` host route，再设置接口 up。
- Linux 实现使用非阻塞 fd 和 poll 读取：`ReadPacket` 在无数据时以 100ms 轮询并检查关闭状态，`Close` 能中断阻塞读取，避免多 peer 节点退出时被 TUN 读阻塞。
- `Close` 只删除本进程记录的每 peer 路由并关闭 fd；路由添加失败时清理已添加项。

### 4.3 Windows（Wintun）

- `internal/wintun` 动态加载用户提供的 `wintun.dll`；仓库不分发 DLL。
- `internal/tun` 用 `WintunCreateAdapter` 创建本进程独占适配器，用 IP Helper API 配置 MTU、本地 `/32` 地址和每个 peer 的 `/32` on-link 路由。
- 关闭时按记录删除本进程添加的每 peer 路由、地址，结束 session 并关闭适配器；不调用 `WintunDeleteDriver`，不影响其他程序创建的适配器/路由。
- 创建适配器和修改 IP 配置需要管理员权限；`--print-key`、`ltmesh-server`、`ltmesh-relay` 不需要。Windows 防火墙不由 ltmesh 修改。
- 许可证边界和 DLL 放置方式见 [`docs/WINTUN.md`](WINTUN.md)。

### 4.4 数据面服务 ACL（P3C）

- ACL 是共享 `internal/mesh` 层的一部分，Linux/Windows 使用同一实现；配置来自本节点已验证的 `services` 和 `peers`，不依赖控制服务发现结果。
- 入站路径（peer -> owner TUN）：
  1. IPv4 包必须可解析、非分片、源 IP 等于该 peer 的已配置虚拟 IP、目标 IP 等于本节点虚拟 IP；否则丢弃并计数/限速日志。
  2. ICMPv4 只允许 Echo Request（type 8）和 Echo Reply（type 0）；其他 ICMP、其他协议、分片和畸形包默认丢弃。
  3. TCP 新连接必须是 SYN（不带 ACK），目标 `protocol+port` 必须是本节点已发布服务且该 peer 在 `allowed_peers` 中；通过后创建有界入站状态。后续包必须有状态且仍通过当前服务/peer 授权检查；未授权或未发布端口直接丢弃。TCP 非 SYN 且无状态丢弃。
  4. UDP 每个数据报都检查目标端口是否已发布、peer 是否在 `allowed_peers` 中；不使用缓存授权绕过检查。本机主动发起的 UDP 返回流量可匹配出站状态。
  5. 未发布端口一律丢弃，即使本机操作系统在该端口有监听；ACL 不查询操作系统监听表。
- 出站观测（owner TUN -> peer）：TUN 读到发往已配置 peer 的 IPv4 包并成功进入 peer 发送队列后，记录本机主动连接：TCP SYN（不带 ACK）创建出站状态，UDP 数据报创建出站状态。之后 peer 返回的 TCP/UDP 包匹配 `(proto, localPort, peerIP, peerPort)` 时允许进入本地临时端口。非本机主动连接的返回包不会仅凭目的端口被放行。
- 状态表：最多 4096 项；TCP 超时 2 分钟，UDP 超时 30 秒；数据包路径每 10 秒机会式清理一次过期项，表满时也会先回收过期项。表满时新的 TCP 状态/返回流量和出站状态创建失败，按 fail closed 丢弃；UDP 服务授权仍按每数据报检查，不依赖入站状态。状态更新、查询和清理在 ACL 互斥锁下完成，避免并发/race 和死锁。
- 授权撤销：节点重启/配置重载后使用新的 ACL 和服务配置，撤销的 peer/服务不能建立新连接。运行中的已建立 TCP 连接在 ACL 中后续包仍重新检查当前服务/peer 授权；节点重启会清理旧状态和连接。数据面 ACL 不查询控制服务，因此控制面/发现不可用时仍按本地配置生效；静态模式完全不依赖控制服务。
- 日志只输出 peer 名称、丢弃原因、协议、源/目标端口和计数；前 5 次和每 1000 次打印一次，不记录载荷、私钥或会话密钥。未授权包不写入 TUN，不会广播或转发给其他 peer。

### 4.5 LAN 网关、最长前缀路由与网关 ACL（P3D）

- 网关配置 `lan_interface` + `lan_routes[]`：每路由有 `name`、IPv4 `cidr`、`allowed_peers`、`masquerade`；`lan_interface` 必须是真实存在、UP、有 IPv4 的本机接口（不能是回环/TUN），且每个 LAN CIDR 的本机路由解析到该接口。配置/控制面限制每节点 16 条路由、每路由 64 个 allowed peer、每网络 256 条；禁止 `0.0.0.0/0`、回环、link-local、组播、CGNAT、文档/保留范围；禁止 CIDR 包含本地/peer 虚拟 IP 或 control/rendezvous/relay 端点地址。
- 同一网关同一 CIDR 重复拒绝；同一网关嵌套 CIDR 允许并由最长前缀路由/授权并集处理。不同网关相同/重叠 CIDR 在控制面发布/状态对账和静态 peer 路由校验中明确拒绝，不能静默选错网关。
- 客户端路由表从 peer `/32` 扩展为 `{peer /32, gateway LAN CIDR}` 前缀集合：按最长前缀匹配；相同前缀指向不同 peer 时校验阶段应已拒绝，路由表遇到无法判定的同前缀歧义返回无匹配，不静默选路；无匹配/非法包丢弃并计数/限速日志。TUN 仅安装 peer LAN CIDR 路由（不安装网关自己的 LAN CIDR），Linux 使用 `ip route replace <cidr> dev <tun>`，Windows 使用 IP Helper `CreateIpForwardEntry2` 非持久前缀路由，退出时只删除本进程记录的项；`0.0.0.0/0` 在 tun/配置/控制面均被拒绝。
- 客户端自动模式从 `sync_routes` 获取当前 active 且 owner 为本地或 `allowed_peers` 包含本地的路由，合并到对应 peer 的 `lan_routes` 后重新校验；网关自身路由不会安装到自己的 TUN。启动时只安装当前 active 路由，为同时启动的网关提供最多 2 秒的发现等待窗口，不会把持久化的旧路由当授权；续租时路由集合改变或发现失败会让节点明确失败、清理 TUN/路由并要求重启，避免保留已撤销路由。静态模式从 peer 本地 `lan_routes` 获取客户端路由，不依赖控制服务。
- 控制面持久化与在线发布分离（P3D.1）：状态文件保留网关最近一次发布的 `{lan_interface, routes}` 供管理和恢复参考，但 active 授权只存在于当前控制连接内存中。网关断开/控制服务重启/新连接尚未重新发布时，路由不可由 `sync_routes` 返回；只有当前控制连接重新 `publish_routes` 的完整列表才成为 active。当前连接 ID/active 标记不写入状态文件。
- 网关数据面 ACL：
  1. peer 入站包的源 IP 必须等于该 peer 虚拟 IP；目标为本节点虚拟 IP 时继续 P3C 本地 ICMP/服务 ACL。
  2. 目标属于本网关发布且该 peer 被授权的 LAN CIDR 时允许 TCP/UDP/ICMP Echo 到 LAN（LAN 级授权，不做 LAN 内端口过滤）；未授权 peer、未授权/未发布 CIDR、其他目标、其他协议、分片/畸形包丢弃。网关只允许自己发布的 LAN CIDR，不允许转发到其他 gateway 的 LAN、overlay、WAN 或 `0.0.0.0/0`。
  3. 返回路径由内核路由到网关 TUN 后按目的 peer 发回；Linux 防火墙只允许 `(授权 peer 源, LAN CIDR 目标, 出 lan_interface, 入 TUN)` 的转发及反向 `(入 lan_interface, LAN CIDR 源, peer 虚拟 IP 目标, 出 TUN)` 返回；每个已配置 peer 源在 TUN 转发链尾有 DROP 兜底，防止用户宽松 FORWARD 策略造成 overlay→WAN 泄漏。
- 客户端 LAN 入站 ACL：源 IP 可以是本地该 gateway peer 的虚拟 IP，或该 peer 被授权 LAN CIDR 内的地址；目标必须是本地虚拟 IP；LAN 源返回包必须匹配本机有界 outbound flow（TCP/UDP 使用实际远端目的 IP + 五元组，ICMP Echo 使用 id/seq 状态）。没有 outbound 状态的 LAN 源包、未授权 gateway/LAN CIDR 的源、跨 gateway link 的 LAN 源包丢弃。P3C 的 peer 服务 ACL、ICMP Echo 和本机主动访问 peer 服务返回流量保持兼容。
- Linux 转发/NAT：`lan_routes` 有授权 peer 时按需把 `/proc/sys/net/ipv4/ip_forward` 从 0 置为 1 并记录原值，退出恢复；每个授权 route/peer 安装独立 `LTM3D-F...` filter 链和 `LTM3D-N...` nat 链，插入 FORWARD/POSTROUTING 顶部跳转。`masquerade=true` 只对授权 peer 源、指定 LAN CIDR、出 `lan_interface` 的流量 MASQUERADE；`masquerade=false` 不安装 NAT，要求 LAN 主机能通过网关回程到 overlay。退出/失败按安装记录逐个删除跳转、flush/delete 本进程链并恢复 `ip_forward`，不 flush 用户链、不改 WAN 默认路由；命令全部用参数数组执行，失败明确报错并回滚；无 `iptables` 时启动失败。
- Windows：客户端支持 LAN 前缀路由安装和共享 ACL；Windows 网关 IPv4 forwarding/NAT 未实现，`lan_routes` 在启动阶段明确失败（在打开 TUN 前），不伪装通过。
- 已建立连接最低策略：网关 ACL 对每个包按当前本地 LAN route 授权检查；网关进程重启/配置重载后旧连接状态消失，新连接按新配置检查；控制面撤销、网关断开或新连接尚未发布时 active 路由不再返回，自动客户端启动不会安装持久化旧路由，运行中发现 active 路由集合变化/发现失败会失败并清理，静态客户端需由管理员更新本地 `lan_routes` 并重启。控制面不主动强拆未重启旧进程链路；需要立即隔离时必须重启网关/相关客户端并清理旧路由。

## 5. Rendezvous 服务

- 独立进程 `cmd/ltmesh-server`；只交换地址/在线元数据，不转发业务 IP 数据。
- TLS 1.3 + QUIC，ALPN `ltmesh-rendezvous/1`；服务端证书自签，客户端通过 `--server-key` 固定；客户端证书必须自签 Ed25519，服务端从 TLS 连接状态取得节点公钥。
- 控制协议为长度前缀 JSON（4 字节大端长度 + JSON，单条消息上限 4096 字节，版本 1）。请求类型为 `register`、`query`；响应包含版本、类型、`authenticated`、`ok`、错误码和节点元数据。
- 注册信息：节点公钥、名称、客户端声明的直接 UDP listen 地址、服务端观察到的源地址/端口/地址族。注册 TTL 默认 90 秒，客户端每 30 秒刷新；连接断开时删除注册。
- 多 peer 节点只注册一次，使用同一个 rendezvous 连接按不同 peer 公钥并发查询；查询只按精确公钥返回元数据，不提供节点列表。
- 防滥用：单消息大小上限；每连接令牌桶 10 请求/秒、突发 20；最大并发连接 1024；最大在线注册 4096；单连接最多 8 条入站流；单请求读写超时 5 秒；拒绝无效公钥、无效地址、错误版本、未知类型、畸形/超长消息。

## 6. 自建控制服务、IPAM 与成员同步（P3B）

### 6.1 服务形态与配置

- 独立进程 `cmd/ltmesh-control`，独立 Ed25519 身份、UDP 端口（默认 7780）和 ALPN `ltmesh-control/1`；不是 rendezvous，也不是 relay，不转发 TUN/relay/服务数据。
- 服务端配置 `control.json`：`lease_ttl_seconds`（默认 300，1..86400）和一个或多个 `networks`。每个网络包含 `id`、`name`、IPv4 `cidr`（`/8`../`30`）、`pool_start`/`pool_end`、`reserved`（保留地址）和显式 `members`（`name` + `public_key`）。
- 限制：最多 64 个网络；每网络最多 64 个成员、最多 1024 个保留地址、最多 65536 个地址池地址；成员名称/公钥唯一，网络 ID 唯一；地址池必须位于 CIDR 内并排除网络地址、广播地址、保留地址和不可用地址。
- 网络之间完全隔离：各自维护成员表、地址池、租约和同步列表；客户端请求必须携带 `network` 且只允许该网络成员访问。单个 `ltmeshd` 进程本轮只选一个 `network`；服务端可同时管理多个网络。
- 服务端使用 TLS 1.3、固定自签服务端证书和强制自签 Ed25519 客户端证书；节点公钥只从 TLS 连接状态取得。客户端通过 `control_key` 固定服务端公钥，错误服务端公钥或缺失/错误客户端证书的握手失败；未授权成员请求返回 `unauthorized_member`，不能获得 IP 或成员列表。

### 6.2 控制协议与限额

- 控制消息为 4 字节大端长度 + JSON，版本 1；请求类型 `acquire`、`renew`、`sync`、`publish_services`、`sync_services`、`publish_routes`、`sync_routes`。请求最大 128 KiB，响应最大 256 KiB；单连接最多 32 条入站流。服务发布最多 16 个服务/节点、64 个 allowed_peers/服务、256 个服务/网络；LAN 路由最多 16 条/网关、64 个 allowed_peers/路由、256 条/网络。
- `acquire` 返回本节点租约（网络、节点公钥、虚拟 IP、TTL、到期时间）和当前所有已授权且持有有效租约的成员列表；`renew` 延长当前租约并返回同样字段和成员列表；`sync` 只返回成员列表。成员列表包含公钥、名称和虚拟 IP。
- `publish_services` / `sync_services` 按 P3C 语义登记和发现服务；`publish_routes` 以 TLS 连接身份作为 gateway owner，绑定到当前最新控制连接，整体替换该 owner 的 LAN 路由列表和 `lan_interface`；`sync_routes` 只返回当前 active 且 owner 可见或 `allowed_peers` 包含调用者的路由，不返回 `allowed_peers` 或 `lan_interface`。路由字段为 `owner_public_key`、`name`、`cidr`、`allowed_peers`（仅发布/状态）、`masquerade`。旧连接再次发布返回 `stale_connection`；新连接认证后、重新发布前旧 active 路由不可见。
- 错误码包括 `invalid_message`、`unsupported_version`、`unknown_request`、`network_not_found`、`unauthorized_member`、`invalid_preferred_ip`、`lease_expired`、`pool_exhausted`、`forbidden`、`invalid_service`、`too_many_services`、`invalid_route`、`too_many_routes`、`route_conflict`、`stale_connection`、`unauthorized_peer`、`internal_error`。
- 服务端日志只记录网络、节点公钥、虚拟 IP、服务/路由数量、会话/配置元数据；不记录私钥、会话密钥或数据载荷。

### 6.3 IPAM 状态、启动预分配与租约

- 状态文件（默认 `control-state.json`）保存每个网络的成员公钥 -> `{name, virtual_ip, expires_at}` 租约映射、owner 公钥 -> 服务列表（`name`、`protocol`、`port`、`allowed_peers`），以及 gateway owner -> `{lan_interface, routes[{name,cidr,allowed_peers,masquerade}]}`；不保存私钥、E2E 密钥或明文流量。写入使用同目录临时文件、0600 权限、`fsync` 和原子替换。
- 启动或 `Reload` 时：加载旧租约；只保留仍属于配置成员、未过期、地址位于当前地址池、未保留且未与该网络其他租约冲突的 IP；撤销已移除/过期/越界/冲突条目；对缺少有效租约的已授权成员预分配一个空闲 IP（从地址池顺序分配）。预分配的租约同样有 TTL，客户端 `acquire` 时确认/续租；这样新节点在首次同步时就能看到全部已授权成员。地址池不足时为无法分配的成员记录警告，其 `acquire` 返回明确的 `pool_exhausted`。
- `acquire` 已存在有效租约时保持同一 IP 并续租；无有效租约时按请求的 `preferred_virtual_ip`（若合法、在池内、未保留且空闲）或第一个空闲地址分配。`preferred_virtual_ip` 只是请求，不保证被接受。`renew` 必须已有有效租约，过期/不存在返回 `lease_expired`，不会静默换 IP；`cleanup` 周期和请求路径都会回收过期租约。
- 同一网络内的分配、续租、过期回收、状态持久化都在服务端互斥下完成，保证并发 `acquire` 不重复分配、IP 不冲突；重复申请同一节点返回同一 IP。服务器重启后由状态文件恢复有效租约和 IP 映射。节点退出时停止续租、不主动释放租约，TTL 到期后回收；租约有效期内重启保持原 IP。
- 成员移除（配置重新加载/服务重启）会删除其租约并腾出 IP；该节点后续 `acquire`/`renew`/`sync` 返回 `unauthorized_member`，也不再出现在任何同步列表或状态文件中。成员移除同时过滤其他服务 `allowed_peers` 中的该公钥；owner 被移除时其全部服务从状态和发现中删除。控制面不主动强拆已经建立的数据链路；运行中的其他节点在重启/应用新同步结果前可能保留旧 peer 列表，被移除节点在续租失败或控制连接断开时清理自身 TUN/链路，无法再启动新进程。需要立即隔离旧链路时，必须停止被移除节点并重启相关 peer。数据面 ACL 在 owner 节点始终按本地配置强制，不因控制面移除而绕过。

### 6.4 客户端自动模式与兼容性

- 自动模式通过 `--config` 的 `control`、`control_key`、`network` 启用；`peers` 必须省略；`virtual_ip` 可省略（配置后作为 preferred 兼容写法），也可使用 `preferred_virtual_ip`；`rendezvous`/`relay` 配置保持 P3A 语义，可与控制面使用不同服务身份。
- 自动模式与静态 peer 列表互斥：静态配置仍要求 `virtual_ip` 和 `peers`，不能带 control 字段或 `preferred_virtual_ip`。混合/未知字段、非法控制端点、非法 network、缺 control_key 等都在打开 TUN 前报错。
- 客户端流程：打开独立控制 QUIC 连接 → `acquire` → 校验响应（版本、network、本地公钥、租约 IP/TTL、成员公钥/名称/IP 唯一性、自己出现且 IP 一致、成员数/peer 数上限）→ 将成员列表（排除自己）转换为静态 peer 配置并再次 `Validate`（包括 `services.allowed_peers` 必须都属于同步 peer）→ 打开 TUN/共享 socket/rendezvous/relay/peer 链路。P3C 还在 TUN 前 `publish_services`（空列表也提交以清理旧登记），随后 `sync_services` 做一次服务发现；发现失败只记录日志，不改变本地 ACL。P3D 同样在 TUN 前 `publish_routes`，然后 `sync_routes`（仅当前 active 授权路由）并通过 `ApplyRoutes` 合并到 peer `lan_routes`、再次 `Validate`；启动时为同时启动的网关提供最多 2 秒的路由发现重试窗口，仍无 active 路由则继续，不会安装持久化旧路由。路由发现失败是启动失败，避免落入无路由状态。
- 控制模式网络只有本地一个成员时允许 `AllowEmptyPeers`，创建仅含本地虚拟 IP 的 TUN 并等待成员；静态 JSON 仍拒绝空 peers。
- 启动后控制 loop 按 `min(lease_ttl/3, 30s)`（最低 100ms）执行 `renew` 并再次校验响应；每次成功续租后尽力执行 `sync_services` 刷新服务发现，发现失败不导致续租失败；同时必须执行 `sync_routes`，路由发现失败或当前 active 路由集合变化（新增/删除/修改）使节点明确失败并清理，要求重启应用新路由集合，避免保留已撤销路由。租约 IP 改变、租约过期、成员被移除、控制连接关闭、续租请求失败或响应校验失败时，客户端取消 mesh 上下文，关闭 TUN/路由/共享 socket/所有 peer 链路并返回错误；不做自动重连。续租发现成员列表变化时只记录“重启后生效”，不动态重建 mesh；已建立链路由现有 peer 状态机维护，一个 peer 失败只影响该 peer。
- 控制连接/控制状态文件不承载 TUN 数据；节点间直连仍走 P2A 共享 UDP socket，失败仍走 P2B relay/E2E。控制面成功不自动信任任意节点，最终 peer 信任边界仍是显式成员列表。服务发现只是元数据，数据面 ACL 始终由本地配置强制执行；静态模式无需控制服务即可发布/过滤服务、发布 LAN 路由和安装客户端静态 LAN 路由。

### 6.5 服务登记、发现与持久化（P3C）

- 本地服务配置 `services` 属于当前节点；owner 身份由控制连接 TLS 证书取得，节点不能通过请求字段指定其他 owner。`publish_services` 整体替换调用者的服务列表，空列表撤销该 owner 的全部服务；非法/超限/包含未授权 peer 的提交被拒绝且不修改旧列表。
- `allowed_peers` 只能包含同一网络内已存在成员，不能包含 owner；同一服务内重复、服务名重复、`protocol+port` 重复、非法 protocol/port、超过 16 个服务/节点或 256 个服务/网络都会被拒绝。
- 服务状态持久化在网络状态中；控制服务重启后加载并按当前网络成员过滤。owner 从网络配置移除时其服务被删除；allowed peer 被移除时从其他服务的 `allowed_peers` 中过滤并持久化。服务 owner 控制连接断开/重启不会自动删除持久化元数据；owner 重启后启动时重新发布完整列表覆盖旧列表，空列表也会清理旧登记。
- 服务发现调用者必须是该网络授权成员；只返回自己拥有的服务以及 `allowed_peers` 包含自己的服务。响应不包含 `allowed_peers`，因此未授权 peer 不会获得服务的可访问授权或完整授权名单；即使获得发现元数据，数据面仍由 owner 节点 ACL 决定是否放行。
- 服务元数据不影响 IPAM/租约/成员同步；`acquire`/`renew`/`sync` 行为保持 P3B 兼容。

### 6.6 LAN 路由登记、发现与持久化（P3D）

- 网关配置 `lan_interface`/`lan_routes`；节点在自动模式启动时通过 `publish_routes` 提交完整列表，owner 由 TLS 身份决定，请求中的 `owner_public_key` 只能为空或等于调用者（否则 `forbidden`）。空列表撤销该 owner 全部 LAN 路由；提交是完整替换，旧路由/旧授权全部移除。
- `allowed_peers` 只能包含当前网络成员且不能包含 owner；同一网关重复 CIDR、默认/保留范围、超过 16 条/网关或 256 条/网络被拒绝；不同网关的重叠 CIDR 被拒绝；CIDR 不能与控制网络 CIDR 重叠。同一网关嵌套 CIDR 允许用于最长前缀匹配。
- 状态持久化 `network -> gateway owner -> {lan_interface, routes[]}`，包含路由 `name/cidr/allowed_peers/masquerade`，不含私钥、会话密钥、流量或 active/connection 标记；控制服务重启加载并按当前成员过滤，旧路由仅作为持久化 metadata，不会被 `sync_routes` 视为当前 active。网关断开后 active 路由立即从 `sync_routes` 消失，持久化 metadata 保留；owner 重启后需在最新控制连接上重新 `publish_routes` 完整替换，未发布前该网关不可见。成员移除会从其他路由 `allowed_peers` 过滤并持久化；gateway owner 被移除时其全部持久化路由删除。
- 当前 active 发布绑定到控制连接：每个 owner 记录最新连接代次；新连接认证后，旧连接上的路由立即不可见，旧连接再发布返回 `stale_connection`；新连接发布覆盖旧列表；旧连接在 new 连接发布后断开不会清除新发布的 active 状态。控制服务关闭/重启清空 active 状态。只有 owner 当前连接上最新发布且仍为 network 成员的网关才会参与 `sync_routes`、跨网关重叠校验和每网络 active 路由数上限。
- `sync_routes` 只返回当前 active 且 owner 自己或 `allowed_peers` 包含调用者的路由，字段省略 `allowed_peers` 和 `lan_interface`；发现只是元数据，不授权数据面。客户端 `ApplyRoutes` 将其合并到 peer 的 `lan_routes` 并重新通过完整配置校验；不认识的 owner（无同步 peer）不安装路由。旧连接/断开网关的持久化 metadata 即使允许当前调用者，也不会被返回。
- 静态模式不调用控制服务：网关使用本地 `lan_routes` 发布/授权，客户端在 peer 的 `lan_routes` 中本地声明可安装路由；控制面不可用时这不影响本机已生效的网关转发和 ACL。

## 7. 共享 UDP socket 与多 peer 探测

- 节点只绑定一个 `*net.UDPConn`（`--udp-listen`/配置 `udp_listen`，默认 `0.0.0.0:0`），外包 `demuxPacketConn`：以 `0x00` 开头的 ltmesh 探测包被截获，其余交给 `quic.Transport`。
- 同一个 `quic.Transport` 同时承载 rendezvous、直连/多 peer listener 和 relay 连接。
- `p2p.Socket` 保存配置 peer 公钥允许集合；探测包解码时要求：
  - 接收方等于本地公钥；
  - 发送方在允许集合内；
  - 版本、类型、时间戳窗口、Ed25519 签名有效。
- 对有效 request 只向实际发送方回复 response；`ProbeEvent` 携带发送方公钥和来源地址。单 peer 兼容通道 `ProbeEvents()` 仍保留；多 peer 使用 `PeerProbeEvents()`。
- 探测包只发送给配置 peer；`SendProbeTo` 拒绝未在允许集合中的公钥。一个 peer 的探测/候选表不会影响另一个 peer。
- 多 peer 节点只创建一个 QUIC listener；不能为每个 peer 重复创建 listener（`quic.Transport` 同一时刻只允许一个 listener）。

## 8. 多 peer 直连

- `tunnel.MultiListener` 在一个共享 transport 上监听，允许配置的直连 peer 公钥集合；每个连接完成 TLS 后按客户端证书公钥映射到 peer，未配置公钥在控制握手前关闭。
- `p2p.PeerDirect` 为单个 peer 执行直连，但不创建自己的 listener：
  - 按双方 Ed25519 公钥字典序确定发起方；
  - 发起方按候选地址顺序拨号，学习 reflexive 候选后重试；
  - 响应方从共享 listener 按 peer 公钥收到 inbound link，同时发送探测；
  - 候选地址去重，observed/listen 优先，reflexive 动态加入；
  - 一个 peer 的超时或失败只结束该 peer 的直连尝试。
- 多 peer listener 的 accept 循环按远端公钥分派：只把 link 交给对应 peer 的 inbound channel；重复 link、非响应方 link、未知 peer、force-relay peer 的 inbound link 会被关闭。
- 多 peer 直连不改变 ALPN、控制握手、TLS 固定公钥或 QUIC datagram 数据面；单 peer `p2p.Direct` 和 `tunnel.Listen`/`Dial` 仍保留。

## 9. Relay 服务与单节点多会话

- 独立进程 `cmd/ltmesh-relay`，ALPN `ltmesh-relay/1`，默认 UDP 7779；TLS 1.3 双向认证；客户端固定服务端公钥。
- 服务端从 TLS 连接状态取得节点公钥；节点先 `register`，注册 TTL 默认 90 秒，客户端每 30 秒刷新；同一公钥的新连接会替换旧连接。
- 服务端 `session_open` 只按目标节点公钥路由，不解析任意 IP:port；目标连接由服务端发送 `session_request`，目标客户端按允许 peer 集合接受/拒绝。
- 多 peer 节点只建立一条 relay 连接、只注册一次；`relay.Client` 支持多个并发会话：
  - 每个会话有独立 session ID、数据流、E2E 状态、序列和关闭句柄；
  - `OpenSession(peerKey)` 可对任一允许 peer 打开；`AcceptSession` 可从任一允许 peer 接受；
  - 会话按 session ID 映射，关闭一个会话不会关闭其他会话；
  - 客户端允许集合只包含配置的 relay peer；未允许 peer 的 `session_request` 被拒绝。
- 服务端同一连接上的多个控制流并发处理，避免一个 peer 的 `session_open` 等待阻塞同一节点的其他会话；数据流仍按 session ID 配对。
- 每个会话仍使用独立 E2E 握手/AEAD；relay 不持有会话密钥，不解析载荷。服务端日志只记录节点公钥、会话 ID、打开/关闭原因等元数据。
- relay 的注册/会话/帧/队列/速率/字节预算、会话建立/空闲超时和清理语义与 P2B 相同；多 peer 不改变服务端重复注册防护。

## 10. 端到端加密

- 每个 relay 会话独立执行 3 条握手消息：Hello → Reply → Confirm；E2E 握手总超时默认 20 秒（受上层更早 context deadline 约束）。
- 每会话临时 X25519；Ed25519 签名绑定双方身份和会话 ID；HKDF-SHA256 派生双向独立 key、4 字节 nonce 前缀和 confirm key。
- 数据帧使用 AES-256-GCM；AAD 绑定帧头和会话 ID；nonce = 4 字节前缀 + 8 字节序列；严格序列校验；重复、乱序、篡改、错误身份/签名/confirm/AEAD 都会关闭会话，不降级为明文。
- 多 peer 的每个 relay 会话独立生成密钥和序列；一个会话失败不影响其他 peer 的会话或直连链路。单条明文上限 4096 字节；TUN MTU 保持 1200。

## 11. 多 peer 运行时与配置

- `--config` 使用标准库 `encoding/json` 解析多 peer JSON；配置模式与单 peer flag 互斥，`--print-key` 仍优先且不需要 TUN。
- 节点级字段：`name`、`virtual_ip`、`tun`、`mtu`、`udp_listen`、`rendezvous`/`server_key`、`relay`/`relay_key`、`control`/`control_key`/`network`、`rendezvous_wait`、`punch_timeout`、`relay_wait`、`force_relay`、`lan_interface`。
- `services` 数组：`name`、`protocol`（`tcp`/`udp`）、`port`（1..65535）、`allowed_peers`（显式 peer 公钥，默认空）。服务名称/`protocol+port` 在节点内唯一（tcp/udp 同端口可共存），最多 16 个服务；`allowed_peers` 最多 64 个、不能包含本地公钥或重复公钥，静态模式必须在本地 peers 中，自动模式在同步结果出来后的有效配置校验中检查。
- `lan_routes` 数组（网关）：`name`、`cidr`（IPv4 `/1`..`/32`，禁止默认/保留范围）、`allowed_peers`、`masquerade`；最多 16 条、每路由 allowed_peers 最多 64、每网络最多 256。`lan_interface` 与 `lan_routes` 必须同时出现/省略；同一网关重复 CIDR 拒绝、嵌套 CIDR 允许；不同网关重叠 CIDR 在控制面/静态 peer 路由校验中拒绝；CIDR 不能包含本地/peer 虚拟 IP 或 control/rendezvous/relay 端点地址。
- 静态 `peers` 数组：`name`、`public_key`、`virtual_ip`，可选 `relay`（布尔覆盖）、`force_relay` 和客户端本地 `lan_routes`（该 gateway peer 后面允许安装的 LAN CIDR）。配置校验包括：
  - peer 公钥/虚拟 IP 不能与本地相同，不能重复；
  - 虚拟 IP 必须是合法 IPv4，拒绝回环、组播、广播、未指定；
  - peer 名称唯一；静态 peer 数量 1..64（自动同步后内部允许 0 个 peer 表示网络暂只有本地成员）；MTU 68..4096；
  - rendezvous/relay 地址和公钥成对出现；force_relay/relay 可用性与节点级 relay 配置一致；
  - 未知 JSON 字段、尾随 JSON、非法时长/地址/公钥、重复项都会在 TUN 打开前失败。
- 自动模式：`control`/`control_key`/`network` 成组出现；`peers` 必须省略；`virtual_ip` 可省略或作为 preferred 兼容写法，也可用 `preferred_virtual_ip`；与静态 peers 互斥；必须配置 rendezvous 或 relay，否则没有 peer 连通路径；`preferred_virtual_ip` 仅是请求，不保证分配。同步结果通过 `ApplyLease` 转换为静态配置：校验公钥/名称/IP 唯一、IP 合法、不包含本地地址、数量上限、自己出现在成员列表且 IP 与租约一致，然后再次 `Validate` 后才打开 TUN。
- 运行时 `mesh.Node` 为每个 peer 保存配置、公钥、虚拟 IP、relay/force 标志、inbound direct/relay channel、probe channel、发送队列、当前 link、收发/丢包统计。网络只有本地成员时创建仅含本地虚拟 IP 的 TUN，不启动共享 socket/peer listener，节点保持运行并等待控制面续租/成员变化。
- 路由表包含 peer `/32` 与 peer 的 `lan_routes` CIDR，按最长前缀匹配；未知目的地址/无匹配丢弃并计数/限速日志；相同前缀不同 peer 的歧义在配置/控制面校验，路由表仍返回无匹配而非静默选路。每个 peer 的发送队列和 TUN 写队列有界。每个节点在 `newNode` 根据有效配置构建 `packetACL`；peer 入站包在写入 TUN 前过滤，TUN 出站包仅在对端发送队列接受后更新返回状态。ACL 与 Linux/Windows 平台无关，状态表有界、带超时和并发锁。
- 自动模式客户端把从控制面获得的授权 LAN CIDR 合并到 peer `lan_routes` 并安装到 TUN；静态模式从 peer 本地 `lan_routes` 安装。网关节点使用本地 `lan_routes` 做 ACL/转发；客户端路由与网关转发均不依赖控制面发现结果。
- 共享服务（rendezvous/relay）不可用时不导致节点直接退出：需要该服务的 peer 失败，其他 peer 仍可工作；服务恢复不自动重连。一个 peer 的直连/relay 失败只记录该 peer 错误，不取消其他 peer。
- 自动模式下控制服务不可用时不分配 IP、不打开 TUN；运行中控制连接断开、续租失败、租约过期、成员被移除、路由集合变化或同步响应校验失败时，取消 mesh 并清理 TUN/路由/socket/链路后返回错误。续租 interval 为 `min(TTL/3, 30s)`（最低 100ms）；续租响应会再次做成员/IP 校验，本地 IP 变化视为错误；成员列表变化只记录日志，peer 列表更新需重启节点。所有 peer 都失败时节点返回错误并清理；至少一个 peer 仍活跃时节点继续运行。服务发现刷新失败只记录日志；路由发现失败或变化会触发清理失败；本地 ACL/网关转发不依赖控制服务，静态模式控制服务不可用时继续过滤/转发。

## 12. 生命周期与清理

- 配置模式先加载并校验 JSON；自动模式随后连接控制服务认证、`acquire`、发布服务/路由、同步成员/授权路由并校验同步结果/构建有效静态配置，全部成功后才打开 TUN。非法配置、控制认证失败、未授权、池耗尽、响应校验失败都不会创建 TUN/路由。LAN 网关在打开 TUN 前先验证 LAN 接口/路由/工具可用性；实际转发规则在 TUN 创建且接口存在后安装，失败时关闭 TUN 并回滚已创建的规则/`ip_forward`。
- 单 peer 手工模式、rendezvous 模式、relay 回退模式和 `--force-relay` 保持 P0/P1/P2A/P2B 行为；静态多 peer 配置保持 P3A 行为；配置模式复用共享 socket、rendezvous、relay、listener 和 E2E 实现。
- 多 peer 节点关闭顺序：取消节点 context → 关闭各 peer 链路 → 关闭多 peer listener → 关闭 relay 连接 → 关闭 rendezvous → 关闭共享 socket → 关闭 LAN 网关规则（恢复 `ip_forward`）→ 关闭 TUN（删除本进程安装的 peer/LAN 路由）→ 等待 goroutine → 排空 inbound 队列。`mesh.Run` wrapper 在 `Node.Run` 提前返回时也保证 `Close`，避免控制面取消/启动阶段失败留下 TUN。
- 自动模式在主进程等待 mesh 与控制续租循环；控制连接关闭、续租失败/租约失效/成员移除/路由集合变化导致控制 loop 失败时取消 mesh，等待 mesh 清理完毕后返回错误；控制客户端在退出时关闭 QUIC 连接和自有 UDP transport。控制面不做自动重连；peer 列表/路由变化需重启节点应用。
- Linux TUN 的非阻塞/poll 读取保证关闭能中断读；Linux 网关规则安装失败/退出按记录删除本进程链和跳转并恢复 `ip_forward`，不修改用户的 FORWARD/POSTROUTING 其他规则或默认路由；Windows TUN 关闭按记录删除每 peer `/32`、LAN 前缀路由、地址、session 和适配器。
- 一个 peer 断开只清理该 peer 的链路、队列和 inbound 资源；其他 peer 继续。进程退出时删除本进程创建的每 peer `/32`、LAN 路由、地址和网关规则，不删除其他进程创建的路由/适配器/防火墙规则。
- 不自动重连；测试结束后清理临时身份、日志、配置、状态文件、netns、NAT/转发规则、进程和 DLL 副本。

## 13. 平台与验证

- **Linux**：P0/P1 手工直连、P2A 单侧 NAT、P2B force/relay 双侧 NAT 回归保持通过。P3A 在 Linux netns 中验证三节点：A 同时连接 B/C，A-B 直连，A-C 使用 per-peer `force_relay` 确定性走 relay（B-C 可 ping）；每个节点两个 `/32` peer 路由；A↔B、A↔C、B↔C 双向 ping 与 1172 字节 payload 通过；停止 B 后 A-C 仍可用，B 的 TUN 清理，进程/netns 无残留。
- **Linux P3B**：`demo-control-netns.sh` 启动控制/rendezvous/relay 和三节点 A/B/C：控制服务按显式成员表分配 10.200.0.10/.11/.12；节点自动同步 3 个成员并建立 A-B 直连、A-C/B-C relay；双向 ping 和 1172 字节 payload 通过；客户端重启保持 IP；停止控制服务后节点退出并清理 TUN，重启控制服务后租约/成员保持；未授权节点 D 在打开 TUN 前失败；移除 C 后 A/B 保持原 IP、同步列表变为 2 个成员、状态文件移除 C，C 的新进程在打开 TUN 前返回 `unauthorized_member`。
- **Linux P3C**：`demo-services-netns.sh` 三节点自动模式发布/发现服务并验证直连与 relay ACL：A 直连访问 B 的授权 TCP/UDP 成功，C 经 relay 访问其授权 TCP/UDP 成功；未授权 peer、未发布端口和未授权 UDP 均被丢弃；B 主动连接 A 的授权服务返回流量正常；撤销 C 的授权并重启节点后 C 的新连接失败；停止控制服务后静态模式仍按本地 ACL 放行 A、拒绝 C；进程、TUN、netns 清理。
- **Linux P3D/P3D.1**：`demo-gateway-netns.sh` 在网关 B 的独立 LAN 接口 `lan0` 上发布 `192.168.2.0/24`，真实 LAN 主机有 `.50/.51` 两个地址；A（直连）和 C（relay）授权后 TCP/UDP/ICMP 访问成功；未发布 LAN、默认路由/公网目标被拒绝；撤销阶段确定性让 C 在 B 重新发布前先启动并完成路由同步，控制服务确认 B 旧连接断开后 C 无旧路由，B 重连发布仅允许 A 的新列表后 A 获得路由、C 不得路由，C 强制路由仍被网关 ACL 拒绝；控制面停止后静态模式 A 通过本地 peer `lan_routes` 在 `masquerade=false` 下访问 LAN，C 本地路由仍被网关 ACL 拒绝；网关启动把 `ip_forward` 0→1，退出恢复 0，规则链/跳转清理，客户端 TUN 清理；进程/netns/LAN 服务无残留。控制面单元测试验证 active 路由绑定当前连接、断开立即不可见、重连未发布不可见、控制重启后旧持久化 metadata 不返回、旧连接关闭不清除新发布、旧连接发布 `stale_connection`、新 allowed_peers 覆盖、持久化 state 不存 active。
- **Linux P3E**：`demo-manage-netns.sh` 在隔离 netns 启动 control/rendezvous/relay、`ltmeshd --manage` 与 peer；验证 manager 非 loopback 地址拒绝、0600 token/identity/config/log、loopback API 无 token 401、缺 CSRF/跨源 403、无 CORS、内嵌 UI、status 的 lease/peer/LAN route、日志脱敏/限额、配置严格校验/保存/备份、API 停止后真实 TUN/iptables/ip_forward 清理、API 启动/重启重新安装、manager 退出清理；token/identity/log/config 权限和临时状态清理。重复运行稳定。
- **P3E 管理单元/发布验证**：loopback/认证/CSRF/CORS、配置未知字段/原子替换/备份/回滚、identity 不变、status 与 fake core、核心启停/重启、settings 持久化、日志脱敏/过滤/轮转；`scripts/build-release.sh` 生成并检查 Linux tar.gz 与 Windows zip（无 DLL/真实 config/identity/日志/token/state/测试文件/真实 64-hex 示例 key）；`--prefix` 安装/默认 uninstall 保留配置/身份/`--purge` 删除验证；systemd unit 语法 verify；Windows install.ps1 非管理员权限错误、管理 API（无 TUN）在普通用户会话可启动/读取状态。
- Windows 10/11 amd64：P1 Wintun TUN 保持；P2B/P3A/P3B/P3C/P3D/P3E 的 e2e/relay/p2p/rendezvous/tunnel/control/gateway/manage/identity/tun/wintun/config/mesh/version 单元测试在 Windows 上通过；Windows `ltmesh-relay`/`ltmesh-control` 可在非管理员会话启动；Windows `ltmeshd --manage` 可在非管理员会话提供 loopback 管理 API/UI（无配置时不启动核心），核心 TUN 仍需要管理员和 Wintun DLL；Windows `ltmeshd` 自动模式可连接控制服务并取得虚拟 IP，随后在 TUN 创建阶段因缺少用户提供的 Wintun DLL/管理员权限明确失败。Windows 客户端 LAN 前缀路由行构造和网关显式未实现检查通过；真实 Windows↔Linux 单 peer、多 peer、自动 IP、服务授权或 LAN 路由/网关 TUN 联调需要管理员权限，当前开发会话未执行。Windows 原生 Service/托盘未实现，发布包使用管理员 logon Scheduled Task。
- **Android（P4B.1）**：已在隔离 Linux 构建主机安装 Java 17/Android SDK 35/NDK 27/Gradle 8.9/gomobile 并真实生成 AAR 与 debug APK；在 Android 14（API 34）x86_64 模拟器验证身份/配置、通知权限、VPN 授权拒绝/允许、specialUse 前台通知和 Stop、UI Disconnect、进程强停、旋转、`onRevoke`，以及经 relay 与 Linux 对端的 ICMP 和授权 TCP 服务访问。Linux `-tags androidtest` 覆盖 fd 适配、VpnService Builder 参数/路由、control acquire/start/stop、失败清理、配置/身份权限和日志脱敏。Android 15 模拟器在 1.9 GiB 宿主上不稳定；真实设备/OEM、Android 直连、网络切换、其他 VPN 占用时的 `establish()` 失败和客户端 LAN 网关访问仍未验证；APK 为 debug 签名。详见 [`docs/ANDROID.md`](ANDROID.md)。
- **双侧 NAT**：Linux MASQUERADE 是端口受限 NAT；P2A 诊断脚本预期失败，P2B/P3A relay 回退/强制脚本通过。
- macOS 不在当前阶段；Android 为 P4B 客户端（见第 18 节），iOS 为 P4C 客户端（见第 19 节，已在 iPhone 14 Pro Max / iOS 16.6.1 / TrollStore 2 完成关键真机验收）。

## 14. 后续路线

- **P3B（已完成）**：自建控制面、显式成员授权、自动虚拟 IP 分配/租约/持久化与节点 peer 配置同步。
- **P3C（已完成）**：服务发布、服务发现、每 peer 服务权限和数据面 ACL。
- **P3D（已完成）**：LAN 网关、LAN 子网发布、按 peer 授权、客户端子网路由、Linux 转发/NAT 与网关 ACL。
- **P3E（已完成）**：本地 Web 管理界面、loopback 管理 API、配置/日志安全、systemd/logon-task 后台运行、Linux/Windows 安装包与运维脚本。
- relay 仍只按节点公钥转发每个会话的 E2E 数据；不做通用代理、跨节点路由、账号体系、服务代理、用户态 TCP 栈、默认出口/WAN 代理或公网 NAT。

## 15. 安全边界

- 不自行实现密码学原语；使用 Go 标准库 Ed25519/X.509/TLS 1.3、X25519、HKDF-SHA256、AES-256-GCM 和 `quic-go`。
- rendezvous 只交换元数据；relay 只按已注册节点公钥路由，不接受任意目标地址；客户端固定服务端公钥，服务端验证客户端证书。
- 控制服务使用独立 Ed25519 身份、TLS 1.3 双向认证和固定 `control_key`；只对显式配置的成员返回 IP/成员列表/续租/服务元数据，不转发 TUN/relay/服务数据；控制状态文件原子写入、限制权限，只保存公钥/IP/租约和服务元数据，不保存私钥或会话密钥。服务登记 owner 从 TLS 身份取得，节点只能替换自己的服务；发现只返回 owner 或 allowed peer 可见的服务且不返回 allowed_peers。
- 数据面 ACL 是最终强制点：源/目标虚拟 IP、已发布服务端口、peer 授权、ICMP 策略、分片/协议默认拒绝、有界返回状态；未授权包不写入 TUN、不广播、不转发；控制面不可用/发现失败时本地 ACL 仍生效；丢弃日志只含元数据并限速。
- LAN 网关只转发显式发布且按 peer 授权的 LAN CIDR；网关 ACL 拒绝未授权 peer/未发布 CIDR/overlay/WAN/默认路由/其他协议/分片；Linux FORWARD 链只对授权 flow 接受并对 TUN 来源 peer 的未匹配流量 DROP；NAT 只匹配授权 peer 源/目标 LAN CIDR/出 lan_interface；不修改 WAN 默认路由，不 flush 用户规则，退出恢复 `ip_forward` 并删除本进程链；Windows 网关明确未实现。
- 客户端只安装控制面/本地静态配置授权的 LAN CIDR；`0.0.0.0/0` 在配置、控制面、TUN 路由层均拒绝，不覆盖系统默认路由；路由表最长前缀匹配，无匹配丢弃；LAN 返回流量必须来自某一 gateway peer 的授权 LAN CIDR 或 gateway 虚拟 IP 且匹配本地 outbound flow；无状态/跨 gateway 源/未授权 LAN 返回丢弃。
- LAN 路由 owner 从 TLS 身份取得，节点只能替换自己的路由；重叠不同网关/网络 CIDR/默认/保留范围拒绝；路由状态文件原子写入、0600，只保存 `lan_interface`、name/CIDR/allowed_peers/masquerade，不保存私钥或会话密钥。
- 自动模式在控制面响应通过再次校验前后都不打开 TUN；控制连接断开、续租失败、租约过期、成员移除或响应非法时清理 TUN/路由/链路并返回错误；不做自动重连；自动模式与静态 peers 互斥，单个客户端进程只加入一个网络。
- 多 peer 配置在打开 TUN 前完成校验；peer 公钥/IP 唯一、不能等于本地；直连 listener、probe、relay 客户端和路由表都只包含配置项。自动同步结果同样校验，不因控制面可用而信任任意 peer。
- TUN 分发按目的 IPv4 精确查找 peer；未知目的地址丢弃，不广播、不跨 peer 发送；不做内核转发。
- relay 客户端只允许配置的 relay peer；目标客户端校验发起方；未授权 peer 被拒绝；relay 不能成为开放代理。
- 每个 relay 会话独立 E2E 密钥/序列；relay 不持有会话密钥、不解析载荷；日志不输出私钥、E2E 会话密钥或 IP 包明文。
- 每个 peer 有独立有界队列和清理路径；慢/断开 peer 不阻塞其他 peer；共享服务失败只影响依赖该服务的 peer。
- Wintun 是外部可选运行依赖；仓库不分发 DLL，不调用会删除共享驱动的 API；测试临时 DLL 和身份文件在验证后删除。
- 管理 API 只绑定字面 loopback，token/CSRF/同源/无 CORS/CSP 限制本地浏览器滥用；token 只存在 0600 文件，不予日志/API 返回；管理 API 只读身份路径/公钥，没有覆盖身份端点；配置使用严格 schema、.bak、原子 0600 写入和失败回滚；日志/API 在输出前脱敏且不含载荷、私钥、E2E/session key 或 token。
- 管理核心仍复用现有 mesh/control/relay/gateway 包，不复制协议/ACL/网关逻辑；管理服务只控制一个本地节点，不提供远程/云管理或控制面服务端管理；Linux systemd 以 root 运行（需 TUN/网关能力），Windows 使用受限 state ACL 的管理员 logon task，不打包 Wintun DLL，不伪装原生 Windows Service/托盘；停止/重启/退出通过原 context 清理路径执行。

## 16. 本地管理界面、服务化与发布（P3E）

- **进程形态**：`ltmeshd --manage` 在同一进程内包含管理服务器（`internal/manage`）和受管核心。核心通过 `CoreRunner` 回调启动，管理服务器用 context 的取消/等待实现停止/重启；实际核心仍调用现有 `runControlMode`/`mesh.RunWithStatus`，不复制 mesh/control/relay/rendezvous/gateway 协议或 ACL 逻辑。管理服务器在核心停止或核心启动失败时仍保持 loopback API/UI 可用。`--manage-no-auto-start` 可先起 UI 再手动启动核心。
- **传输与认证**：HTTP 只绑定字面 loopback IPv4/IPv6 地址（默认 `127.0.0.1:7781`）；非 loopback 地址在 manager 创建和监听前验证并拒绝。除 `/api/health` 外，管理 API 需要随机 bearer token（首次启动生成 32 字节随机 hex，以 0600 原子写入 token 文件；不会写入日志/API）。写请求要求 `X-LTmesh-CSRF: 1`、同源 `Origin`（若提供）、`Sec-Fetch-Site` 非跨站；不发送 CORS 头，OPTIONS 405。停止/重启核心和配置回滚还要求显式 `X-LTmesh-Confirm`/`confirm`。页面使用 `sessionStorage` 保存 token，不把 token 放入 URL/HTML/日志。
- **UI**：`internal/manage/web/*` 通过 Go `embed` 编入二进制，无前端构建链、无外部 CDN。状态页显示 identity/name/public key/虚拟 IP/control/lease/TTL、peer 链路类型与收发/丢包、services、LAN routes、核心运行/上次动作/错误；配置页包含 control/static 字段、peer/services/LAN routes 表格、allowed_peers 多选、高级 JSON、校验/保存/恢复备份、Windows Wintun DLL 设置；日志页有级别/行数过滤；核心操作有确认框。静态资源带 CSP/无 CORS/nosniff/no-referrer/frame-ancestors 限制。
- **状态数据**：`mesh.Node.Snapshot` 在并发安全下读取 peer link 类型、连接状态和原子 tx/rx/drop 计数；控制层 reporter 合并 lease/members/services/routes。管理 API 只输出安全状态字段，不输出私钥、E2E/session key、数据载荷或 token；`identity` 只返回路径和公钥，配置响应只返回经过严格解析的节点配置（节点配置本来不含私钥）。
- **配置与身份**：`GET/PUT /api/config` 通过 `config.Parse` 做完整 JSON/unknown-field/config 语义校验；保存前把旧文件写为 `<config>.bak`，再同目录临时文件、fsync、0600、原子 rename；校验/写入失败不改变旧文件。`/api/config/rollback` 校验备份后交换回滚；`/api/config/validate` 只校验不写入。配置 API 不接受路径参数；身份文件只通过 `--identity` 加载/创建，`/api/identity` 只读，无覆盖接口；安装器也只在文件不存在时创建。`wintun_dll` 作为独立 management setting 保存，不污染严格节点 schema。
- **日志**：`manage.LogRing` 是有界内存 buffer，按 info/warn/error 推断级别；所有行在进入 API/文件前删除本地私钥 hex 和 `private_key/session_key/e2e_key/secret/password/token/authorization` 赋值。可选 `--manage-log-file` 用 0600、2 MiB 上限、2 个轮转备份；Linux systemd 默认 journald，Windows logon task 写受限状态目录日志。日志不包含 token、私钥、session key、载荷或认证头。
- **服务化**：
  - Linux tar.gz 包含 `share/ltmesh/ltmesh.service`；systemd unit 以 root（UMask 0077、NoNewPrivileges、PrivateTmp、ProtectHome、ProtectSystem=yes）运行 `ltmeshd --manage`，config `/etc/ltmesh/config.json`、identity `/var/lib/ltmesh/identity.json`、state/token `/var/lib/ltmesh`，journald 日志；停止服务经 Manager context 调用核心清理 TUN/routes/网关规则。安装脚本还支持 `--prefix DIR --no-systemd` 做隔离验证和普通用户非服务方式。
  - Windows 不实现原生 Windows Service/托盘；zip 中 `install.ps1` 在管理员 PowerShell 下安装到 Program Files、受限 ProgramData state/log/identity/token，并注册最高权限的 logon Scheduled Task 运行 `ltmeshd --manage`，创建 Start Menu URL。卸载脚本先调用本地 `/api/core/stop` 做 TUN/路由清理，再停止任务/进程；`-Purge` 删除用户配置/状态。Wintun DLL 不打包，由用户提供并可在 UI settings 或安装参数配置；TUN 仍需管理员权限。
- **发布**：根 `VERSION` 是唯一版本来源，构建时通过 `-ldflags -X ltmesh/internal/version.Version=...` 注入，`internal/version` 单测校验与 VERSION 一致；`scripts/build-release.sh` 使用 `CGO_ENABLED=0`、`-trimpath -buildvcs=false` 构建 Linux/Windows/amd64，生成 tar.gz/zip；`scripts/check-release.py` 检查必需文件、顶层路径和禁止项（DLL、真实 config/identity、日志/token/state/测试文件、示例配置中的 64-hex key）。包不含身份、配置、日志、状态或 Wintun DLL。
- **验证**：Linux `demo-manage-netns.sh` 在隔离 netns 启动控制/rendezvous/relay、manager 和 peer，验证 loopback API/token/CSRF/Origin、内嵌 UI、status 与 peer/lease/LAN route、日志脱敏/限额、配置校验/原子保存/备份、API 停止/启动/重启后真实 TUN/iptables/ip_forward 清理与重装、manager 退出清理和 token/identity/log 0600 权限；单元测试覆盖 loopback 拒绝、认证/CSRF/CORS、配置 unknown-field/备份/回滚、identity 不变、status 与 fake core、settings 持久化、日志脱敏/过滤/轮转。发布脚本生成并检查 Linux tar.gz 和 Windows zip；Windows 单元测试覆盖 manage 及全部旧包，真实管理员 TUN/Wintun 实机受当前非管理员环境阻塞。
- **限制**：不做远程/公网管理、账号体系、云托管、自动升级、Windows Service/托盘、Android/iOS 其他移动端（Android 见 P4B，iOS 见 P4C）；不做动态热更新/断线重连；管理核心目前只运行一个节点配置，不提供控制面/relay/rendezvous 服务端的管理；核心配置变化需保存后手动重启核心。P3D Windows 网关 forwarding/NAT 未实现限制保持。

## 17. OpenWrt 网关与打包（P4A）

- **构建边界**：桌面 Linux 网关继续是 `internal/gateway/gateway_linux.go`（build tag `linux && !openwrt`，iptables）。OpenWrt SDK 构建使用 `go build -tags openwrt`，只编译 `internal/gateway/gateway_openwrt.go`（nftables）；包依赖 `firewall4`/`nftables-json`，不需要 `iptables`。共享的配置校验/LAN route/peer ACL/协议/控制面逻辑不变；Windows 构建选择和消费者不变。OpenWrt 包只包含 `ltmeshd`、init/wrapper/helper 和示例配置；不包含真实身份、配置、token、日志、运行时状态、Wintun DLL 或服务端程序。
- **fw4 集成**：`ltmesh-fw4-setup ensure` 只创建两个固定 UCI firewall include 节 `firewall.ltmesh_forward`/`firewall.ltmesh_srcnat`（`type nftables`、`position chain-prepend`、`chain forward/srcnat`、path 指向 `/etc/ltmesh/fw4-*.nft`），不修改用户其他 firewall 或 WAN 配置。fw4 把 include 文件和 `return` 式语句直接插入真实 `table inet fw4` 链头；不使用会被 fw4 策略继续 drop 的独立 base chain。生成的 forward 规则只匹配 `iifname tun` + 授权 peer `/32` + 显式 LAN CIDR + `oifname lan_interface`，反向只匹配 LAN CIDR 返回授权 peer；随后为每个配置 peer 的 TUN 来源生成 DROP 兜底。srcnat 仅在 route=`masquerade:true` 时匹配授权 peer/目标 LAN CIDR/出接口并 `masquerade`；无 `0.0.0.0/0`、WAN 或默认出口规则。userspace P3D/P3D.1 ACL 仍是 TUN 写入前的最终授权点。
- **生命周期/回滚**：`Manager.Open` 先验证接口/路由，再设置 UCI include 节、写 0600 的 include 文件、按需记录并设置 `ip_forward`、`fw4 reload`；写入/重载/转发失败按快照回滚文件、转发状态并重载旧规则。`Close` 把文件改为 inactive 注释、重载 fw4、恢复 `ip_forward`，不清空用户规则；`fw4 reload` 失败时恢复旧文件并报错。wrapper 每次启动先清理上次残留的 UCI 节/文件并 reload，再记录 `ip_forward` 原值；正常停止、manager SIGKILL 或 procd respawn 都通过 wrapper cleanup 恢复 `ip_forward`、移除 include 节并让 fw4 去掉本程序规则。包管理器 prerm hook 再做一次确定性 UCI remove/fw4 reload，避免卸载竞态。
- **procd/进程模型**：`/etc/init.d/ltmesh` 使用 `USE_PROCD=1`，启动前检查配置/身份/依赖/TUN，缺失时明确报错并拒绝启动实例；`/usr/lib/ltmesh/ltmesh-run` 运行 `ltmeshd --manage --manage-auto-restart` 并在子进程退出时清理。manager 的 `AutoRestart` 只用于服务包装：核心因启动时网络/control 未就绪失败时每 3 秒重试；显式 stop 设置停止标志并禁止重试。初始 auto-start 失败/核心意外退出都会触发受控重试；管理 HTTP 服务在核心重试期间仍保持 loopback 可用。这解决路由器重启时 procd 在 WAN/control 就绪前启动服务的启动竞态，不改变无 `--manage-auto-restart` 的桌面 manager 行为。
- **路径/权限**：`/etc/init.d/ltmesh`、`/usr/lib/ltmesh/ltmesh-run`、`/usr/lib/ltmesh/ltmesh-fw4-setup`、`/usr/sbin/ltmeshd`；用户/运行时文件在 `/etc/ltmesh`（持久区）：`config.json`、`identity.json`、`management.token`、`settings.json`、`fw4-forward.nft`、`fw4-srcnat.nft`、`ip_forward.original`。init 首次启动创建 identity（0600，已存在不覆盖），manager 创建 token（0600）；`/var` 临时文件不承载持久身份/配置。日志走 procd/logd。管理 UI/API 仅 loopback，通过 SSH 隧道访问；OpenWrt 不安装 LuCI/uhttpd/LuCI 配置页。
- **打包**：`scripts/build-openwrt.sh` 用 Go 1.27 以 `-tags openwrt` 构建静态二进制，再交给官方 24.10/25.12 SDK 的 `ipkg-build`/`apk mkpkg` 生成包和 metadata/scripts/conffiles；不手工伪造 ipk/apk。版本来自根 `VERSION`，包版本 `0.4.0-r1`（支持 `--release` 做升级验证）。24.10 输出 gzip-tar `.ipk`（debian-binary/control.tar.gz/data.tar.gz），25.12 输出 ADB `.apk`（未签名，`apk add --allow-untrusted` 或管理员自签）；依赖 `kmod-tun`、`ip-full`、`firewall4`、`nftables-json`、`uci`。`scripts/check-openwrt-package.py` 检查必需文件、禁止的真实配置/身份/token/日志/Wintun/状态/64-hex 示例 key、ipk 格式/依赖/conffiles/脚本和 apk metadata/依赖/脚本。
- **验证**：真实 OpenWrt 24.10.8/25.12.7 x86_64 KVM VM（独立 QEMU user-net，官方镜像）验证安装/依赖/升级重装/uninstall、procd 启停/重启/崩溃 respawn、身份自动创建与配置/身份持久化、SSH 隧道管理 API/UI、control/relay 自动 IP/peer、服务 ACL、授权 peer 访问 LAN（ICMP/TCP/UDP）、未授权 peer/未发布 CIDR/无默认路由、masquerade=true、`fw4 reload` 保规则、停止/崩溃/卸载后的 TUN/路由/规则/UCI/`ip_forward` 清理。arm64/armv7 仅做 Go 静态交叉编译验证；未构建/运行对应目标 SDK/VM 包。桌面 Linux iptables/Windows 回归继续通过，未改动 P0–P3E 协议/wire format/安全边界。
- **未实现/边界**：不提供 LuCI、UCI 配置生成器、OpenWrt 服务端包、签名 apk、默认 WAN 出口、Windows LAN 网关、动态热更新/断线重连、跨节点路由；OpenWrt 网关依赖真实 LAN 接口持久配置，包不会自动创建/配置 LAN/WAN、UCI 网络或路由。

## 18. Android 客户端（P4B / P4B.1）

- **边界/构建**：Android 只作客户端。Android-specific 文件使用 build tag `android || (linux && androidtest)`；桌面 Linux/Windows/OpenWrt 构建不受影响。Android 编译时不包含 `tun_linux.go`/`gateway_linux.go`/Windows 实现，gateway Android 后端明确拒绝 `lan_interface`/`lan_routes`。Go 桥接包 `mobile/androidbridge` 公开最小 API；Android App 使用 Java/Gradle，不启动 `ltmeshd` 外部进程，不使用 `/dev/net/tun` 或 `ip`。
- **TUN/fd 适配**：`internal/tun/android_tun.go` 的 `OpenAndroidFD(fd, mtu)` 包装 `VpnService.Builder.establish()` 返回的 packet TUN fd；Go 设置为非阻塞并只用 read/write/poll/close，Close 幂等。`internal/tun/tun_fd.go` 的 Linux 测试 fd 适配用于 socketpair 单测。`mesh.RunWithTUN`/`PrepareAndroidTUN` 复用现有 `Node`、路由表、服务 ACL、peer/relay/tunnel/control 逻辑，仅把 TUN 来源替换为调用方传入的 `tun.Device`；`PrepareAndroidTUN` 只返回 virtual IP、MTU、peer `/32` 与授权 LAN CIDR，拒绝网关字段。
- **VpnService.Builder**：App 设置 session、`setMtu(1200)`、`addAddress(virtualIP, 32)`，为每个 peer `/32` 和授权 LAN CIDR 添加 `addRoute`；不添加 `0.0.0.0/0`，不接管 DNS。`establish()` 返回 null（权限未授予/其他 VPN 占用/失败）时停止核心并清理；`VpnService.prepare` 权限未获准时不启动服务。fd 通过 `detachFd()` 转移给 Go，Go 在错误/Stop 时关闭，Java 不重复关闭。
- **Go 桥接**：`Engine` 加载/创建 app 私有身份（0600），`SaveConfig` 严格校验、拒绝 Android 网关字段并原子写 0600；`ValidateConfig`/`LoadConfig`/`ExportPublicKey` 只暴露安全信息；`StatusJSON`/`LogsJSON` 返回公钥/交换状态和 `manage.LogRing` 脱敏有界日志。`controlAcquireConfig` 连接 control、获取 lease/members、发布/同步服务和路由并保留 control 连接；`StartWithFD` 在该连接上运行续租循环（失败/IP 改变/路由变化取消核心），`Stop` 取消核心、control、socket/fd 并等待清理。静态配置不建立 control 连接。生产桥接没有私有密钥读取/导出接口。
- **生命周期**：`LtmeshVpnService` 是前台 `VpnService`（`FOREGROUND_SERVICE_SPECIAL_USE`），通知显示 Connecting/Connected/Stopping/Error 并含 Stop action；`START_NOT_STICKY`。Activity 只做配置/状态/日志/权限/连接按钮；Activity 旋转/销毁不停止 service；用户显式 Stop 或系统 `onRevoke()` 会取消核心、关闭 fd、停止通知/service。进程被杀/强停后不静默重连；网络切换/lease/control 失败时 monitor 检出并清理，需用户重新连接（无自动重连）。一次只允许一个活动 VPN 会话；服务检查 Go state，系统另一 VPN 占用由 prepare/establish 失败路径处理。
- **安全/存储**：身份 `filesDir/identity.json`、配置 `filesDir/config.json` 均在 app 私有目录且 0600；`allowBackup=false`/`fullBackupContent=false`；无外存/root/shell；仅公钥可显示/复制；日志在输出前脱敏私钥、token/session/e2e key 等；无默认路由/WAN 出口、无 DNS 代理；Android 无 LAN 网关。gomobile AAR 为生成物不提交；P4B.1 实际生成的 debug APK 同样不提交。
- **验证**：Linux `-tags androidtest` 覆盖 fd 读写/非阻塞/Close、Builder 地址/MTU/peer+LAN 路由/拒绝默认路由、control acquire/保留连接/Start/Stop 清理、control 获取失败、配置 0600、私钥不入日志/状态；`GOOS=android GOARCH=arm64 CGO_ENABLED=0 go build ./mobile/androidbridge` 通过。P4B.1 在 Android 14（API 34）x86_64 模拟器实际验证身份/配置、通知权限授权、VPN 授权拒绝/允许、specialUse 前台通知、通知 Stop、UI Disconnect、屏幕旋转、进程强停、通过临时第二 VPN 触发 `onRevoke`，以及强制 relay 与 Linux 对端的双向 ICMP/授权 TCP 服务访问；停止路径清理 TUN/service/通知且无自动重连。API 35 模拟器因 1.9 GiB 宿主内存不足系统服务/UI 不稳定，未作为通过依据。
- **限制/未验证**：不做 macOS、Android/iOS LAN 网关、账号/云托管、自动更新、自动重连、服务 owner 管理 UI、精细流量统计、DNS 接管；Android 只安装显式 peer/LAN 路由。真实设备/OEM、Android 直连、网络切换、其他 VPN 占用时的 `establish()` 失败、Android instrumentation 和客户端 LAN 网关访问仍未验证；APK 为 debug 签名，P4C iPhone 见第 19 节。

## 19. iOS 客户端（P4C）

- **边界/构建**：iOS 只作客户端，使用 Go `ios` build tag 与 cgo；`ioslib` 为 `package main` 的 c-archive 导出包，SwiftUI App 与 PacketTunnel Extension 通过 bridging header 静态链接 `libltmeshcore.a`，不使用 gomobile。现有协议/控制面/ACL/relay/rendezvous 语义不变；iOS 不包含桌面 TUN/ip 命令/外部 `ltmeshd`。
- **packet fd 桥**：Swift 创建 `AF_UNIX SOCK_DGRAM` socketpair；一端经 C API `ltmesh_engine_start_with_fd` 交给 Go `IOSPacketDevice`，另一端由 Swift 用 `NEPacketTunnelFlow.readPackets`/`writePackets` 泵送 IP 包。socket 两端非阻塞、`SO_NOSIGPIPE`、带收发缓冲；无 `/dev/net/tun` 和新 TUN 驱动。Go 移动端 mesh adapter 增加 `ios` tag，复用 `Mesh.RunWithTUN`/`PrepareAndroidTUN` 的 peer/relay/control/ACL 逻辑。
- **网络设置**：`NEPacketTunnelNetworkSettings` 设置 IPv4 `/32` 本地地址、MTU 1200、peer `/32` 与授权 LAN CIDR 的 `includedRoutes`；拒绝 `0.0.0.0/0`，`dnsSettings=nil`，不实现 LAN forwarding/NAT。
- **身份/配置**：App Group `group.com.ltmesh.ios` 内 `identity.json`/`config.json`（0600）；App 与 Extension 共享；App Group 不可用时 Extension 记录并回退到 `providerConfiguration` 配置与自身容器身份，不静默丢失配置。`providerConfiguration` 仅含配置 JSON（无身份私钥）。
- **签名**：TrollStore 使用 macOS `codesign --force --sign - --entitlements`；App/Extension 各有 synthetic `LTMESH01` application/team identifier、`packet-tunnel-provider` 与 App Group entitlements；先签 extension 再签 app，`codesign --verify --deep --strict`，读取并断言 entitlements，`Payload/ltmesh.app` zip 为 IPA。不使用 `ldid`，不交付 unsigned IPA。
- **GitHub Actions**：`.github/workflows/ios.yml` workflow_dispatch；Go c-archive → XcodeGen → no-codesign xcodebuild → ad-hoc sign → IPA/artifact；可选企业签名分支从 Secrets 导入 p12/profile 并使用 manual archive/export。`macos-15-intel` 为首选标签，本次实际使用 `macos-15`（ARM64、Xcode 16.4、iPhoneOS18.5 SDK）。
- **验证**：Linux `-tags iostest` 覆盖 packet socketpair 读写/非阻塞/关闭/默认路由拒绝、Go 身份/配置/PrepareVPN/日志脱敏；CI run [51564556705](https://github.com/lingtiao/LTMesh/actions/runs/51564556705) 成功生成 ad-hoc 签名 IPA（SHA-256 `030e0aa0...539a`），entitlements 检查通过。真实 iPhone 14 Pro Max / iOS 16.6.1 / TrollStore 2 上安装并验证：App Group 共享身份、synthetic entitlements 被接受、PacketTunnel/Go core 启动、control lease（`10.240.0.10`）、relay 会话、Linux host-peer `peer connected`、双向 ping（约 170–240 ms）、overlay HTTP/TCP ACL 200、App Disconnect 与 iOS 设置关闭 VPN 后 peer/relay 清理、两次重连，以及 App 进程重建后 VPN 仍保持连接。企业签名未实测。
- **仍未验证/边界**：未验证 iOS 网络切换、直连/rendezvous（仅 force relay）、客户端访问 OpenWrt/Linux LAN 网关、其他 iOS/TrollStore 设备版本、App Store/TestFlight；未做 iOS instrumentation；企业签名无证书/profile；App Store/macOS/自动升级/自动重连不在范围。详细见 [`IOS.md`](IOS.md)。
