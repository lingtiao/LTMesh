# ltmesh 设计（P0/P1/P2A）

## 1. 目标

做一个独立实现的 P2P 组网：设备间直接建立加密链路，把原始 IP 包送入虚拟网卡，让上层应用像在同一局域网/虚拟网络中一样通信。

P2A 在 P0/P1 的固定公钥直连和 Linux/Windows TUN 基础上增加：

```text
节点 A --(注册/查询)--> 自建 rendezvous 服务 <--(注册/查询)-- 节点 B
   |                                                          |
   +---- 同一 UDP socket 上的签名探测包 / UDP 打洞 -----------+
   |                                                          |
   +============ QUIC/TLS 1.3 固定公钥直连（ltmesh/0） =======+
```

本轮不实现中继。双方都在端口受限 NAT 后时，P2A 会明确失败，由 P2B 中继回退处理。

## 2. 身份与信任

- 节点身份是 Ed25519 密钥对；公钥的 64 位小写十六进制作为节点 ID。
- 身份文件为 JSON，权限 0600；首次运行自动生成。
- TLS 证书使用同一 Ed25519 密钥自签，证书仅用于 TLS 握手中的密钥证明，不作为 X.509 公钥基础设施信任链。
- 数据面双方都预先配置对端公钥（`--peer-key`）。TLS 握手必须验证：
  - 对端证书公钥与配置的公钥字节完全相等；
  - 证书自签名有效且在有效期内；
  - TLS 1.3 CertificateVerify 证明对端持有私钥。
- rendezvous 服务端有独立 Ed25519 身份，客户端通过 `--server-key` 固定服务端公钥。
- rendezvous 服务端要求客户端提供自签 Ed25519 证书，并验证证书自签名和有效期；节点公钥只从 TLS 连接状态取得，不信任请求中声称的节点 ID。TLS 1.3 握手同时证明客户端持有对应私钥。
- 每个数据面连接只接受一个配置的对端公钥；rendezvous 查询只按精确公钥返回元数据，不提供节点列表。

## 3. 传输

- 数据面使用 `quic-go`，ALPN 固定为 `ltmesh/0`。
- TLS 最小版本 1.3；使用自签 Ed25519 证书和 `VerifyPeerCertificate` 固定公钥。
- QUIC 使用 datagram 扩展承载完整 IP 包；IP 本身允许丢包，内层 TCP 自行重传。MTU 默认 1200。
- 连接建立后，客户端打开一个控制流发送 `LTMESH/0\n`；服务端校验后回复 `OK\n`，随后关闭控制流并进入数据面。P2A 未修改该字节格式。
- 控制握手读取和流打开/接受都受 context/显式 deadline 约束：默认 10 秒，调用方 context 的更早 deadline 优先。客户端 15 秒 dial 上限覆盖 TLS 和完整控制握手，不会落到 QUIC idle timeout。
- rendezvous 使用独立 ALPN `ltmesh-rendezvous/1`，与数据面 `ltmesh/0` 分离；rendezvous 连接不启用 QUIC datagram。
- KeepAlive 10s，MaxIdle 60s（数据面）；rendezvous 连接 KeepAlive 20s，MaxIdle 90s。

## 4. TUN 数据面

### 4.1 通用行为

- 从 TUN 读取的每个 IP 包作为一条 QUIC datagram 发送；收到的 datagram 原样写入 TUN。
- Windows 和 Linux 都按 IPv4 `/32` 虚拟地址、对端 `/32` 路由配置，MTU 默认 1200；本阶段不支持 IPv6 地址配置。
- 关闭时停止转发、结束 QUIC 连接并清理 TUN/路由。命令入口在 `main` 的 `run()` 中使用 defer，确保在 TUN 已创建后即使 rendezvous、拨号、监听或接受连接失败也会关闭 TUN 并清理。

### 4.2 Linux

- 打开 `/dev/net/tun`，`IFF_TUN|IFF_NO_PI`，默认名 `ltmesh0`。
- 使用 `ip` 配置 MTU、本地 `/32` 地址、接口 up 和对端 `/32` 路由；关闭时删除对端路由并关闭 fd。P2A 未改动 Linux TUN 实现。

### 4.3 Windows（Wintun）

- `internal/wintun` 用 `syscall.NewLazyDLL`/`NewProc` 动态加载用户提供的 `wintun.dll`，只解析公开 API；仓库不分发 DLL。
- `internal/tun` 用 `WintunCreateAdapter` 创建本进程独占适配器，用 IP Helper API 配置 MTU、本地 `/32` 地址和对端 `/32` on-link 路由；关闭时结束 session、删除路由/地址、关闭适配器，不调用 `WintunDeleteDriver`。
- 创建适配器和修改 IP 配置需要管理员权限；`--print-key` 不需要。Windows 防火墙不由 ltmesh 修改。
- 许可证边界和 DLL 放置方式见 [`docs/WINTUN.md`](WINTUN.md)。

## 5. Rendezvous 服务

- 新增独立进程 `cmd/ltmesh-server`，可由用户自行部署；只交换地址/在线元数据，不转发业务 IP 数据。
- 服务端使用 `internal/rendezvous`：
  - TLS 1.3 + QUIC，ALPN `ltmesh-rendezvous/1`；
  - 服务端证书使用服务端 Ed25519 身份自签；
  - 要求客户端证书并验证自签 Ed25519 证书；
  - 从 TLS 连接状态取得节点公钥，注册/查询请求中不携带可信节点 ID。
- 控制协议为一条双向 QUIC 流上的长度前缀 JSON：4 字节大端长度 + JSON，单条消息上限 4096 字节，版本号 1。请求类型为 `register`、`query`；响应包含版本、类型、`authenticated`、`ok`、错误码和节点元数据。
- 注册信息：节点公钥、名称、客户端声明的直接 UDP listen 地址，以及服务端观察到的源 UDP 地址/端口和地址族（IPv4、IPv6、IPv4-mapped IPv6）。
- 注册 TTL 默认 90 秒，客户端每 30 秒刷新；连接断开时服务端删除该连接的注册。查询前必须先注册；查询只按精确公钥返回元数据。
- 防滥用：单消息大小上限；每连接令牌桶（默认 10 请求/秒、突发 20）；最大并发连接 1024；最大在线注册 4096；单连接最多 8 条入站流；单请求读写超时 5 秒；拒绝无效公钥、无效地址、错误版本、未知类型、畸形/超长消息。
- 服务端不启用 datagram，不提供转发/中继接口；客户端只连接显式配置的 `--peer-key`。

## 6. 共享 UDP socket 与 NAT 映射

NAT 打洞正确性的关键约束是：**向 rendezvous 暴露源地址的 UDP socket 必须与之后 peer 直连使用同一个本地 UDP 端口/端点**。

实现方式：

- `internal/p2p.Socket` 只绑定一个 `*net.UDPConn`（`--udp-listen`，默认 `0.0.0.0:0`）。
- 该 socket 外包一层 `demuxPacketConn`：以 `0x00` 开头的 ltmesh 探测包被截获并送入 probe 处理循环；其余数据包原样交给 `quic.Transport`。
- 同一个 `quic.Transport` 同时承载：
  - 到 rendezvous 服务的 QUIC 连接；
  - 到对端的 QUIC 直连（以及监听）；
  - 探测包通过 `Transport.WriteTo` 在同一 socket 上发送。
- 因此 rendezvous 服务观察到的源地址就是这个 socket 的 NAT 映射；客户端注册的 `listen` 地址也是该 socket 的实际绑定地址。没有使用第二个 UDP socket 或伪造反射地址。
- 服务端区分 IPv4、IPv6 和 IPv4-mapped IPv6；P2A 以 IPv4 为主，IPv6 只作为候选地址，不承诺完整 IPv6 支持。
- 客户端若绑定 `0.0.0.0:port`，注册的 listen 地址是通配地址，不能直接拨号；服务端观察到的 observed 地址是主要候选。若需要额外通告局域网地址，用户可把 `--udp-listen` 设为具体本地 IP 和端口。

## 7. UDP 打洞与直连

- 候选地址：服务端 observed 地址优先；客户端 listen 地址在非通配时作为第二候选；IPv4 优先于 IPv6；去重后排序。收到对端有效探测包的源地址会作为 reflexive 候选加入。
- 探测包：固定 166 字节，magic 以 `0x00` 开头（与 QUIC 首字节可区分），包含版本、类型、发送方/接收方公钥、时间戳、nonce 和 Ed25519 签名；时间戳窗口 ±30 秒。只接受配置的对端公钥，只对有效请求回复，避免开放反射。
- 双方都在共享 socket 上周期性发送探测包，并监听对端探测包；未知/畸形包不会 panic，未知非探测包交给 QUIC 处理。
- 确定性发起方：比较双方 Ed25519 公钥字节，较小的一方发起 QUIC dial，较大的一方等待 accept。双方都创建监听，但只有发起方拨号；响应方接受第一条有效链路后关闭监听，后续重复连接被拒绝。
- 发起方按候选顺序拨号，失败后重试并吸收 reflexive 候选；默认打洞总超时 20 秒、单次 dial 3 秒、控制握手 10 秒、探测间隔 250 毫秒、初始打洞延迟 200 毫秒。
- 成功后复用现有 `tunnel` 的 QUIC/TLS 固定公钥认证和控制握手，继续用 QUIC datagram 承载 IP 包。
- 失败时返回 `direct connection failed`（包装底层原因），关闭监听、探测 goroutine、共享 socket、rendezvous 连接和 TUN；本轮没有中继回退。
- 后续 P2B 的边界：在 `p2p.Direct` 返回 `ErrDirectConnectionFailed` 后，由上层决定是否建立端到端加密的中继连接；中继端不得读取业务 IP 数据。本轮不实现任何中继代码或明文回退。

## 8. 生命周期与清理

- 手工模式：服务端先创建 TUN，再监听 QUIC；客户端先创建 TUN，再拨号。控制握手完成后进入转发。
- rendezvous 模式：先创建 TUN，再绑定共享 UDP socket，连接 rendezvous、注册、等待/查询对端、打洞并建立直连。直连成功后关闭 rendezvous 连接（服务端删除注册），共享 socket 保持到进程退出。
- 所有失败路径通过 defer 清理：TUN → 共享 UDP socket → rendezvous 连接 → 数据面链路；Windows 清理顺序为结束 Wintun session、删除对端 `/32` 路由、删除虚拟 `/32` 地址、关闭适配器。
- 不自动重连，不保留持久路由或适配器；测试结束后清理临时身份、日志、netns、NAT 规则、进程和 DLL 副本。

## 9. 平台与验证

- **Linux**：P0/P1 TUN 与手工直连保持兼容；P2A 在 Linux netns 中验证了单侧 NAT 的 rendezvous + 打洞 + 双向 ping + 1172 字节 payload。
- **Windows 10/11 amd64**：P1 Wintun TUN 保持；P2A 的 rendezvous/p2p/握手 deadline 单元测试在 Windows 上通过，Windows `ltmesh-server` 可在非管理员会话启动。真实 Windows↔Linux 经 rendezvous 的 TUN 联调需要管理员权限，当前开发会话未执行。
- **双侧 NAT**：Linux MASQUERADE 是端口受限 NAT，P2A 诊断脚本预期失败；这验证了 P2B 中继回退的必要性，不是 P2A 必须通过项。
- macOS、iOS、Android 不在当前阶段。

## 10. 后续路线

- **P2B（下一步）**：中继回退；中继端不可读取端到端业务数据；注册节点授权和防开放代理。
- 之后考虑多节点、自动虚拟 IP 分配、断线重连、设备白名单/权限、服务发布、LAN 网关、CLI 状态管理、GUI 和移动端。

## 11. 安全边界

- 不自行实现密码学原语；使用 Go 标准库 Ed25519/X.509/TLS 1.3 和 `quic-go`。
- rendezvous 只交换元数据，不转发业务数据；客户端固定服务端公钥，服务端验证客户端证书；控制消息有大小、频率、并发和超时限制。
- 打洞探测包有签名和接收方绑定；只接受配置的对端公钥。
- 当前无中继，因此端口受限 NAT 后双方无法直连时会失败；不会静默降级为明文中继。
- 只转发本机 TUN 发出的包，不做 NAT/转发到外部局域网。
- Wintun 是外部可选运行依赖；仓库不分发 DLL，不调用会删除共享驱动的 API；测试临时 DLL 和身份文件在验证后删除。
