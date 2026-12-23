# ltmesh 设计（P0/P1/P2A/P2B）

## 1. 目标

做一个独立实现的 P2P 组网：设备间优先直接建立加密链路，把原始 IP 包送入虚拟网卡，让上层应用像在同一局域网/虚拟网络中一样通信。P2B 在 P0/P1 的固定公钥直连、Linux/Windows TUN 和 P2A 的 rendezvous、UDP 打洞基础上增加：

```text
节点 A --(注册/查询)--> 自建 rendezvous 服务 <--(注册/查询)-- 节点 B
   |                                                          |
   +---- 同一 UDP socket 上的签名探测包 / UDP 打洞 -----------+
   |                                                          |
   +============ QUIC/TLS 1.3 固定公钥直连（ltmesh/0） =======+
   |
   |  直连失败（--punch-timeout）且配置 relay 时：
   |
   +---- 认证注册 --> 自建 relay 服务 <-- 认证注册 ---- 节点 B
                        |
                        +== 不透明 E2E 帧（ltmesh-relay/1）==+
```

默认仍然优先直连；relay 只在直连失败时使用，或在 `--force-relay` 测试模式下单独使用。relay 只转发端到端加密帧，无法读取 TUN 业务 IP 明文，也不是开放代理。本轮不实现多节点、账号、GUI、移动端、服务发布、LAN 网关。

## 2. 身份与信任

- 节点身份是 Ed25519 密钥对；公钥的 64 位小写十六进制作为节点 ID。
- 身份文件为 JSON，权限 0600；首次运行自动生成。
- TLS 证书使用同一 Ed25519 密钥自签，证书仅用于 TLS 握手中的密钥证明，不作为 X.509 公钥基础设施信任链。
- 数据面双方都预先配置对端公钥（`--peer-key`）。TLS 握手必须验证：
  - 对端证书公钥与配置的公钥字节完全相等；
  - 证书自签名有效且在有效期内；
  - TLS 1.3 CertificateVerify 证明对端持有私钥。
- rendezvous 服务端有独立 Ed25519 身份，客户端通过 `--server-key` 固定服务端公钥。
- relay 服务端有独立 Ed25519 身份，客户端通过 `--relay-key` 固定服务端公钥。两者可以使用同一个身份文件，但协议、ALPN 和端口独立。
- rendezvous 与 relay 服务端都要求客户端提供自签 Ed25519 证书，并验证证书自签名和有效期；节点公钥只从 TLS 连接状态取得，不信任请求中声称的节点 ID。TLS 1.3 握手同时证明客户端持有对应私钥。
- 每个数据面连接只接受一个配置的对端公钥；rendezvous 查询只按精确公钥返回元数据，不提供节点列表。
- relay 的 `session_open` 只接受目标节点公钥，不解析 IP:port；目标客户端仍会用 `--peer-key` 校验发起方，未授权发起方会被拒绝。

## 3. 传输

- 数据面使用 `quic-go`，ALPN 固定为 `ltmesh/0`。
- TLS 最小版本 1.3；使用自签 Ed25519 证书和 `VerifyPeerCertificate` 固定公钥。
- QUIC 使用 datagram 扩展承载完整 IP 包；IP 本身允许丢包，内层 TCP 自行重传。MTU 默认 1200。
- 连接建立后，客户端打开一个控制流发送 `LTMESH/0\n`；服务端校验后回复 `OK\n`，随后关闭控制流并进入数据面。P2A/P2B 未修改该字节格式。
- 控制握手读取和流打开/接受都受 context/显式 deadline 约束：默认 10 秒，调用方 context 的更早 deadline 优先。客户端 15 秒 dial 上限覆盖 TLS 和完整控制握手，不会落到 QUIC idle timeout。
- rendezvous 使用独立 ALPN `ltmesh-rendezvous/1`，与数据面 `ltmesh/0` 分离；rendezvous 连接不启用 QUIC datagram。
- relay 使用独立 ALPN `ltmesh-relay/1`，与数据面/rendezvous 分离；relay 连接不启用 QUIC datagram，E2E 帧通过 QUIC 双向流承载。
- KeepAlive 10s，MaxIdle 60s（数据面）；rendezvous/relay 连接 KeepAlive 20s，MaxIdle 90s。

## 4. TUN 数据面

### 4.1 通用行为

- 从 TUN 读取的每个 IP 包作为一条 QUIC datagram 发送；收到的 datagram 原样写入 TUN。
- Windows 和 Linux 都按 IPv4 `/32` 虚拟地址、对端 `/32` 路由配置，MTU 默认 1200；本阶段不支持 IPv6 地址配置。
- 关闭时停止转发、结束 QUIC/relay 会话并清理 TUN/路由。命令入口在 `main` 的 `run()` 中使用 defer，确保在 TUN 已创建后即使 rendezvous、relay、拨号、监听或接受连接失败也会关闭 TUN 并清理。

### 4.2 Linux

- 打开 `/dev/net/tun`，`IFF_TUN|IFF_NO_PI`，默认名 `ltmesh0`。
- 使用 `ip` 配置 MTU、本地 `/32` 地址、接口 up 和对端 `/32` 路由；关闭时删除对端路由并关闭 fd。P2B 未改动 Linux TUN 实现。

### 4.3 Windows（Wintun）

- `internal/wintun` 用 `syscall.NewLazyDLL`/`NewProc` 动态加载用户提供的 `wintun.dll`，只解析公开 API；仓库不分发 DLL。
- `internal/tun` 用 `WintunCreateAdapter` 创建本进程独占适配器，用 IP Helper API 配置 MTU、本地 `/32` 地址和对端 `/32` on-link 路由；关闭时结束 session、删除路由/地址、关闭适配器，不调用 `WintunDeleteDriver`。
- 创建适配器和修改 IP 配置需要管理员权限；`--print-key` 不需要。Windows 防火墙不由 ltmesh 修改。
- 许可证边界和 DLL 放置方式见 [`docs/WINTUN.md`](WINTUN.md)。

## 5. Rendezvous 服务

- 独立进程 `cmd/ltmesh-server`，可由用户自行部署；只交换地址/在线元数据，不转发业务 IP 数据。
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

NAT 打洞正确性的关键约束是：**向 rendezvous 暴露源地址的 UDP socket 必须与之后 peer 直连使用同一个本地 UDP 端口/端点**。P2B 的 relay 回退继续复用同一个 socket。

实现方式：

- `internal/p2p.Socket` 只绑定一个 `*net.UDPConn`（`--udp-listen`，默认 `0.0.0.0:0`）。
- 该 socket 外包一层 `demuxPacketConn`：以 `0x00` 开头的 ltmesh 探测包被截获并送入 probe 处理循环；其余数据包原样交给 `quic.Transport`。
- 同一个 `quic.Transport` 同时承载：
  - 到 rendezvous 服务的 QUIC 连接；
  - 到对端的 QUIC 直连（以及监听）；
  - 配置 relay 时的 relay QUIC 连接；
  - 探测包通过 `Transport.WriteTo` 在同一 socket 上发送。
- 因此 rendezvous 服务观察到的源地址就是这个 socket 的 NAT 映射；客户端注册的 `listen` 地址也是该 socket 的实际绑定地址。没有使用第二个 UDP socket 或伪造反射地址。
- 服务端区分 IPv4、IPv6 和 IPv4-mapped IPv6；P2A/P2B 以 IPv4 为主，IPv6 只作为候选地址，不承诺完整 IPv6 支持。
- 客户端若绑定 `0.0.0.0:port`，注册的 listen 地址是通配地址，不能直接拨号；服务端观察到的 observed 地址是主要候选。若需要额外通告局域网地址，用户可把 `--udp-listen` 设为具体本地 IP 和端口。

## 7. UDP 打洞与直连

- 候选地址：服务端 observed 地址优先；客户端 listen 地址在非通配时作为第二候选；IPv4 优先于 IPv6；去重后排序。收到对端有效探测包的源地址会作为 reflexive 候选加入。
- 探测包：固定 166 字节，magic 以 `0x00` 开头（与 QUIC 首字节可区分），包含版本、类型、发送方/接收方公钥、时间戳、nonce 和 Ed25519 签名；时间戳窗口 ±30 秒。只接受配置的对端公钥，只对有效请求回复，避免开放反射。
- 双方都在共享 socket 上周期性发送探测包，并监听对端探测包；未知/畸形包不会 panic，未知非探测包交给 QUIC 处理。
- 确定性发起方：比较双方 Ed25519 公钥字节，较小的一方发起 QUIC dial，较大的一方等待 accept。双方都创建监听，但只有发起方拨号；响应方接受第一条有效链路后关闭监听，后续重复连接被拒绝。
- 发起方按候选顺序拨号，失败后重试并吸收 reflexive 候选；默认打洞总超时 20 秒、单次 dial 3 秒、控制握手 10 秒、探测间隔 250 毫秒、初始打洞延迟 200 毫秒。
- 成功后复用现有 `tunnel` 的 QUIC/TLS 固定公钥认证和控制握手，继续用 QUIC datagram 承载 IP 包。
- 失败时返回 `direct connection failed`（包装底层原因），关闭监听、探测 goroutine、共享 socket、rendezvous 连接和 TUN；配置 relay 时由上层继续尝试 relay。

## 8. Relay 服务

- 独立进程 `cmd/ltmesh-relay`，使用 `internal/relay`；默认 UDP 7779，ALPN `ltmesh-relay/1`，TLS 1.3 双向认证。
- 客户端使用自己的自签 Ed25519 证书；服务端从 TLS 连接状态取得节点公钥。服务端不信任控制消息中自称的节点 ID。
- 注册：
  - 客户端发送 `register`；服务端记录节点公钥、连接和过期时间。
  - 注册 TTL 默认 90 秒，客户端每 30 秒刷新；连接断开、注册过期或同一公钥的新连接注册会清理/替换旧注册。
  - 注册上限默认 4096；并发连接上限默认 1024。
- 会话：
  - 发起方发送 `session_open`，携带目标节点公钥和随机 16 字节会话 ID；服务端只在目标公钥已注册时向目标连接发送 `session_request`，绝不按任意 IP:port 转发。
  - 目标客户端用 `--peer-key` 校验发起方公钥；不匹配则 `session_reject`。目标接受后，服务端回复 `session_opened`。
  - 双方各开一条数据流，写入 `LTM1` + 16 字节会话 ID；服务端配对双方的流并逐帧转发。
  - 会话建立超时默认 10 秒；空闲超时默认 2 分钟；单会话转发的载荷字节预算默认 64 MiB；最大会话数默认 1024。
  - 目标未注册、目标拒绝、目标不可达、目标超时、会话 ID 重复、会话表满、发起方未注册、目标等于自身等情况都有明确错误码并关闭会话。
- 帧：
  - 4 字节大端帧体长度 + 帧体：版本(1)、类型(1，握手/数据)、会话 ID(16)、序列号(8，大端)、载荷长度(4，大端)、载荷。
  - 单帧最大 8192 字节；载荷是 E2E 握手消息或 AEAD 密文，relay 不解析。
  - 服务端按方向严格校验序列号，拒绝重复/乱序/畸形帧。
- 资源限制：
  - 每连接控制令牌桶默认 10 请求/秒、突发 20；控制消息上限 4096 字节。
  - 每节点数据令牌桶默认 2000 帧/秒（突发 4000）和 4 MiB/s（突发 8 MiB）。
  - 每方向队列默认 32 帧；队列满、速率超限、字节预算超限、帧过大、控制消息过大都会关闭会话或返回错误。
  - 单连接最多 32 条入站流；不启用 QUIC datagram；流/连接接收窗口有上限。
- 日志与隐私：
  - 服务端只记录节点公钥、会话 ID、注册/打开/关闭原因等元数据；不记录载荷、私钥、E2E 会话密钥或 TUN 明文。
  - 代码不调用 E2E 解密；`Config.OnFrame` 只是测试/诊断钩子，生产命令不设置它，且其文档明确禁止记录/保留载荷。
- 清理：
  - 节点断开：删除注册、关闭其参与的会话、关闭数据流。
  - 注册过期/替换：删除注册并关闭相关会话。
  - 会话超时/目标拒绝/服务端关闭：关闭流、清理会话表并通知双方。
  - `ltmesh-relay` 退出时关闭监听、连接、会话和后台 goroutine。

## 9. 端到端加密与回退流程

### 9.1 E2E 会话

- 每个 relay 会话生成随机 16 字节会话 ID；双方通过 relay 控制协议获知。
- E2E 握手为 3 条 relay 握手帧：
  1. 发起方 `Hello`：临时 X25519 公钥、身份公钥、会话 ID、签名等。
  2. 响应方 `Reply`：临时 X25519 公钥、身份公钥、会话 ID、key confirmation、签名等。
  3. 发起方 `Confirm`：key confirmation。
- Ed25519 签名绑定双方身份和会话 ID；签名域分离字符串包括 `ltmesh-e2e-hello-v1`、`ltmesh-e2e-reply-v1`、`ltmesh-e2e-reply-confirm-v1`、`ltmesh-e2e-confirm-v1`。
- 共享密钥由 X25519 结果经 HKDF-SHA256 派生；双向使用独立 key 和 nonce 前缀；confirm key 也独立派生。
- 数据帧使用 AES-256-GCM；AAD 绑定帧头和会话 ID；nonce 为 4 字节前缀 + 8 字节序列号；每方向严格递增序列。
- 重复、乱序、篡改、错误身份、错误会话 ID、错误签名、错误 confirm 或错误 AEAD tag 都会使会话失败并关闭，不会降级为明文或继续转发。
- 单条明文上限 4096 字节；TUN MTU 1200，因此正常 IP 包在限制内。

### 9.2 客户端回退

- 未配置 `--relay`：保持 P2A 行为；直连失败返回 `direct connection failed`，不会静默降级。
- 配置 `--relay` 且未加 `--force-relay`：必须同时配置 `--rendezvous`、`--server-key`、`--relay`、`--relay-key`。先走 P2A rendezvous/打洞/直连；直连在 `--punch-timeout` 内失败后，关闭 rendezvous 连接，使用同一个共享 UDP socket 连接 relay、注册并建立会话。
- 直连成功：不连接 relay，因此 relay 不会出现该节点的注册/会话。
- `--force-relay`：纯 relay 测试模式，跳过 rendezvous/直连；必须配置 `--relay`、`--relay-key`、`--peer-key` 和 TUN 参数；不能与 `--direct`、`--listen`、`--connect` 同时使用。若同时传入 rendezvous 参数，会被忽略。
- relay 模式双方按公钥字典序确定发起方；发起方重试 `session_open` 直到对端注册或 `--relay-wait` 超时；响应方等待 `session_request`。
- relay 连接固定服务端公钥；TLS 固定公钥失败、relay 不可达、未注册目标等待超时、目标拒绝、E2E 握手失败都会返回明确错误并清理 TUN/共享 socket/relay 会话。
- 客户端日志只输出节点公钥、relay 地址、会话 ID、发起方/响应方角色、错误原因等元数据；不输出私钥、E2E 会话密钥、TUN 明文或 relay 载荷。

## 10. 生命周期与清理

- 手工模式：服务端先创建 TUN，再监听 QUIC；客户端先创建 TUN，再拨号。控制握手完成后进入转发。
- rendezvous 模式：先创建 TUN，再绑定共享 UDP socket，连接 rendezvous、注册、等待/查询对端、打洞并建立直连。直连成功后关闭 rendezvous 连接（服务端删除注册），共享 socket 保持到进程退出。
- relay 回退模式：直连失败后关闭 rendezvous 连接，复用共享 socket 连接 relay；注册、建立会话、E2E 握手、进入转发。直连成功时不创建 relay 连接。
- `--force-relay`：创建 TUN、绑定共享 socket、连接 relay、注册、建立会话、E2E 握手、进入转发；不连接 rendezvous，也不创建直连监听。
- 所有失败路径通过 defer 清理：TUN → 共享 UDP socket → rendezvous 连接 → relay 连接 → 数据面链路；Windows 清理顺序为结束 Wintun session、删除对端 `/32` 路由、删除虚拟 `/32` 地址、关闭适配器。
- relay 会话关闭时关闭数据流、清理会话表并通知双方；relay 服务端退出时关闭连接/会话/监听。
- 不自动重连，不保留持久路由或适配器；测试结束后清理临时身份、日志、netns、NAT 规则、进程和 DLL 副本。

## 11. 平台与验证

- **Linux**：P0/P1 TUN 与手工直连保持兼容；P2A 在 Linux netns 中验证单侧 NAT 的 rendezvous + 打洞 + 双向 ping + 1172 字节 payload；P2B 在 Linux netns 中验证双侧 NAT 直连失败后的 relay 回退、`--force-relay`、直连成功不使用 relay、relay 关闭清理，均通过双向 ping 和 1172 字节 payload。
- **Windows 10/11 amd64**：P1 Wintun TUN 保持；P2B 的 e2e/relay/p2p/rendezvous/tunnel/identity/tun/wintun 单元测试在 Windows 上通过；Windows `ltmesh-relay` 可在非管理员会话启动。真实 Windows↔Linux 的 TUN 联调（直连或 relay）需要管理员权限，当前开发会话未执行。
- **双侧 NAT**：Linux MASQUERADE 是端口受限 NAT；P2A 诊断脚本预期失败，P2B relay 回退脚本通过。
- macOS、iOS、Android 不在当前阶段。

## 12. 后续路线

- 之后考虑多节点、自动虚拟 IP 分配、断线重连、设备白名单/权限、服务发布、LAN 网关、CLI 状态管理、GUI 和移动端。
- relay 仍只做单会话转发；不做通用代理、跨节点路由、账号体系或服务发布。

## 13. 安全边界

- 不自行实现密码学原语；使用 Go 标准库 Ed25519/X.509/TLS 1.3、X25519、HKDF-SHA256、AES-256-GCM 和 `quic-go`。
- rendezvous 只交换元数据，不转发业务数据；客户端固定服务端公钥，服务端验证客户端证书；控制消息有大小、频率、并发和超时限制。
- relay 只按已注册节点公钥路由，不接受任意目标地址；目标客户端用 `--peer-key` 拒绝未授权发起方；relay 只看到 E2E 握手消息和 AEAD 密文，不持有会话密钥。
- relay 有连接/注册/会话/帧/队列/速率/字节预算上限；不记录载荷；不提供开放代理接口。
- 打洞探测包有签名和接收方绑定；只接受配置的对端公钥。
- 当前无中继之外的静默降级；relay 失败会返回错误，不会降级为明文。
- 只转发本机 TUN 发出的包，不做 NAT/转发到外部局域网。
- Wintun 是外部可选运行依赖；仓库不分发 DLL，不调用会删除共享驱动的 API；测试临时 DLL 和身份文件在验证后删除。
