# ltmesh P0/P1/P2A/P2B/P3A/P3B/P3C/P3D/P3D.1/P3E 线协议

P3D 不修改 P0/P1/P2A/P2B/P3A 的数据面/控制面线格式，也不修改 P3B IPAM/租约/成员同步字段；ALPN 仍为 `ltmesh/0`，TLS 1.3 双向认证、控制握手 `LTMESH/0` / `OK`、QUIC datagram 原始 IPv4 载荷、rendezvous 协议、relay 控制协议、relay 帧和 E2E 记录层均保持不变。P3B 新增独立控制服务协议（ALPN `ltmesh-control/1`）和自动模式语义：节点认证后获取虚拟 IP 租约与已授权成员列表，再以同步结果启动 mesh。P3C 在同一控制服务协议版本内增加服务登记/发现消息（`publish_services`/`sync_services`），并在节点配置和共享 mesh 层增加服务定义与数据面 ACL；ACL 不改变线格式，只过滤进入 TUN 的 peer IPv4 包。P3D 在同一控制协议版本内增加 LAN 路由登记/发现消息（`publish_routes`/`sync_routes`）、节点配置 `lan_interface`/`lan_routes`/peer `lan_routes`，以及最长前缀路由和网关 ACL；不改变 peer/relay/E2E 线格式。P3D.1 在不改变协议版本和字段的前提下把 LAN 路由 active 状态绑定到网关当前控制连接：只有当前连接最新 `publish_routes` 的路由才会被 `sync_routes` 返回；持久化状态只保存最近发布 metadata，不代表当前授权；新增错误码 `stale_connection`。P3E 不改变节点数据面、rendezvous、relay、控制面或配置字段，只新增仅监听 loopback 的本地管理 HTTP API/静态 UI；管理 API 不属于节点组网线协议，不接收/转发 TUN 数据，也不替代控制面/relay/ACL。P3A 增加了多 peer 语义：一个节点一个 TUN、多个 peer `/32`、共享 UDP socket/QUIC transport、一个多 peer 直连 listener、一个 rendezvous 连接和一个支持多会话的 relay 连接。P2A 新增独立 rendezvous 控制协议和 UDP 打洞探测包；P2B 新增独立 relay 控制协议、relay 帧和端到端加密记录层。

## 1. 数据面传输

- UDP + QUIC（`quic-go`），ALPN：`ltmesh/0`
- TLS 1.3，双向认证
- 双方各持有 Ed25519 身份；客户端和服务端都在 TLS 握手中发送证书
- 证书由身份私钥自签；握手完成后用 `VerifyPeerCertificate` 校验证书公钥与预先配置的 64 位十六进制节点公钥一致
- 控制流握手：客户端发送 `LTMESH/0\n`，服务端回复 `OK\n`，然后关闭控制流并进入数据面
- 控制握手读取、流打开/接受受 context/显式 deadline 约束；默认 10 秒，context 更早的 deadline 优先。客户端 15 秒 dial 上限覆盖 TLS 和完整控制握手

## 2. 数据单元

QUIC datagram 的载荷就是一个完整的 IPv4 数据包（原始 IP 头开始，不含任何自定义包头）。本阶段按 IPv4 TUN 使用。

- TUN `IFF_NO_PI`（Linux）/ Wintun layer 3 模式（Windows）读到的就是 IP 包
- 每个 TUN 读包对应一条 QUIC datagram
- 单包不超过 TUN MTU（默认 1200 字节）
- 不对 IP 包做额外加密：QUIC datagram 已在 TLS 1.3 连接内加密
- 不保证 datagram 必达、不重排；由内层 IP/TCP 处理

relay 路径不使用 QUIC datagram 承载 TUN 包；它使用 QUIC 双向流承载 E2E 帧。E2E 帧的明文仍是完整 IPv4 包，密文由 AES-256-GCM 保护。

## 3. 连接流程

### 3.1 手工直连（P0/P1 兼容）

1. 节点加载/生成 Ed25519 身份。
2. 服务端打开 TUN、配置本地 IP 和对端 `/32` 路由，在配置地址监听 QUIC。
3. 客户端打开 TUN、配置本地 IP 和对端 `/32` 路由，主动连接服务端地址。
4. 双方使用 TLS 1.3 验证对方证书公钥。
5. 客户端打开一个控制流并发送 `LTMESH/0\n`；服务端校验后回复 `OK\n`，然后双方都关闭该控制流。只有双方都通过 TLS 固定密钥校验且控制握手完成，才进入数据面。
6. 启动 TUN→QUIC 与 QUIC→TUN 两个转发循环。
7. 进程退出/连接关闭时停止转发并关闭 TUN。

### 3.2 rendezvous + 打洞直连（P2A）

1. 节点加载身份、打开 TUN，并绑定一个共享 UDP socket（`--udp-listen`）。
2. 节点用该 socket 上的 QUIC 连接 rendezvous 服务，固定 `--server-key`，提交 `register`。
3. 服务端从 TLS 客户端证书取得节点公钥，记录名称、listen 地址和观察到的源 UDP 地址，返回注册结果。
4. 节点按 `--peer-key` 提交 `query`，获得对端 observed/listen 元数据。
5. 双方在同一个 UDP socket 上发送签名探测包，并监听对端探测包；收到有效探测包的源地址可作为 reflexive 候选。
6. 按公钥字典序确定发起方；发起方对候选地址发起 QUIC/TLS 固定公钥连接，响应方监听并接受第一条有效链路。
7. 控制握手 `LTMESH/0` / `OK` 完成后进入数据面；共享 UDP socket 保持打开，rendezvous 连接可关闭。
8. 打洞/直连超时或失败时返回 `direct connection failed`，关闭监听、socket、rendezvous 连接和 TUN。未配置 relay 时行为与 P2A 相同；配置 relay 时由上层继续 relay 回退。

### 3.3 relay 回退（P2B）

1. 节点已完成 P2A 的 rendezvous/打洞/直连尝试，但 `p2p.Direct` 返回 `ErrDirectConnectionFailed`（或底层超时）。
2. 若配置了 `--relay`/`--relay-key`，关闭 rendezvous 连接，复用同一个共享 UDP socket 上的 QUIC transport 连接 relay。
3. 双方各自向 relay 发送 `register`；relay 从 TLS 客户端证书取得节点公钥并记录注册。
4. 按双方 Ed25519 公钥字典序确定发起方。发起方发送 `session_open`（目标公钥 + 随机 16 字节会话 ID）；响应方等待 `session_request`。
5. relay 向目标连接发送 `session_request`；目标客户端校验发起方公钥等于自己的 `--peer-key`，接受后回复 `session_accept`；relay 回复发起方 `session_opened`。
6. 双方各打开一条 QUIC 双向流，发送 `LTM1` + 16 字节会话 ID；relay 配对两条流并转发后续帧。
7. 双方在 relay 数据流上进行 E2E 握手（Hello/Reply/Confirm）；握手完成后才允许 TUN 数据帧。
8. relay 只转发不透明帧；E2E 会话失败、序列错误、重放、认证失败或超时都会关闭会话。

`--force-relay` 直接执行第 2 步之后的 relay 流程，跳过 rendezvous/打洞/直连。未配置 relay 时，第 8 步失败后返回错误，不建立中继。

### 3.4 多 peer 配置模式（P3A）

1. 节点加载身份和 `--config` JSON；配置在打开 TUN 之前完成校验。
2. 创建一个 TUN，配置一个本地 `/32` 虚拟 IP 和每个 peer 的 `/32` host route。
3. 创建一个共享 UDP socket / QUIC transport；按配置 peer 集合建立允许列表。
4. 如果配置了 rendezvous，节点只注册一次；各 peer 独立查询自己的对端元数据。
5. 创建一个多 peer 直连 listener（如存在可直连 peer）；TLS 认证后按客户端公钥映射到配置 peer。
6. 如果配置了 relay 且存在 relay peer，节点只建立一条 relay 连接并只注册一次。
7. 每个 peer 独立执行“查询 rendezvous → 尝试直连/打洞 → 直连失败且允许时回退 relay → 链路握手（直连 TLS/控制握手或 relay E2E）→ 转发”；peer 之间不共享链路、候选表、发送队列或会话。
8. 从 TUN 读到的 IPv4 包按目的地址精确查找 peer；命中进入该 peer 的发送队列，未命中丢弃并计数，不广播、不跨 peer。
9. 一个 peer 断开、失败或发送阻塞只影响该 peer；其他 peer 继续。进程退出时清理所有 peer 链路、共享资源、TUN 和本进程创建的每 peer 路由。

### 3.5 控制面自动模式（P3B/P3C/P3D）

1. 节点加载 `--config` JSON；静态模式要求 `virtual_ip` + `peers`，自动模式要求 `control` + `control_key` + `network` 且 `peers` 必须为空；两者互斥，校验在连接控制服务/打开 TUN 之前完成。静态和自动模式都可配置 `services`（P3C）及网关 `lan_interface`/`lan_routes`（P3D）。
2. 自动模式使用独立 QUIC 连接连接控制服务，固定 `control_key`，提供节点自签 Ed25519 客户端证书；服务端从 TLS 连接状态取得节点公钥。
3. 节点发送 `acquire`（带 `network` 和可选 `preferred_virtual_ip`）；服务端认证成员后返回租约（虚拟 IP、TTL、到期时间）和当前已授权且持有有效租约的完整成员列表（包括请求节点）。
4. 客户端校验响应：版本/类型、network、本地公钥、租约 IP 合法、TTL/到期时间、成员公钥/名称/IP 唯一合法、成员数量上限、自己存在且 IP 与租约一致。然后排除自己、构造静态 peer 配置并再次执行 P3A 配置校验（包括 `services.allowed_peers` 必须属于同步 peer）；全部通过后才打开 TUN、共享 UDP socket/rendezvous/relay/peer 链路。
5. 自动模式在打开 TUN 前发送 `publish_services` 提交本地完整服务列表（空列表也提交），随后尽力执行 `sync_services` 获取服务发现；发现失败只记录日志。P3D 在 TUN 前同样发送 `publish_routes` 提交网关 LAN 路由（空列表清理旧登记），然后执行 `sync_routes`（失败为启动失败）并通过 `ApplyRoutes` 合并授权路由、再次校验；启动时为同时启动的网关提供最多 2 秒的授权路由发现重试窗口。静态模式不调用控制服务，直接使用本地 `services`/`lan_routes` 和 peer `lan_routes` 构建 ACL/路由。
6. 自动模式启动后，客户端按 `min(TTL/3, 30s)`（最低 100ms）发送 `renew`，扩展租约并刷新成员列表；每次响应都重复第 4 步的成员/IP 校验，并检查 virtual IP 未改变。每次成功续租后尽力刷新 `sync_services`，发现失败不影响续租；同时执行 `sync_routes`，路由发现失败或路由集合变化会使节点失败并清理。
7. 控制连接关闭、续租失败、租约过期/被移除、路由集合变化、响应非法或 virtual IP 变化时，客户端取消 mesh、关闭 TUN/路由/shared socket/所有 peer 链路并返回错误；不做自动重连。成员列表变化只记录“重启后生效”，不动态重建 peer 链路；路由变化需重启后按新集合启动。
8. 控制模式网络只有本地一个成员时，同步结果为 0 个 peer；节点可创建仅含本地虚拟 IP 的 TUN 并等待续租/成员变化，不建立 peer 链路。
9. 数据面 ACL（P3C）和 LAN 网关 ACL/转发（P3D，见第 13.10 节）在共享 mesh 层按本地服务和 peer 配置强制执行；控制面服务/路由发现不是数据面授权，控制服务不可用/发现失败时本地 ACL/网关策略仍生效。

## 4. Rendezvous 控制协议

### 4.1 传输与认证

- QUIC，ALPN：`ltmesh-rendezvous/1`（与数据面 `ltmesh/0` 不同）
- TLS 1.3；服务端证书由服务端 Ed25519 身份自签，客户端通过 `--server-key` 固定服务端公钥
- 客户端必须提供自签 Ed25519 证书；服务端验证证书为有效自签 Ed25519 证书，并依赖 TLS 1.3 握手证明客户端持有私钥
- 节点公钥只从 TLS 连接状态取得；请求中不包含可信的节点 ID
- 不启用 QUIC datagram；服务端不转发业务 IP 数据

### 4.2 消息封装

每条控制消息在一条双向 QUIC 流上传输：

```text
4 字节大端无符号长度 N | N 字节 UTF-8 JSON
```

- 一条流只承载一个请求和一个响应，之后关闭流
- `N` 必须为 1..4096；`N=0` 或 JSON 畸形返回 `bad_request`，`N>4096` 返回 `message_too_large`
- 协议版本为 `1`；版本不匹配返回 `bad_version`

### 4.3 请求

```json
{"version":1,"type":"register","name":"node-a","listen":"0.0.0.0:39068"}
```

```json
{"version":1,"type":"query","peer_key":"<64 位小写十六进制 Ed25519 公钥>"}
```

- `register`：`name` 为 1..64 个 Unicode 字符，不能包含控制字符；`listen` 必须是 `IP:port` 形式的 IP 字面量，端口 1..65535，允许 `0.0.0.0`/`::` 通配地址，拒绝组播、广播和 IPv6 zone
- `query`：`peer_key` 必须是 64 位小写十六进制 Ed25519 公钥；查询前当前连接必须先注册

### 4.4 响应

```json
{
  "version": 1,
  "type": "registered",
  "authenticated": true,
  "ok": true,
  "node": {
    "public_key": "<64 位小写十六进制>",
    "name": "node-a",
    "listen": "0.0.0.0:39068",
    "listen_family": "ipv4",
    "observed": "203.0.113.20:39068",
    "observed_family": "ipv4"
  }
}
```

```json
{
  "version": 1,
  "type": "peer",
  "authenticated": true,
  "ok": true,
  "peer": {
    "public_key": "<64 位小写十六进制>",
    "name": "node-b",
    "listen": "0.0.0.0:34729",
    "listen_family": "ipv4",
    "observed": "203.0.113.1:34729",
    "observed_family": "ipv4"
  }
}
```

```json
{
  "version": 1,
  "type": "error",
  "authenticated": true,
  "ok": false,
  "error_code": "peer_not_found",
  "error": "peer is not registered"
}
```

- `authenticated` 只有在 TLS 客户端证书验证通过后才为 `true`；TLS 认证失败时连接不会进入控制协议
- `type` 为 `registered`、`peer` 或 `error`
- `listen`/`observed` 返回规范化后的 `IP:port`；`*_family` 为 `ipv4`、`ipv6` 或 `ipv4-mapped-ipv6`
- `observed` 是服务端从 QUIC 连接源地址观察到的地址；`listen` 是客户端声明的直接 UDP 绑定地址

### 4.5 错误码

| error_code | 含义 |
|---|---|
| `bad_version` | 协议版本不是 1 |
| `bad_request` | 请求类型未知、JSON 畸形或字段无效 |
| `invalid_public_key` | `peer_key` 不是 64 位小写十六进制 Ed25519 公钥 |
| `invalid_address` | listen/observed 地址无效 |
| `invalid_name` | 节点名称无效 |
| `not_registered` | 查询连接尚未注册或注册已过期 |
| `peer_not_found` | 对端公钥未注册或注册已过期 |
| `rate_limited` | 超过每连接请求频率 |
| `too_many_connections` | 服务端并发连接达到上限 |
| `too_many_registrations` | 服务端在线注册达到上限 |
| `message_too_large` | 消息长度超过 4096 字节 |
| `internal_error` | 服务端内部错误 |

### 4.6 状态与限制

- 注册 TTL 默认 90 秒；客户端每 30 秒刷新。连接断开时服务端删除该连接的注册。
- 同一公钥的新连接注册会替换旧注册，旧连接被关闭。
- 多 peer 节点只注册一次，使用同一个 rendezvous 连接按不同 peer 公钥并发查询；不会为每个 peer 重复注册导致旧连接被替换。
- 每连接令牌桶默认 10 请求/秒、突发 20；最大并发连接 1024；最大在线注册 4096；单连接最多 8 条入站流；单请求读写超时 5 秒。
- 服务端只返回精确公钥查询结果，不提供节点枚举；不转发业务数据。

## 5. UDP 打洞探测包

探测包与 QUIC 数据包共用同一个 UDP socket，但格式独立：

```text
偏移  长度  字段
0     12    magic = 00 4c 54 4d 45 53 48 50 52 4f 42 45（0x00 + "LTMESHPROBE"）
12    1     version = 1
13    1     type：1=request，2=response
14    32    sender Ed25519 公钥
46    32    recipient Ed25519 公钥
78    8     timestamp：Unix 秒，int64 大端
86    16    nonce
102   64    Ed25519 signature
```

- 总长度固定 166 字节
- 签名输入：域分隔字符串 `ltmesh-p2p-probe-v1` 后接偏移 0..101 的完整头部
- 接收方必须验证：magic、版本、类型、`sender` 在配置 peer 允许集合内、`recipient == 本地公钥`、时间戳在 ±30 秒内、Ed25519 签名有效
- 多 peer socket 使用 `PeerProbeEvents()` 返回 `{peer_key, source_addr}`；单 peer 兼容接口 `ProbeEvents()` 仍返回来源地址。一个 peer 的探测事件只进入该 peer 的候选表。
- 只对通过验证的 request 向实际来源地址回复 response；response 的 recipient 是该请求的 sender；不回复未知/无效包
- 首字节 `0x00` 不是合法 QUIC 长/短包头；共享 socket 的解复用器按 magic 截获探测包，其余数据包交给 QUIC
- 畸形探测包被丢弃，不 panic；未知非探测包由 QUIC 处理

## 6. 候选地址、发起方与超时

- 每个 peer 有独立候选表：observed 地址优先，其次 listen 地址；IPv4 优先于 IPv6；去重；通配 listen 地址跳过；收到该 peer 有效探测包的源地址作为 reflexive 候选加入
- 发起方：对每个 peer 分别比较双方 Ed25519 公钥字节，较小的一方发起该 peer 的 QUIC dial，较大的一方等待该 peer 的 inbound link
- 多 peer 节点只创建一个共享 listener；响应方按 TLS 认证后的 peer 公钥接收该 peer 的 inbound link；重复 link、非响应方 link、未知 peer 和 force-relay peer 的 inbound link 会被关闭
- 单 peer 模式保留 `p2p.Direct` 的“双方各自监听、响应方接受后关闭监听”行为；多 peer 模式使用 `p2p.PeerDirect` 和共享 listener，不创建每 peer listener
- 默认：打洞总超时 20 秒（`--punch-timeout`），单次 dial 5 秒，控制握手 10 秒，探测间隔 250 毫秒，初始打洞延迟 200 毫秒，候选重试间隔 500 毫秒
- 等待对端注册默认 30 秒（`--rendezvous-wait`）；每个 peer 独立等待和超时
- 单个 peer 失败返回该 peer 的 `direct connection failed`，不取消其他 peer；未配置 relay 时不静默降级，配置 relay 时该 peer 继续 relay 回退

## 7. Relay 控制协议

### 7.1 传输与认证

- QUIC，ALPN：`ltmesh-relay/1`（与数据面 `ltmesh/0`、rendezvous `ltmesh-rendezvous/1` 不同）
- TLS 1.3；服务端证书由 relay Ed25519 身份自签，客户端通过 `--relay-key` 固定服务端公钥
- 客户端必须提供自签 Ed25519 证书；服务端验证证书为有效自签 Ed25519 证书，并从 TLS 连接状态取得节点公钥
- 节点公钥只从 TLS 连接状态取得；控制请求中不包含可信的节点 ID
- 不启用 QUIC datagram；控制消息和 E2E 帧都通过双向 QUIC 流承载
- 控制消息是长度前缀 JSON，格式与 rendezvous 相同：4 字节大端长度 + JSON，`N` 为 1..4096，版本 1

### 7.2 消息类型

| type | 方向 | 含义 |
|---|---|---|
| `register` | 客户端 → relay | 注册当前 TLS 节点 |
| `registered` | relay → 客户端 | 注册成功，返回 `public_key` |
| `session_open` | 客户端 → relay | 发起会话，携带 `peer_key`、`session_id` |
| `session_opened` | relay → 客户端 | 目标已接受，返回 `peer_key`、`session_id` |
| `session_request` | relay → 目标客户端 | 请求目标接受会话，携带发起方 `peer_key`、`session_id` |
| `session_accept` | 目标客户端 → relay | 接受会话 |
| `session_reject` | 目标客户端 → relay | 拒绝会话 |
| `session_close` | 客户端 → relay | 主动关闭会话 |
| `session_closed` | relay → 客户端 | 会话已关闭，携带错误码/原因 |
| `error` | relay → 客户端 | 请求失败，携带错误码/原因 |

控制消息字段：

```json
{
  "version": 1,
  "type": "session_open",
  "peer_key": "<64 位小写十六进制 Ed25519 公钥>",
  "session_id": "<32 位小写十六进制>"
}
```

```json
{
  "version": 1,
  "type": "session_request",
  "authenticated": true,
  "peer_key": "<发起方公钥>",
  "session_id": "<32 位小写十六进制>"
}
```

```json
{
  "version": 1,
  "type": "session_accept",
  "authenticated": true,
  "ok": true,
  "session_id": "<32 位小写十六进制>"
}
```

```json
{
  "version": 1,
  "type": "error",
  "authenticated": true,
  "ok": false,
  "error_code": "peer_not_registered",
  "error": "target is not registered"
}
```

- 服务端响应中的 `authenticated` 只在 TLS 客户端证书验证通过后为 `true`
- `peer_key` 必须是 64 位小写十六进制 Ed25519 公钥；`session_id` 必须是 32 位小写十六进制（16 字节）
- 目标客户端必须校验 `session_request` 中的 `peer_key` 等于自己的 `--peer-key`；不匹配时回复 `session_reject`

### 7.3 错误码

| error_code | 含义 |
|---|---|
| `bad_version` | 协议版本不是 1 |
| `bad_request` | 请求类型未知、字段无效或目标为自身 |
| `not_registered` | 发起方尚未注册或注册已过期 |
| `peer_not_registered` | 目标公钥未注册或注册已过期 |
| `invalid_public_key` | `peer_key` 无效 |
| `invalid_session_id` | `session_id` 无效 |
| `session_exists` | 会话 ID 已存在 |
| `session_rejected` | 目标拒绝会话 |
| `session_timeout` | 目标接受/数据流建立超时 |
| `session_not_found` | 会话不存在 |
| `rate_limited` | 超过控制/数据速率或字节预算 |
| `too_many_connections` | relay 并发连接达到上限 |
| `too_many_registrations` | relay 在线注册达到上限 |
| `too_many_sessions` | relay 会话达到上限 |
| `message_too_large` | 控制消息超过 4096 字节 |
| `frame_too_large` | relay 帧超过 8192 字节 |
| `queue_full` | 转发队列满 |
| `peer_unreachable` | 对端连接/数据流不可用 |
| `session_closed` | 会话已关闭 |
| `internal_error` | 服务端内部错误 |

### 7.4 注册、会话与限制

- 注册 TTL 默认 90 秒，客户端每 30 秒刷新；连接断开、注册过期或同一公钥的新连接注册会清理/替换旧注册。
- 同一公钥的新连接注册会关闭旧连接。
- 多 peer 节点只建立一条 relay 连接并只注册一次；同一连接上可为不同 peer 建立多个并发会话。客户端会话按 session ID 独立映射；关闭一个会话不影响其他会话。
- 只有已注册节点能发起 `session_open`；目标必须已注册；目标为自身会被拒绝。
- relay 只按目标节点公钥路由，不接受任意 `IP:port`；目标客户端还会用自己的 peer 允许集合（单 peer 模式下为 `--peer-key`）校验发起方。
- 同一连接上的多个控制流并发处理，避免一个 peer 的 `session_open` 等待阻塞同一节点的其他会话；每个会话的数据流仍按 session ID 配对。
- 默认限制：最大并发连接 1024；最大在线注册 4096；最大会话 1024；单连接最多 256 条入站流；控制消息 4096 字节；relay 帧 8192 字节；每方向队列 32 帧；每连接控制令牌桶 10 请求/秒（突发 20）；每节点数据 2000 帧/秒（突发 4000）和 4 MiB/s（突发 8 MiB）；会话建立超时 10 秒；会话空闲超时 2 分钟；单会话载荷字节预算 64 MiB。
- 目标未注册、目标拒绝、目标超时、目标不可达、会话 ID 重复、会话表满、发起方未注册、目标为自身等情况都会关闭会话并返回错误。
- 服务端只记录节点公钥、会话 ID、注册/会话打开/关闭原因等元数据；不记录载荷、私钥、E2E 会话密钥或 TUN 明文。

## 8. Relay 数据流与帧

### 8.1 数据流

每个会话双方各打开一条双向 QUIC 流，流开头为：

```text
4 字节 magic "LTM1" | 16 字节 session_id
```

- relay 在连接上先读取流的前 4 字节：`LTM1` 表示数据流，其余按控制流处理
- 数据流的 session_id 必须对应一个存在的会话；发送方必须是该会话的发起方或目标
- relay 配对双方的流；同一端重复打开数据流、非会话参与者、未知会话都会被关闭
- 数据流中的后续内容是一个个 relay 帧；relay 不解析载荷

### 8.2 Relay 帧

```text
4 字节大端帧体长度 | 帧体
帧体：
  1 字节 version（1）
  1 字节 type（1=handshake，2=data）
  16 字节 session_id
  8 字节 sequence（大端）
  4 字节 payload 长度（大端）
  payload（E2E 握手消息或 AEAD 密文）
```

- 帧体长度 = 30 + payload 长度；最大帧体 8192 字节
- 序列号按方向从 0 开始严格递增；relay 校验重复/乱序/跳跃并关闭会话
- relay 按方向校验队列、帧速率、字节速率、会话字节预算和会话空闲时间
- 载荷是 E2E 握手消息或 E2E 数据帧；relay 只做长度/类型/序列/资源校验和转发，不调用 E2E 解密
- E2E 握手帧的 `type=1`；E2E 数据帧的 `type=2`；两者都使用同一个 relay 帧序列空间

## 9. 端到端加密（E2E）

### 9.1 握手

E2E 握手总超时默认 20 秒（受上层 context 更早 deadline 约束）。

E2E 会话 ID 与 relay 会话 ID 相同（16 字节）。握手为 3 条 relay 握手帧：

```text
Hello（发起方 → 响应方，210 字节）
  version(1) | type=1(1) | session_id(16) | initiator_pub(32) | responder_pub(32)
  | initiator_ephemeral(32) | initiator_nonce(32) | signature(64)

Reply（响应方 → 发起方，242 字节）
  version(1) | type=2(1) | session_id(16) | initiator_pub(32) | responder_pub(32)
  | responder_ephemeral(32) | responder_nonce(32) | signature(64) | confirm(32)

Confirm（发起方 → 响应方，50 字节）
  version(1) | type=3(1) | session_id(16) | confirm(32)
```

- 临时密钥：每会话独立生成 X25519 密钥对；Hello/Reply 中的 `ephemeral` 是 32 字节 X25519 公钥
- 身份绑定：Hello/Reply 同时携带双方 Ed25519 公钥；接收方必须校验这些公钥与本地身份和该会话 peer 公钥一致（单 peer 模式为 `--peer-key`，多 peer 模式为配置的 peer `public_key`）
- 签名：
  - Hello 签名输入：`ltmesh-e2e-hello-v1` + Hello 前 146 字节
  - Reply 签名输入：`ltmesh-e2e-reply-v1` + 完整 Hello + Reply 前 146 字节
  - Reply confirm：`ltmesh-e2e-reply-confirm-v1` + 完整 Hello + Reply 前 210 字节，使用 responder 的 confirm key 做 HMAC-SHA256
  - Confirm：`ltmesh-e2e-confirm-v1` + 完整 Hello + 完整 Reply，使用 initiator 的 confirm key 做 HMAC-SHA256
- 密钥派生：X25519 共享密钥经 HKDF-SHA256 派生；salt = `session_id || initiator_nonce || responder_nonce`；info 为 `ltmesh-e2e-v1 i2r key`、`ltmesh-e2e-v1 r2i key`、`ltmesh-e2e-v1 i2r nonce`、`ltmesh-e2e-v1 r2i nonce`、`ltmesh-e2e-v1 i2r confirm`、`ltmesh-e2e-v1 r2i confirm`；key 为 32 字节，nonce 前缀为 4 字节，confirm key 为 32 字节
- 双方各自校验 Hello/Reply 的版本、类型、会话 ID、身份公钥、临时公钥、签名和 confirm；任何失败都使会话失败
- 握手完成前不得发送 E2E 数据帧；握手失败不会降级为明文

### 9.2 数据帧

```text
version(1) | type=4(1) | sequence(8，大端) | ciphertext_length(4，大端) | ciphertext
```

- `ciphertext_length` 包含 16 字节 AES-GCM tag；明文上限 4096 字节，因此密文长度上限 4112 字节
- nonce = 4 字节方向前缀 + 8 字节序列号（共 12 字节）
- AAD = 14 字节数据帧头 + 16 字节 session_id
- AES-256-GCM 加密；每方向独立 key 和 nonce 前缀
- 序列号必须与接收方期望值严格相等；重复、乱序、跳跃、篡改、错误 AAD/tag 都会使会话失败
- 数据帧的 relay 帧 `type=2`；E2E 帧内部的 `type=4`；两者不是同一个字段

### 9.3 失败处理

- E2E 握手消息长度、版本、类型、会话 ID、身份、临时公钥、签名、confirm 任一校验失败：会话失败
- E2E 数据帧长度、版本、类型、序列、密文长度、AEAD 认证任一失败：会话失败
- 失败后关闭 relay 会话和数据流；不继续转发，不降级为明文
- relay 不持有 X25519 私钥、会话 key、nonce 前缀或 confirm key；只看到公钥、签名、nonce 和密文

## 10. 客户端回退与参数

- 未配置 `--relay`：保持 P2A 行为；直连失败返回 `direct connection failed`。
- 配置 `--relay`（未加 `--force-relay`）：必须同时配置 `--rendezvous`、`--server-key`、`--relay`、`--relay-key`；先尝试 P2A 直连，失败后自动 relay。
- 直连成功：不连接 relay，relay 日志中不应出现该节点会话。
- `--force-relay`：纯 relay 测试模式，跳过 rendezvous/直连；必须配置 `--relay`、`--relay-key`、`--peer-key` 和 TUN 参数；不能与 `--direct`、`--listen`、`--connect` 同时使用。
- 多 peer 配置模式：每个 peer 独立执行直连和 relay 回退。节点级 `relay`/`relay_key` 提供 relay 能力；peer 级 `relay` 可覆盖该 peer 是否允许 relay；peer 级 `force_relay` 跳过该 peer 直连；节点级 `force_relay` 强制所有 peer 跳过直连。没有 rendezvous 时，peer 必须允许 relay，否则配置错误。
- 多 peer 模式所有 peer 复用同一个共享 UDP socket 和同一条 relay 连接；每个 peer 有独立 session ID、E2E 状态和关闭句柄；一个 peer 的 relay 失败不影响其他 peer 的直连或其他 relay 会话。
- relay 模式双方按公钥字典序确定发起方；发起方重试 `session_open` 直到目标注册或 `--relay-wait` 超时；响应方等待 `session_request`。
- `--relay`/`--force-relay` 复用 rendezvous 的共享 UDP socket；relay 连接固定 `--relay-key`。
- 客户端日志只输出节点公钥、relay 地址、会话 ID、角色和错误原因；不输出私钥、E2E 会话密钥、TUN 明文或 relay 载荷。

## 11. 兼容性与限制

- 不提供 `--rendezvous` 且不提供 `--relay`/`--force-relay` 时，原有 `--listen`/`--connect` 手工直连和 `LTMESH/0` / `OK` 握手保持兼容
- `--direct` 可显式强制手工模式；`--listen`/`--connect` 不能与 `--rendezvous`、`--relay` 或 `--force-relay` 同时使用
- 单 peer 模式仍只接受一个预设对端和一组 `/32` 虚拟 IPv4 地址；静态 `--config` 多 peer 模式接受 1..64 个 peer，每个 peer 一个 `/32` 虚拟 IPv4 地址；自动同步结果可得到 0..64 个 peer（0 表示当前网络只有本地成员）
- 多 peer 节点只使用一个 TUN、一个本地虚拟 IP、一个共享 UDP socket/QUIC transport、一个多 peer listener、一个 rendezvous 连接和一个支持多会话的 relay 连接
- 控制模式使用独立控制 QUIC 连接；单个 `ltmeshd` 进程只加入一个控制面网络，服务端可管理最多 64 个隔离网络；静态 peers/自动同步互斥；成员列表变化在重启后生效，控制面不强拆已建立链路
- 自动模式失败（未授权、池耗尽、租约过期、成员移除、续租失败、连接断开、响应非法）在打开 TUN 前/运行中清理 TUN、路由、socket 和链路；不做自动重连
- relay 客户端支持同一节点连接上的多个并发会话，按 peer 公钥和 session ID 映射；服务端同一连接的控制流并发处理；不做跨节点路由或通用代理
- Windows 侧 TUN 的创建需要管理员权限；`--print-key`、`ltmesh-server`、`ltmesh-relay`、`ltmesh-control` 不需要；Windows 防火墙不由本程序修改
- relay 有注册/会话/帧/队列/速率/字节预算限制；未配置 relay 时，端口受限 NAT 后的双方仍会直连失败
- 当前仍无账号/激活、自动断线重连、远程管理/云托管、移动端、服务代理/用户态 TCP 栈、默认出口/WAN 代理、公网 NAT、跨节点路由；relay 不是通用 VPN 服务，控制服务也不转发数据。P3C 已提供服务发布/发现和数据面 ACL，P3D 已提供 LAN 网关/子网路由（Windows 网关未实现），P3E 已提供 loopback 本地管理 API/UI。

## 12. 多 peer 配置模式（P3A）

### 12.1 JSON 结构

```json
{
  "name": "node-a",
  "virtual_ip": "10.200.0.1",
  "tun": "ltmesh0",
  "mtu": 1200,
  "udp_listen": "0.0.0.0:0",
  "rendezvous": "203.0.113.10:7778",
  "server_key": "<64 位小写十六进制>",
  "relay": "203.0.113.10:7779",
  "relay_key": "<64 位小写十六进制>",
  "rendezvous_wait": "30s",
  "punch_timeout": "20s",
  "relay_wait": "30s",
  "force_relay": false,
  "peers": [
    {
      "name": "node-b",
      "public_key": "<64 位小写十六进制>",
      "virtual_ip": "10.200.0.2",
      "relay": true,
      "force_relay": false
    }
  ],
  "services": [
    {
      "name": "web",
      "protocol": "tcp",
      "port": 8080,
      "allowed_peers": ["<B 公钥>"]
    },
    {
      "name": "dns-lab",
      "protocol": "udp",
      "port": 5353,
      "allowed_peers": ["<B 公钥>"]
    }
  ],
  "lan_interface": "lan0",
  "lan_routes": [
    {
      "name": "office-lan",
      "cidr": "192.168.2.0/24",
      "allowed_peers": ["<B 公钥>"],
      "masquerade": true
    }
  ]
}
```

- 节点级字段：`name`、`virtual_ip`、`tun`、`mtu`、`udp_listen`、`rendezvous`/`server_key`、`relay`/`relay_key`、`rendezvous_wait`、`punch_timeout`、`relay_wait`、`force_relay`、`lan_interface`。
- peer 字段：`name`、`public_key`、`virtual_ip`、可选 `relay`（布尔覆盖）、`force_relay` 和静态客户端本地 `lan_routes`（该 gateway peer 后面允许安装的 LAN CIDR 数组）。
- `services` 字段（可选，P3C）：每项 `name`、`protocol`（`tcp`/`udp`）、`port`（1..65535）、`allowed_peers`（显式 peer 公钥数组，默认空）。服务属于当前节点；服务名称和 `protocol+port` 在节点内唯一（`tcp` 与 `udp` 同端口可共存）；最多 16 项，`allowed_peers` 最多 64 项、不能重复、不能包含本地公钥，静态模式必须属于本地 `peers`，自动模式在同步 peer 列表后校验。
- `lan_interface`/`lan_routes` 字段（可选，P3D，网关）：`lan_interface` 是真实本机接口名；`lan_routes` 每项 `name`、`cidr`（IPv4 `/1`..`/32`，禁止默认/保留范围）、`allowed_peers`（显式 peer 公钥数组，默认空）、`masquerade`（布尔）。最多 16 条/节点、每路由 64 个 allowed peer、每网络 256 条；同一网关重复 CIDR 拒绝、嵌套 CIDR 允许；不同网关重叠 CIDR 在控制面/静态 peer 路由校验中拒绝；CIDR 不能包含本地/peer 虚拟 IP 或 control/rendezvous/relay 端点地址。
- 时长接受 Go duration 字符串（如 `"30s"`）或整数秒；省略/0 使用默认值（rendezvous_wait 30s、punch_timeout 20s、relay_wait 30s）。
- 默认：tun=`ltmesh0`、mtu=1200、udp_listen=`0.0.0.0:0`。
- `rendezvous`/`server_key` 必须成对；`relay`/`relay_key` 必须成对。`force_relay`、peer `relay: true` 或 peer `force_relay: true` 需要节点级 relay；没有 rendezvous 时 peer 必须允许 relay。
- peer 公钥不能等于本地公钥、不能重复；peer 虚拟 IP 不能等于本地、不能重复；虚拟 IP 必须是合法 IPv4，拒绝回环、组播、广播、未指定；peer 名称唯一；peer 数量 1..64；MTU 68..4096。
- 未知 JSON 字段、尾随 JSON、非法 key/IP/地址/时长/MTU、重复项和非法 relay/force 组合都会在 TUN 打开前失败。

### 12.2 多 peer 数据面语义

- 节点只创建一个 TUN；本地虚拟 IP 一个；每个 peer 一个 `/32` host route（Linux）或非持久 IP Helper 路由（Windows）；客户端可为 gateway peer 安装授权 LAN CIDR 前缀路由（Linux `ip route replace <cidr> dev <tun>`；Windows IP Helper 前缀路由），不安装 `0.0.0.0/0`。
- 从 TUN 读到的 IPv4 包按目的 IPv4 在 `{peer /32, authorized LAN CIDR}` 路由表中按最长前缀匹配；命中进入对应 gateway/peer 的独立发送队列；无匹配丢弃并计数，不广播、不跨 peer 发送，不默认发往任一 peer。
- 每个 peer 收到的包在写入 TUN 前经过共享 ACL（P3C）：源/目标虚拟 IP 检查、ICMPv4 Echo、已发布服务端口和 peer 授权检查、分片/其他协议默认拒绝、有界 TCP/UDP 返回状态；未授权包不写入 TUN，不广播、不跨 peer 转发。
- 每个 peer 收到的包写入同一个 TUN；TUN 写路径使用有界队列；每个 peer 的发送队列、probe 事件、候选表、链路、统计和清理独立。
- 一个 peer 断开、失败、超时或发送阻塞只影响该 peer；其他 peer 继续。
- 进程退出时关闭所有 peer 链路、relay 多会话、rendezvous、共享 socket、多 peer listener、LAN 网关规则和 TUN，并删除本进程创建的每 peer `/32` 路由和 LAN 前缀路由。

### 12.3 共享资源与映射

- 一个 UDP socket / QUIC transport：rendezvous、直连/多 peer listener 和 relay 共用。
- 一个 rendezvous 连接：节点只注册一次；各 peer 独立查询；不会为每个 peer 重复注册替换旧连接。
- 一个 relay 连接：节点只注册一次；同一连接可承载多个 peer 会话；每个会话有独立 session ID、E2E 密钥/序列和关闭句柄。
- 一个多 peer 直连 listener：TLS 认证后按客户端公钥映射到配置 peer；未配置公钥、重复 link、非响应方 link、force-relay peer 的 inbound link 会被关闭。
- 每个 peer 有独立 inbound direct/relay channel、probe channel、发送队列和统计；慢 peer 不会阻塞其他 peer。

### 12.4 兼容性

- 单 peer `--listen`/`--connect`、`--rendezvous`、`--relay`/`--force-relay` 的线格式和行为保持不变。
- `--config` 与单 peer flag 互斥；`--print-key` 优先且不需要 TUN/读取配置；`--wintun-dll` 仍通过 CLI 提供。
- 本节描述静态多 peer 模式（`virtual_ip` 与 `peers` 必填）。自动虚拟 IP/成员同步模式使用 `control`/`control_key`/`network`，`peers` 必须省略，`virtual_ip` 可省略或作为 preferred 兼容写法；完整协议见第 13 节。
- 多 peer 模式不做账号、服务代理/用户态 TCP 栈、默认出口/WAN 代理、公网 NAT、原生 GUI、远程管理、移动端、断线重连或跨节点路由；Windows 不做 LAN 网关 IPv4 forwarding/NAT。

## 13. 控制服务协议（P3B/P3C/P3D）

### 13.1 传输与认证

- 独立 UDP 端口（默认 7780），QUIC，ALPN `ltmesh-control/1`（与 `ltmesh/0`、`ltmesh-rendezvous/1`、`ltmesh-relay/1` 不同）。
- 服务端使用自己的 Ed25519 身份（`--identity`）自签 TLS 1.3 证书；客户端通过配置 `control_key` 固定服务端公钥。
- 客户端必须提供自签 Ed25519 客户端证书；服务端验证证书自签名和有效期，并从 TLS 连接状态取得节点公钥。控制消息中的 `public_key` 是服务端回显的认证结果，客户端不得用请求中的自报 ID 代替 TLS 身份。
- 不启用 QUIC datagram；控制请求/响应和状态都通过 QUIC 双向流承载。控制服务不转发 TUN、relay、E2E 或 LAN 数据。
- 客户端控制连接与 mesh 的共享 UDP socket/rendezvous/relay 连接分离；控制面失败不能复用旧 IP 或空 IP 打开 TUN。
- 控制连接 QUIC handshake idle timeout 默认 20 秒，idle timeout 30 秒；客户端请求总超时 15 秒。服务端控制请求流读写 deadline 各 10 秒。

### 13.2 消息封装

- 控制消息为 4 字节大端长度 + JSON 文档；版本字段固定为 1。
- 请求最大 128 KiB；响应最大 256 KiB；单连接最多 32 条入站流；每个请求流在 10 秒读写 deadline 内完成。超长消息最多排空 2 倍上限的有界负载后回 `invalid_message`，不执行状态修改。
- JSON 字段按用途出现；未知请求类型和畸形/超长消息不执行状态修改。

请求字段：

```text
version(1) | type("acquire"|"renew"|"sync"|"publish_services"|"sync_services"|"publish_routes"|"sync_routes")
| network(string) | preferred_virtual_ip(string，仅 acquire 可选)
| owner_public_key(string，仅发布请求可选；为空或等于 TLS 身份)
| lan_interface(string，仅 publish_routes；空列表时忽略)
| services[]（仅 publish_services；完整替换列表）
| routes[]（仅 publish_routes；完整替换列表）
```

成功响应字段：

```text
version=1 | type | ok=true | network | public_key
| virtual_ip（acquire/renew）| lease_ttl_seconds（acquire/renew）
| lease_expires_at（Unix 秒，acquire/renew）| members[]
| services[]（仅 sync_services 的发现视图）
| routes[]（仅 sync_routes 的发现视图）
```

错误响应字段：

```text
version=1 | type | ok=false | error_code | error
```

成员项：

```text
public_key(64 位小写十六进制) | name | virtual_ip
```

服务项：

```text
owner_public_key(64 位小写十六进制；publish 请求可空且服务端忽略/校验，
  sync_services 响应为 owner)
| name | protocol("tcp"|"udp") | port(1..65535)
| allowed_peers[]（仅 publish 请求/状态；sync_services 响应省略）
```

路由项：

```text
owner_public_key(64 位小写十六进制；publish 请求可空/校验，
  sync_routes 响应为 owner)
| name | cidr(IPv4 /1../32，规范化为网络地址)
| allowed_peers[]（仅 publish 请求/状态；sync_routes 响应省略）
| masquerade(布尔；状态/发现可含)
```

- `acquire`：`preferred_virtual_ip` 仅作新分配请求；已有有效租约时保持原 IP。响应包含请求节点自己的租约和当前所有已授权且持有有效租约的成员（包含请求节点）。
- `renew`：只对已有有效租约（未过期且成员仍授权）延长 TTL；租约不存在/过期返回 `lease_expired`，成员不属于网络返回 `unauthorized_member`；成功响应包含新的到期时间和成员列表。
- `sync`：要求认证成员；返回当前已授权且持有有效租约的成员列表，不延长租约。租约已过期但仍为成员时，`sync` 不返回该成员自己（如无有效租约），但不会授予新 IP。
- `publish_services`：要求认证成员；owner 由 TLS 身份决定，提交列表整体替换该 owner 的全部服务，空列表撤销全部；`owner_public_key` 非空且不等于认证身份返回 `forbidden`。服务名/`protocol+port` 重复、非法 protocol/port、allowed peer 不在网络成员或为 owner、超过每节点/每网络上限时返回错误且不修改旧列表。
- `sync_services`：要求认证成员；返回调用者拥有的服务和 `allowed_peers` 包含调用者的服务；响应只包含 owner/name/protocol/port，不包含 `allowed_peers`。未授权成员不能调用；未获授权的 peer 不会收到该服务项。
- `publish_routes`：要求认证成员且必须是该 owner 当前最新控制连接；owner 由 TLS 身份决定，提交列表绑定当前连接、整体替换该 owner 的 active LAN 路由；空列表撤销全部并清理持久化 metadata，`owner_public_key` 不匹配返回 `forbidden`。`lan_interface` 必须是 1..15 字符、非回环的合法接口名；`cidr` 必须是 IPv4 `/1`..`/32` 且禁止默认/保留范围；`allowed_peers` 只能包含网络成员且不能含 owner。同一 owner 重复 CIDR、与另一网关 active 路由/控制网络 CIDR 重叠、超限返回错误且不修改旧列表；同一 owner 嵌套 CIDR 允许；已断开/非 active 网关的持久化旧路由不参与冲突或计数。旧连接再次发布返回 `stale_connection`。
- `sync_routes`：要求认证成员；只返回当前 active（网关当前最新连接已发布且连接仍有效）且调用者可见的路由；响应包含 owner/name/cidr/masquerade，不包含 `allowed_peers` 或 `lan_interface`。网关断开、控制服务重启、重连尚未重新发布时，该网关旧路由不返回；未授权成员不能调用；未获授权 peer 不会收到该路由。
- 服务端不信任请求中的任何自称节点标识；成员资格完全由 TLS 公钥和网络配置决定，owner 完全由 TLS 公钥决定，请求只能通过 `preferred_virtual_ip` 提出新分配偏好，不能要求任意虚拟 IP、修改其他节点服务或路由。

### 13.3 错误码

| error_code | 含义 |
|---|---|
| `invalid_message` | 消息长度/JSON/字段格式非法 |
| `unsupported_version` | 请求版本不是 1 |
| `unknown_request` | 未支持的 type |
| `network_not_found` | 请求的 network 不存在 |
| `unauthorized_member` | 已认证公钥不是该网络显式成员（或成员已被移除） |
| `invalid_preferred_ip` | 请求的 preferred IP 格式非法 |
| `lease_expired` | `renew` 找不到当前有效租约 |
| `pool_exhausted` | 网络地址池没有可分配地址 |
| `forbidden` | 发布请求的 `owner_public_key` 与 TLS 认证身份不一致 |
| `invalid_service` | 服务名/protocol/port/重复项/格式非法 |
| `too_many_services` | 超过每节点 16 个或每网络 256 个服务上限 |
| `invalid_route` | 路由名/CIDR/接口/重复项/格式/保留地址非法 |
| `too_many_routes` | 超过每网关 16 条或每网络 256 条 LAN 路由上限 |
| `route_conflict` | CIDR 与同网关已有路由重复、与其他 gateway 当前 active 路由/控制网络 CIDR 重叠或包含保留范围 |
| `stale_connection` | `publish_routes` 来自已被该 owner 新控制连接取代的旧连接 |
| `unauthorized_peer` | `allowed_peers` 包含非网络成员或 owner 自身 |
| `internal_error` | 服务端内部/持久化错误；不泄漏详细信息 |

### 13.4 网络、地址池与租约语义

- 服务端配置文件 `control.json`：`lease_ttl_seconds`（默认 300，1..86400）和 `networks[]`。每个网络包含唯一的 `id`（ASCII 字母数字/`._-`，最多 64）、`name`、IPv4 `cidr`（`/8`../`30`）、`pool_start`/`pool_end`、`reserved[]`、显式 `members[]`。
- 地址池必须在 CIDR 内、排除网络地址/广播地址/保留地址，地址数量不超过 65536；保留地址数不超过 1024；每网络成员不超过 64（含请求节点）；服务端网络数不超过 64。成员名称/公钥唯一；网络 ID 唯一。同一公钥可以出现在多个网络配置中，各自使用独立地址池和租约；单个 `ltmeshd` 进程只选择一个 network。
- 状态文件（默认 `control-state.json`，`--state` 指定）保存版本、网络、每个成员公钥的 `{name, virtual_ip, expires_at}`、每个 owner 公钥的服务列表 `{name, protocol, port, allowed_peers}`，以及每个 gateway 的 `{lan_interface, routes[{name, cidr, allowed_peers, masquerade}]}`。gateway 路由是最近发布 metadata，不包含 active/current 标记；active 授权只在内存并绑定当前控制连接。状态文件只包含公钥/租约/IP/服务/路由元数据，不包含私钥、E2E 密钥或明文流量；原子写入、临时文件同目录、0600 权限（平台支持时）。
- 启动/重载时按当前配置对状态做对账：仅保留仍授权、未过期、属于当前地址池且未保留/未冲突的租约；其余撤销；对仍授权但无有效租约的成员按地址池顺序预分配一个 IP（同样带 TTL）。预分配保证第一个启动的节点即可同步到全部成员；地址池不够时未分配的成员在 `acquire` 时得到 `pool_exhausted`。
- `acquire` 在成员互斥锁下分配/续租：有有效租约则原 IP 续租；否则优先使用合法、空闲、未保留的 `preferred_virtual_ip`，否则选择最小可用地址；无地址返回 `pool_exhausted`。`renew` 必须找到有效租约，否则返回 `lease_expired`。过期租约由清理循环和请求路径回收；服务器重启后由状态文件恢复有效租约。
- 节点退出时停止续租、不主动释放租约；租约在 TTL 到期后回收。因此租约有效期内客户端重启可重新获得同一 IP，过期/移除后 IP 可被重新分配。
- 成员移除（配置重载或服务重启）：删除其租约并释放 IP；其后续 `acquire`/`renew`/`sync` 返回 `unauthorized_member`，成员列表和状态文件都不再包含该公钥。成员移除同时从其他服务/路由的 `allowed_peers` 中过滤该公钥；服务/路由 owner 被移除时其全部服务/路由从状态和发现中删除。
- 服务/路由 owner 控制连接断开/重启不会自动删除持久化元数据；服务 owner 重启后启动时重新发布完整列表（空列表也会提交），覆盖旧服务。路由 owner 断开后其 active 路由立即不再返回，持久化 metadata 保留；重连后在新连接重新 `publish_routes` 前该网关不可见，旧连接发布返回 `stale_connection`，新连接发布覆盖旧列表。控制服务重启加载状态后 active 为空，旧持久化路由不会返回，直到网关重新连接并发布；已撤销服务/路由/授权不会从旧状态中恢复。
- 成员移除的最低链路策略：控制服务不主动发送断链命令，不强制拆除已建立的 peer/relay 链路；被移除节点在续租或控制连接断开时自行清理 TUN/链路，运行中的其他节点在重启/应用新 peer 列表前可能保留旧成员条目。需要立即隔离时将移除成员节点停止并重启相关 peer 节点。新进程或重启后的节点因控制面拒绝而无法获得 IP/TUN 或新 peer 授权。

### 13.5 客户端自动配置与续租

自动模式 `--config` 字段：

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
  "relay_key": "<RELAY_PUBLIC_KEY>",
  "services": [
    {
      "name": "web",
      "protocol": "tcp",
      "port": 8080,
      "allowed_peers": ["<SYNCED_PEER_PUBLIC_KEY>"]
    }
  ],
  "lan_interface": "lan0",
  "lan_routes": [
    {
      "name": "office",
      "cidr": "192.168.2.0/24",
      "allowed_peers": ["<SYNCED_PEER_PUBLIC_KEY>"],
      "masquerade": true
    }
  ]
}
```

- 自动模式要求 `control`、`control_key`、`network` 成组；`peers` 必须省略；`virtual_ip` 可省略，若提供则作为 preferred 兼容写法，不能与 `preferred_virtual_ip` 同时设置；必须有 rendezvous 或 relay（控制模式本身不提供直连/relay 数据通道）。
- 自动模式与静态模式互斥；静态模式仍要求 `virtual_ip` 和 `peers`，不能带 control 字段或 `preferred_virtual_ip`。`--config` 与单 peer CLI 互斥的规则保持不变；`--print-key` 仍不需要控制服务/TUN。
- `services` 在两种模式都支持：静态模式校验 `allowed_peers` 均属于本地 `peers`；自动模式先做基本格式/重复/服务数量校验，控制面同步出成员并转换为有效 peer 配置后再校验 allowed peer 成员关系。任一校验失败都在打开 TUN 前失败。
- `lan_routes`（网关）在两种模式都支持：`lan_interface` 与 `lan_routes` 同时出现/省略；静态模式校验 allowed peer 成员关系；自动模式先做格式/范围/重叠校验，控制面同步后再次校验；Linux 网关在 TUN 前验证真实接口/路由/工具，Windows 网关在 TUN 前明确失败。客户端静态模式可在 `peers[i].lan_routes` 声明授权 LAN CIDR；自动模式由 `SyncRoutes` 填充。
- 客户端先 `acquire` 再做完整响应/成员列表校验，并转成有效静态 peer 配置后重新校验，之后才打开 TUN。校验包括：成员公钥/名称/IP 唯一、IP 合法、成员数/peer 数上限、自己出现在成员列表且 virtual IP 与租约一致、不包含本地 IP 为 peer、节点级 relay/force 规则、服务字段和 allowed peer 成员关系。
- 自动模式在打开 TUN 前调用 `publish_services` 提交本地完整服务列表（空列表也提交，以清除旧登记），随后尽力调用 `sync_services` 获取服务发现；发现失败只记录日志，不阻止 TUN/ACL 启动。P3D 同样在 TUN 前调用 `publish_routes` 提交网关 LAN 路由（空列表清理旧登记），随后调用 `sync_routes`（仅当前 active 路由；发现失败为启动失败），通过 `ApplyRoutes` 合并授权路由并再次校验；启动时为同时启动的网关提供最多 2 秒的授权路由发现重试窗口，仍无 active 路由则继续，不会安装持久化旧路由。静态模式不调用控制服务。
- 客户端按 `min(lease_ttl/3, 30s)`（最低 100ms）发送 `renew`；每次响应重新校验。每次成功续租后尽力调用 `sync_services` 刷新服务发现，发现失败不使续租失败；同时调用 `sync_routes`，发现失败或路由集合变化（新增/删除/修改）终止 control loop 并清理节点，要求重启应用新路由集合。`virtual_ip` 改变、`lease_expired`、`unauthorized_member`、控制连接关闭或请求失败都会终止 control loop、取消 mesh、清理 TUN/路由/shared socket/所有 peer 链路并返回错误；不自动重连。服务发现变化只记录元数据变化，不动态修改本地 ACL 或服务发布。
- 自动模式 peer 列表在进程启动时应用；运行中成员列表变化只记录重启提示；已存在 peer 链路只由数据面状态机维护。控制模式网络只有本地成员时允许 0 个 peer 的本地 TUN，不启动共享 UDP socket/peer listener。
- 一个 `ltmeshd` 进程只加入一个 network；服务端多网络之间通过 `network` 字段、成员表、地址池、服务表和路由表隔离，不提供跨网络路由。

### 13.6 上限与安全边界

- 限制：控制网络数 64；每网络成员数 64；地址池大小 65536；保留地址 1024；每节点服务数 16；每服务 allowed_peers 64；每网络服务数 256；每网关 LAN 路由数 16；每路由 allowed_peers 64；每网络当前 active LAN 路由数 256（持久化最近发布 metadata 不参与 active 限额/冲突校验）；请求 128 KiB；响应 256 KiB；单控制连接入站流 32 条；状态文件读取/写入路径限制与严格 JSON 校验。
- 控制服务只做成员授权、IPAM、peer 同步、服务/路由元数据登记和发现；不转发 TUN/relay/服务/LAN 流量，不是开放代理，不接受未授权节点请求；控制日志不记录私钥、会话密钥或载荷。服务/路由发现不返回 allowed_peers（路由也不返回 lan_interface），且未授权成员不能查询；发现元数据不授予数据面访问能力。
- 控制响应中的成员是唯一授权 peer 来源；静态/自动配置互斥并由 P3A 再次验证，自动模式不会因为控制面可达而信任任意公钥。服务 ACL 始终由节点本地配置构造，不能由控制面响应绕过。

### 13.7 服务登记与发现（P3C）

- 服务属于当前节点，owner 由 TLS 身份决定；控制请求中的 `owner_public_key` 只能为空或等于认证身份，否则 `forbidden`，因此节点不能提交/修改/删除其他节点服务。
- `publish_services` 是完整替换：提交列表成为该 owner 的全部服务，旧列表全部移除；空列表撤销全部。`normalize` 校验服务名/`protocol+port` 唯一、protocol 仅 `tcp`/`udp`、端口 1..65535、allowed peer 属于当前网络且不为 owner、重复/超限拒绝；一次非法提交不改变旧列表。
- 控制服务持久化 `network -> owner -> services[]`，字段为 `name/protocol/port/allowed_peers`；状态文件使用原子替换、0600 权限，不包含私钥、会话密钥或流量。
- 服务状态在控制服务重启后从状态文件加载并按当前网络成员过滤；owner 被移除时其服务删除；allowed peer 被移除时从其他服务中过滤并持久化。owner 控制连接断开/重启不会自动删除持久化元数据；owner 重启后启动时必须重新发布完整列表覆盖旧列表，空列表也会清理。
- `sync_services` 仅返回 owner 或 `allowed_peers` 包含调用者的服务，响应仅含 `owner_public_key/name/protocol/port`，不返回 `allowed_peers`；未授权成员不能调用，未获授权的 peer 不会收到该服务元数据。发现是只读元数据，不提供访问能力；数据面 ACL 是最终强制点。

### 13.8 数据面服务 ACL（P3C）

- 位置：共享 `internal/mesh` 层，Linux/Windows 相同；服务定义来自本节点配置，不依赖控制服务。服务必须由本机真实监听在 `virtual_ip:port` 或 `0.0.0.0:port`；ltmesh 不做 localhost 透明代理、端口映射或服务转发。
- 入站（peer -> owner TUN）：
  - 源 IPv4 必须等于该 peer 的已配置虚拟 IP，目标 IPv4 必须等于本节点虚拟 IP，否则丢弃。
  - IPv4 分片、畸形包、非 ICMPv4 Echo Request/Reply 的 ICMP、其他协议默认丢弃；ICMP Echo Request（8）/Echo Reply（0）允许，保持 ping 连通性。
  - TCP 新连接必须是 SYN 且不带 ACK；目标 `protocol+port` 必须是已发布服务且 peer 在 `allowed_peers` 中，否则丢弃（未发布端口/未授权 peer/未授权服务）。通过后创建有界入站状态；后续 TCP 包必须有状态且仍通过当前服务/peer 授权检查，非 SYN 无状态丢弃。
  - UDP 每个数据报都检查目标服务端口和 peer 授权；未发布/未授权 UDP 丢弃。UDP 授权不依赖入站状态缓存。
  - 未发布端口即使操作系统有监听也丢弃；ACL 不查询操作系统监听表。未授权包不写入 TUN、不广播、不转发给其他 peer。
- 出站（owner TUN -> peer）观测：TUN 包发往已配置 peer 并成功进入发送队列后，TCP SYN（不带 ACK）或 UDP 数据报登记出站返回状态；之后 peer 返回的 TCP/UDP 包按 `(proto, localPort, peerIP, peerPort)` 匹配并允许进入本地临时端口。非本机主动连接的返回包不能仅凭目标端口放行。
- 状态表：最多 4096 项；TCP 超时 2 分钟，UDP 超时 30 秒；每 10 秒机会式清理过期项，表满时先清理过期项；表满时新 TCP 状态/返回状态或出站状态创建失败按 fail closed 丢弃。状态表有互斥锁，支持并发/race，无无限增长。
- 撤销：节点重启/配置重载后 ACL 按新服务/peer 配置重建，撤销的 peer/服务不能建立新连接；运行中已建立 TCP 连接的后续包仍检查当前服务/peer 授权，不能绕过。控制服务不可用/发现失败不影响本地 ACL；静态模式 ACL 独立生效。
- 日志：只记录 peer 名称、丢弃原因、协议、源/目标端口和计数；前 5 次和每 1000 次限速输出，不记录私钥、会话密钥、载荷或明文应用数据。

### 13.9 LAN 路由登记、发现与 active 语义（P3D/P3D.1）

- 网关通过 `publish_routes` 提交完整 LAN 路由列表和 `lan_interface`；owner 完全由 TLS 身份决定，`owner_public_key` 非空且不匹配返回 `forbidden`。提交列表绑定调用者当前最新的控制连接；空列表撤销该 owner 全部路由并清理持久化 metadata；非法/超限/冲突提交不修改旧列表。
- 服务端校验：`lan_interface` 1..15 字符、非回环；`cidr` 为 IPv4 `/1`..`/32`、规范化为网络地址、禁止 `0.0.0.0/0` 和回环/链路本地/组播/CGNAT/文档/保留范围；`allowed_peers` 只能包含当前网络成员、不能含 owner、不能重复；同一网关重复 CIDR 拒绝、嵌套 CIDR 允许；不同网关 active 路由之间及与控制网络 CIDR 重叠拒绝；每网关 16 条/每网络 active 256 条。
- 状态持久化 `network -> gateway owner -> {lan_interface, routes[{name,cidr,allowed_peers,masquerade}]}`；不保存 active/connection 标记。重启/重载按当前成员过滤 allowed peers、删除被移除 owner、丢弃非法/网络 CIDR 冲突路由；原子写入、0600、不含私钥/会话密钥/流量。owner 控制连接断开/重启不自动删除持久化 metadata；断开后 active 立即失效，重连后必须在新连接重新发布完整列表（空列表也提交）才重新可见。控制服务重启时 active 为空，旧持久化路由不会由 `sync_routes` 返回。
- 当前 active 发布绑定到网关当前连接：每个 owner 记录最新连接代次；新连接认证后旧连接上的路由立即不可见，旧连接再发布返回 `stale_connection`；新连接发布覆盖旧列表。旧连接在新连接发布后断开不能清除新连接的 active 发布；只有绑定该连接的 active 发布会在其连接断开/控制服务关闭时失效。持久化旧 metadata 不参与其他网关的 active 重叠校验/限额，也不能被当作授权返回。
- `sync_routes` 调用者必须是网络成员；只返回当前 active 且 owner 或 `allowed_peers` 包含调用者的路由，响应只含 owner/name/cidr/masquerade，不含 allowed_peers 或 lan_interface；未授权 peer 不会收到该路由元数据。网关断开/重连未发布/控制服务重启后未重新发布时，调用者不会收到旧路由。发现不授予数据面访问权；数据面 ACL/网关转发是最终强制点。

### 13.10 LAN 网关 ACL、客户端路由与转发（P3D）

- 客户端路由：自动模式从 `sync_routes` 返回的当前 active 授权路由中排除本地 owner，按 owner 匹配 peer 并合并到 peer `lan_routes`，重新校验后安装为 TUN 前缀路由；启动时只安装当前 active 路由，持久化旧路由不会被当作授权。静态模式使用 peer 本地 `lan_routes`。路由表包含 peer `/32` 与授权 LAN CIDR，按最长前缀匹配；无匹配丢弃，不广播、不默认发送到某个 peer；`0.0.0.0/0` 在配置/控制面/TUN 路由层均被拒绝，不覆盖系统默认路由。路由由进程记录，退出/失败只删自己的项（Linux `ip route del`，Windows `DeleteIpForwardEntry2`）。
- 客户端撤销：续租/同步发现当前 active 路由集合变化（删除/新增/修改）或发现失败时，自动节点明确失败并清理 TUN/路由/所有 peer 链路，重启后按当前 active 集合启动；因此网关断开、重连未发布或 new allowed_peers 撤销后，客户端不会长期保留旧路由。静态客户端由管理员更新本地 `lan_routes` 并重启。
- 网关入站 ACL：源 IPv4 必须等于 peer 虚拟 IP；目标为本节点虚拟 IP 时按 P3C 本地 ICMP/服务 ACL；目标属于本网关发布且该 peer 有授权的 LAN CIDR 时，允许 TCP/UDP/ICMP Echo（LAN 级授权，不做 LAN 内端口过滤）；未授权 peer、未授权/未发布 CIDR、其他目标、其他协议、分片/畸形包丢弃；不允许转发到 0.0.0.0/0、overlay、WAN 或其他未发布 LAN。
- 客户端 LAN 入站 ACL：源可为该 gateway peer 的虚拟 IP，或该 peer 有授权的 LAN CIDR 内地址；目标必须是本地虚拟 IP；LAN 源返回包必须匹配本机有界 outbound flow（TCP/UDP 使用实际远端目的 IP + 本地/远端端口，ICMP Echo 使用 id/seq）；无 outbound 状态、未授权 gateway/LAN CIDR、跨 gateway link 的 LAN 源包丢弃。P3C 的服务访问、ICMP Echo 和对 peer 服务主动访问返回保持兼容。
- Linux 网关转发/NAT：网关 TUN 收到的授权 peer→LAN 包写入 TUN，由内核按 LAN 路由从 `lan_interface` 转发；返回包按目的 peer `/32` 路由到 TUN 并发回。仅对配置 route/接口安装 `LTM3D-F...` FORWARD 链和（masquerade=true 时）`LTM3D-N...` NAT 链；链规则只匹配授权 peer 源、LAN CIDR、出接口和 TUN/入接口；`MASQUERADE` 仅匹配授权 peer 源/指定 LAN CIDR/出 `lan_interface`；对已配置 peer 的 TUN 来源未匹配流量 DROP 兜底；必要时把 `ip_forward` 从 0 设 1，退出恢复；退出/失败删除本进程跳转/链并恢复，不 flush 用户规则、不改默认路由、不删除用户已有规则；命令通过参数数组执行，失败明确报错并回滚；缺 `iptables`/接口/路由时启动失败。
- Windows：客户端支持 LAN 前缀路由安装和共享 ACL；Windows 网关 IPv4 forwarding/NAT 未实现，配置 `lan_routes` 在打开 TUN 前明确失败。真实 Windows↔Linux LAN 路由/网关 TUN 联调需要管理员权限和用户提供的 `wintun.dll`。

## 14. 本地管理 HTTP API（P3E）

本节是 `ltmeshd --manage` 的本地管理面，不是节点组网线协议；它不改变 ALPN、TLS 公钥认证、控制面消息、relay 帧或数据面格式。

### 14.1 绑定、认证与浏览器防护

- 管理 HTTP 只监听字面 loopback IP（默认 `127.0.0.1:7781`）；`--manage-addr` 对 `0.0.0.0`、`::`、空 host、非 loopback 地址在启动前明确拒绝。当前没有远程监听模式。
- 除 `GET /api/health`（仅返回 `{ok,version}`）外，所有 `/api/*` 要求 `Authorization: Bearer <token>`；token 为首次启动生成的 32 字节随机 hex，保存在 `--manage-token-file`（默认 `<state-dir>/management.token`，0600）或显式测试选项。token 不写入日志、HTML、URL 或载入配置文件。
- 所有写请求（POST/PUT/PATCH/DELETE）还要求 `X-LTmesh-CSRF: 1`；若带 `Origin`，必须是 `http://<请求 Host>`；若带 `Sec-Fetch-Site`，只接受 `same-origin`/`none`。服务器从不发送 `Access-Control-Allow-Origin`，`OPTIONS` 返回 405。停止/重启核心和配置回滚还要求 `X-LTmesh-Confirm: true/1/yes`（或 `?confirm=true/1/yes`）；UI 同时显示确认框。
- 静态 UI 带 CSP `default-src 'self'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src 'self' data:; base-uri 'none'; frame-ancestors 'none'; form-action 'none'`，以及 `X-Content-Type-Options: nosniff`、`X-Frame-Options: DENY`、`Referrer-Policy: no-referrer`。API 响应 `Cache-Control: no-store`。
- `--manage-log-file` 为可选的 0600 轮转日志；Linux systemd 默认 journald/标准错误；Windows 安装器使用受限状态目录日志。

### 14.2 管理数据模型

- `GET /api/status` 返回字段：
  - `version`：来自根 `VERSION`/`internal/version.Version`；
  - `identity`：`path`（身份文件路径）和 `public_key`；
  - `node`：`name`、`public_key`、`virtual_ip`、`mode`（control/static）、`config_path`、`config_exists`、`config_error`；
  - `core`：`running`、`started_at`、`last_action`、`last_action_at`、`last_error`；
  - `control`：`enabled`、`connected`、`network`、`lease`（`virtual_ip`、`network`、`ttl_seconds`、`remaining_seconds`、`expires_at`、`members[name/public_key/virtual_ip]`）；
  - `peers[]`：`name`、`public_key`、`virtual_ip`、`lan_routes`、`relay_allowed`、`force_relay`、`connected`、`path`（`direct`/`relay`，离线为空）、`tx_packets`/`tx_bytes`/`tx_drops`、`rx_packets`/`rx_bytes`/`rx_drops`；
  - `services[]`：`name`、`protocol`、`port`、`allowed_peers`；
  - `lan_routes[]`：`name`、`cidr`、`allowed_peers`、`masquerade`；
  - `unknown_drops`：mesh 未知目的丢弃计数。
- `GET /api/identity` 等同于 `status.identity`；没有身份写入端点。
- `GET /api/config` 返回 `{path,exists,valid,error,config,backup_path,backup_exists}`；`config` 是通过 `config.Parse` 的规范化 JSON。`valid=false` 时携带 `error`，不返回未经验证的 raw 内容。
- `PUT /api/config` 请求体为节点配置 JSON 对象；服务端用 `config.Parse(data, local_public_key)` 校验（未知字段拒绝、所有 P3A–P3D 语义、control/static 互斥）；先把旧文件保存为 `<path>.bak`，再用同目录临时文件 + fsync + 0600 + rename 原子替换。响应同 config view，运行中核心时带 `restart_required: true`。校验/写失败不改旧文件。`POST /api/config/validate` 只校验并返回规范化 `config`；请求非法 JSON/未知字段验证时返回 400。`POST /api/config/rollback` 校验备份后交换回滚，需显式确认；无备份返回 400。
- `POST /api/core/start` 加载并验证当前 config 后启动核心；配置缺失/非法分别返回 409/400，其他启动/TUN 错误返回 500 并记录 `core.last_error`。`stop`/`restart` 需确认；停止等待核心完成 TUN、路由、LAN 网关 iptables/NAT、`ip_forward`、peer 和 control 清理。核心运行/退出状态在后续 `GET /api/status` 可见。
- `GET /api/logs?level=all|info|warn|error&limit=N`：最多返回 1000 行，默认 200；每行 `{time,level,message}`；level=warn 包含 warning/error；非法 level/limit 返回 400。返回内容先脱敏本地私钥 hex 和 `private_key/session_key/e2e_key/secret/password/token/authorization` 赋值，不含载荷。
- `GET /api/services` → `{services:[...]}`；`GET /api/routes` → `{lan_routes:[...]}`。
- `GET/PUT /api/settings` 管理 `wintun_dll`（独立于节点 config 的 `<state-dir>/settings.json`，0600）；PUT 拒绝未知字段；修改运行中核心时返回 `restart_required`。`wintun_dll` 不写入节点配置，不被打包。
- `--manage-no-auto-start` 使管理服务不自动启动核心；否则启动管理服务时尝试加载 config 并启动核心，失败只记录 `last_error`，API/UI 继续可用。

### 14.3 状态来源和安全边界

- peer 运行时状态来自 `internal/mesh.Node.Snapshot`：只在锁保护下读取 link 状态/路径，计数使用 atomic，读取时不解析数据包；control lease/members 来自现有 control 客户端状态。管理 reporter 不改变核心 ACL/路由决策。
- 管理 API 不返回身份私钥、E2E/session 密钥、管理 token、HTTP Authorization 头或载荷；节点 config 本身不包含这些秘密。配置/身份/token/settings/log/state 文件权限由 manager/安装器限制；日志/API 只暴露路径和公钥。
- 通用管理 API 不暴露任意路径读写；config 路径固定为启动参数，token/settings 位于管理 state 目录；无远程管理、无云托管、无控制面/relay/rendezvous 服务端管理。
- 本地管理 API 与核心生命周期在同一进程，但核心仍通过原有 context 清理路径停止；管理服务不复制协议、relay、ACL 或网关逻辑。启用管理 API 不改变 P0–P3D.1 的线协议和清理语义。
