# ltmesh 设计（P0/P1/P2A/P2B/P3A）

## 1. 目标

做一个独立实现的 P2P 组网：设备间优先直接建立加密链路，把原始 IP 包送入虚拟网卡，让上层应用像在同一局域网/虚拟网络中一样通信。P3A 在 P0/P1 的固定公钥直连、Linux/Windows TUN、P2A 的 rendezvous、UDP 打洞和 P2B 的认证 relay/E2E 回退基础上，把单节点从“单 peer”升级为“单节点多 peer”：

```text
A(10.200.0.1/32)
  ├── B(10.200.0.2/32)  直连成功
  └── C(10.200.0.3/32)  直连失败，relay 回退

一个 TUN / 一个本地虚拟 IP / 每个 peer 独立 /32 路由和链路
```

每个 peer 独立选择直连或 relay；一个 peer 失败、断开或发送阻塞不会取消其他 peer。P3A 不实现自动虚拟 IP 分配、账号、服务发布、LAN 网关、GUI、移动端。默认仍然优先直连；relay 只在直连失败或显式强制时使用。

## 2. 身份与信任

- 节点身份是 Ed25519 密钥对；公钥的 64 位小写十六进制作为节点 ID。
- 身份文件为 JSON，权限 0600；首次运行自动生成。
- TLS 证书使用同一 Ed25519 密钥自签，证书仅用于 TLS 握手中的密钥证明，不作为 X.509 公钥基础设施信任链。
- 单 peer 数据面双方预先配置对端公钥（`--peer-key`）；多 peer 配置为每个 peer 配置独立 `public_key`。所有链路都只接受配置列表中的公钥。
- 多 peer 直连 listener 使用服务端 TLS 配置接受自签 Ed25519 客户端证书，随后从 TLS 连接状态取得节点公钥，只允许配置的直连 peer 集合；未配置公钥在控制握手前关闭。发起方仍通过 TLS 固定公钥校验目标。
- rendezvous 与 relay 服务端都要求客户端提供自签 Ed25519 证书，并验证证书自签名和有效期；节点公钥只从 TLS 连接状态取得，不信任请求中声称的节点 ID。
- rendezvous 服务端有独立 Ed25519 身份，客户端通过 `--server-key` 固定；relay 服务端有独立身份，客户端通过 `--relay-key` 固定。两者可以使用同一个身份文件，但协议、ALPN 和端口独立。
- relay 客户端只允许为配置的 relay peer 打开/接受会话；`session_open` 只接受目标节点公钥，不解析 IP:port；目标客户端再用自己的 peer 允许集合校验发起方。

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

## 4. TUN 数据面

### 4.1 通用行为

- 一个 TUN 配置一个本地 `/32` 虚拟 IP；每个 peer 配置一个 `/32` 虚拟 IP 和独立 host route。
- 从 TUN 读到的 IPv4 包按目的地址精确查找 peer：
  - 命中：进入该 peer 的独立发送队列，由该 peer 链路发送；
  - 未命中（包括本地 IP、未知 peer、非法/非 IPv4 包）：丢弃并计数/限速日志，不广播、不跨 peer 发送；
  - 各 peer 收到的包写入同一个 TUN。
- 每个 peer 有独立发送队列（有界）和独立接收路径；TUN 写路径使用有界队列。慢 peer 或断开 peer 只造成该 peer 丢包，不阻塞其他 peer。
- 不做内核路由转发/NAT；不引入多节点路由协议；不把 peer A 的包从 peer B 链路发送。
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

## 5. Rendezvous 服务

- 独立进程 `cmd/ltmesh-server`；只交换地址/在线元数据，不转发业务 IP 数据。
- TLS 1.3 + QUIC，ALPN `ltmesh-rendezvous/1`；服务端证书自签，客户端通过 `--server-key` 固定；客户端证书必须自签 Ed25519，服务端从 TLS 连接状态取得节点公钥。
- 控制协议为长度前缀 JSON（4 字节大端长度 + JSON，单条消息上限 4096 字节，版本 1）。请求类型为 `register`、`query`；响应包含版本、类型、`authenticated`、`ok`、错误码和节点元数据。
- 注册信息：节点公钥、名称、客户端声明的直接 UDP listen 地址、服务端观察到的源地址/端口/地址族。注册 TTL 默认 90 秒，客户端每 30 秒刷新；连接断开时删除注册。
- 多 peer 节点只注册一次，使用同一个 rendezvous 连接按不同 peer 公钥并发查询；查询只按精确公钥返回元数据，不提供节点列表。
- 防滥用：单消息大小上限；每连接令牌桶 10 请求/秒、突发 20；最大并发连接 1024；最大在线注册 4096；单连接最多 8 条入站流；单请求读写超时 5 秒；拒绝无效公钥、无效地址、错误版本、未知类型、畸形/超长消息。

## 6. 共享 UDP socket 与多 peer 探测

- 节点只绑定一个 `*net.UDPConn`（`--udp-listen`/配置 `udp_listen`，默认 `0.0.0.0:0`），外包 `demuxPacketConn`：以 `0x00` 开头的 ltmesh 探测包被截获，其余交给 `quic.Transport`。
- 同一个 `quic.Transport` 同时承载 rendezvous、直连/多 peer listener 和 relay 连接。
- `p2p.Socket` 保存配置 peer 公钥允许集合；探测包解码时要求：
  - 接收方等于本地公钥；
  - 发送方在允许集合内；
  - 版本、类型、时间戳窗口、Ed25519 签名有效。
- 对有效 request 只向实际发送方回复 response；`ProbeEvent` 携带发送方公钥和来源地址。单 peer 兼容通道 `ProbeEvents()` 仍保留；多 peer 使用 `PeerProbeEvents()`。
- 探测包只发送给配置 peer；`SendProbeTo` 拒绝未在允许集合中的公钥。一个 peer 的探测/候选表不会影响另一个 peer。
- 多 peer 节点只创建一个 QUIC listener；不能为每个 peer 重复创建 listener（`quic.Transport` 同一时刻只允许一个 listener）。

## 7. 多 peer 直连

- `tunnel.MultiListener` 在一个共享 transport 上监听，允许配置的直连 peer 公钥集合；每个连接完成 TLS 后按客户端证书公钥映射到 peer，未配置公钥在控制握手前关闭。
- `p2p.PeerDirect` 为单个 peer 执行直连，但不创建自己的 listener：
  - 按双方 Ed25519 公钥字典序确定发起方；
  - 发起方按候选地址顺序拨号，学习 reflexive 候选后重试；
  - 响应方从共享 listener 按 peer 公钥收到 inbound link，同时发送探测；
  - 候选地址去重，observed/listen 优先，reflexive 动态加入；
  - 一个 peer 的超时或失败只结束该 peer 的直连尝试。
- 多 peer listener 的 accept 循环按远端公钥分派：只把 link 交给对应 peer 的 inbound channel；重复 link、非响应方 link、未知 peer、force-relay peer 的 inbound link 会被关闭。
- 多 peer 直连不改变 ALPN、控制握手、TLS 固定公钥或 QUIC datagram 数据面；单 peer `p2p.Direct` 和 `tunnel.Listen`/`Dial` 仍保留。

## 8. Relay 服务与单节点多会话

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

## 9. 端到端加密

- 每个 relay 会话独立执行 3 条握手消息：Hello → Reply → Confirm。
- 每会话临时 X25519；Ed25519 签名绑定双方身份和会话 ID；HKDF-SHA256 派生双向独立 key、4 字节 nonce 前缀和 confirm key。
- 数据帧使用 AES-256-GCM；AAD 绑定帧头和会话 ID；nonce = 4 字节前缀 + 8 字节序列；严格序列校验；重复、乱序、篡改、错误身份/签名/confirm/AEAD 都会关闭会话，不降级为明文。
- 多 peer 的每个 relay 会话独立生成密钥和序列；一个会话失败不影响其他 peer 的会话或直连链路。单条明文上限 4096 字节；TUN MTU 保持 1200。

## 10. 多 peer 运行时与配置

- `--config` 使用标准库 `encoding/json` 解析多 peer JSON；配置模式与单 peer flag 互斥，`--print-key` 仍优先且不需要 TUN。
- 节点级字段：`name`、`virtual_ip`、`tun`、`mtu`、`udp_listen`、`rendezvous`/`server_key`、`relay`/`relay_key`、`rendezvous_wait`、`punch_timeout`、`relay_wait`、`force_relay`。
- `peers` 数组：`name`、`public_key`、`virtual_ip`，可选 `relay`（布尔覆盖）和 `force_relay`。配置校验包括：
  - peer 公钥/虚拟 IP 不能与本地相同，不能重复；
  - 虚拟 IP 必须是合法 IPv4，拒绝回环、组播、广播、未指定；
  - peer 名称唯一；peer 数量 1..64；MTU 68..4096；
  - rendezvous/relay 地址和公钥成对出现；force_relay/relay 可用性与节点级 relay 配置一致；
  - 未知 JSON 字段、尾随 JSON、非法时长/地址/公钥、重复项都会在 TUN 打开前失败。
- 运行时 `mesh.Node` 为每个 peer 保存配置、公钥、虚拟 IP、relay/force 标志、inbound direct/relay channel、probe channel、发送队列、当前 link、收发/丢包统计。
- 路由表按 `/32` 目的 IP 精确查找；未知目的地址丢弃并计数/限速日志。每个 peer 的发送队列和 TUN 写队列有界。
- 共享服务（rendezvous/relay）不可用时不导致节点直接退出：需要该服务的 peer 失败，其他 peer 仍可工作；服务恢复不自动重连。一个 peer 的直连/relay 失败只记录该 peer 错误，不取消其他 peer。
- 所有 peer 都失败时节点返回错误并清理；至少一个 peer 仍活跃时节点继续运行。

## 11. 生命周期与清理

- 配置模式先加载并校验 JSON，再打开 TUN；非法配置不会创建 TUN/路由。
- 单 peer 手工模式、rendezvous 模式、relay 回退模式和 `--force-relay` 保持 P0/P1/P2A/P2B 行为；配置模式复用共享 socket、rendezvous、relay、listener 和 E2E 实现。
- 多 peer 节点关闭顺序：取消节点 context → 关闭各 peer 链路 → 关闭多 peer listener → 关闭 relay 连接 → 关闭 rendezvous → 关闭共享 socket → 关闭 TUN → 等待 goroutine → 排空 inbound 队列。
- Linux TUN 的非阻塞/poll 读取保证关闭能中断读；Windows TUN 关闭按记录删除每 peer 路由、地址、session 和适配器。
- 一个 peer 断开只清理该 peer 的链路、队列和 inbound 资源；其他 peer 继续。进程退出时删除本进程创建的每 peer 路由，不删除其他进程创建的路由/适配器。
- 不自动重连；测试结束后清理临时身份、日志、配置、netns、NAT 规则、进程和 DLL 副本。

## 12. 平台与验证

- **Linux**：P0/P1 手工直连、P2A 单侧 NAT、P2B force/relay 双侧 NAT 回归保持通过。P3A 在 Linux netns 中验证三节点：A 同时连接 B/C，A-B 直连、A-C 双侧 NAT 直连失败后 relay 回退，B-C 可 ping；每个节点两个 `/32` peer 路由；A↔B、A↔C、B↔C 双向 ping 与 1172 字节 payload 通过；停止 B 后 A-C 仍可用，B 的 TUN 清理，进程/netns 无残留。
- **Windows 10/11 amd64**：P1 Wintun TUN 保持；P2B/P3A 的 e2e/relay/p2p/rendezvous/tunnel/identity/tun/wintun/config/mesh 单元测试在 Windows 上通过；Windows `ltmesh-relay` 可在非管理员会话启动。配置模式在非管理员会话下，非法配置在 TUN 前失败，合法配置会明确报告缺少 Wintun DLL/管理员权限。真实 Windows↔Linux 单 peer 或多 peer TUN 联调需要管理员权限，当前开发会话未执行。
- **双侧 NAT**：Linux MASQUERADE 是端口受限 NAT；P2A 诊断脚本预期失败，P2B/P3A relay 回退脚本通过。
- macOS、iOS、Android 不在当前阶段。

## 13. 后续路线

- **P3B**：自动虚拟 IP 分配与节点配置同步。
- **P3C**：服务发布与 peer 权限。
- **P3D**：LAN 网关/子网路由。
- **P3E**：Windows/Linux GUI 与安装包。
- relay 仍只按节点公钥转发每个会话的 E2E 数据；不做通用代理、跨节点路由、账号体系或服务发布。

## 14. 安全边界

- 不自行实现密码学原语；使用 Go 标准库 Ed25519/X.509/TLS 1.3、X25519、HKDF-SHA256、AES-256-GCM 和 `quic-go`。
- rendezvous 只交换元数据；relay 只按已注册节点公钥路由，不接受任意目标地址；客户端固定服务端公钥，服务端验证客户端证书。
- 多 peer 配置在打开 TUN 前完成校验；peer 公钥/IP 唯一、不能等于本地；直连 listener、probe、relay 客户端和路由表都只包含配置项。
- TUN 分发按目的 IPv4 精确查找 peer；未知目的地址丢弃，不广播、不跨 peer 发送；不做内核转发。
- relay 客户端只允许配置的 relay peer；目标客户端校验发起方；未授权 peer 被拒绝；relay 不能成为开放代理。
- 每个 relay 会话独立 E2E 密钥/序列；relay 不持有会话密钥、不解析载荷；日志不输出私钥、E2E 会话密钥或 IP 包明文。
- 每个 peer 有独立有界队列和清理路径；慢/断开 peer 不阻塞其他 peer；共享服务失败只影响依赖该服务的 peer。
- Wintun 是外部可选运行依赖；仓库不分发 DLL，不调用会删除共享驱动的 API；测试临时 DLL 和身份文件在验证后删除。
