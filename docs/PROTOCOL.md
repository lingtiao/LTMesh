# ltmesh P0/P1/P2A/P2B/P3A 线协议

P3A 不修改 P0/P1/P2A/P2B 的线格式：ALPN 仍为 `ltmesh/0`，TLS 1.3 双向认证、控制握手 `LTMESH/0` / `OK`、QUIC datagram 原始 IPv4 载荷、rendezvous 协议、relay 控制协议、relay 帧和 E2E 记录层均保持不变。P3A 增加的是多 peer 语义：一个节点一个 TUN、多个 peer `/32`、共享 UDP socket/QUIC transport、一个多 peer 直连 listener、一个 rendezvous 连接和一个支持多会话的 relay 连接。P2A 新增独立 rendezvous 控制协议和 UDP 打洞探测包；P2B 新增独立 relay 控制协议、relay 帧和端到端加密记录层。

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
- 默认：打洞总超时 20 秒（`--punch-timeout`），单次 dial 3 秒，控制握手 10 秒，探测间隔 250 毫秒，初始打洞延迟 200 毫秒，候选重试间隔 500 毫秒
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
- 单 peer 模式仍只接受一个预设对端和一组 `/32` 虚拟 IPv4 地址；`--config` 多 peer 模式接受 1..64 个 peer，每个 peer 一个 `/32` 虚拟 IPv4 地址
- 多 peer 节点只使用一个 TUN、一个本地虚拟 IP、一个共享 UDP socket/QUIC transport、一个多 peer listener、一个 rendezvous 连接和一个支持多会话的 relay 连接
- relay 客户端支持同一节点连接上的多个并发会话，按 peer 公钥和 session ID 映射；服务端同一连接的控制流并发处理；不做跨节点路由或通用代理
- Windows 侧 TUN 的创建需要管理员权限；`--print-key`、`ltmesh-server`、`ltmesh-relay` 不需要；Windows 防火墙不由本程序修改
- relay 有注册/会话/帧/队列/速率/字节预算限制；未配置 relay 时，端口受限 NAT 后的双方仍会直连失败
- 当前无自动虚拟 IP 分配、账号、GUI、移动端、服务发布、LAN 网关；relay 不是通用 VPN 服务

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
  ]
}
```

- 节点级字段：`name`、`virtual_ip`、`tun`、`mtu`、`udp_listen`、`rendezvous`/`server_key`、`relay`/`relay_key`、`rendezvous_wait`、`punch_timeout`、`relay_wait`、`force_relay`。
- peer 字段：`name`、`public_key`、`virtual_ip`、可选 `relay`（布尔覆盖）和 `force_relay`。
- 时长接受 Go duration 字符串（如 `"30s"`）或整数秒；省略/0 使用默认值（rendezvous_wait 30s、punch_timeout 20s、relay_wait 30s）。
- 默认：tun=`ltmesh0`、mtu=1200、udp_listen=`0.0.0.0:0`。
- `rendezvous`/`server_key` 必须成对；`relay`/`relay_key` 必须成对。`force_relay`、peer `relay: true` 或 peer `force_relay: true` 需要节点级 relay；没有 rendezvous 时 peer 必须允许 relay。
- peer 公钥不能等于本地公钥、不能重复；peer 虚拟 IP 不能等于本地、不能重复；虚拟 IP 必须是合法 IPv4，拒绝回环、组播、广播、未指定；peer 名称唯一；peer 数量 1..64；MTU 68..4096。
- 未知 JSON 字段、尾随 JSON、非法 key/IP/地址/时长/MTU、重复项和非法 relay/force 组合都会在 TUN 打开前失败。

### 12.2 多 peer 数据面语义

- 节点只创建一个 TUN；本地虚拟 IP 一个；每个 peer 一个 `/32` host route（Linux）或非持久 IP Helper 路由（Windows）。
- 从 TUN 读到的 IPv4 包按目的 IPv4 精确查找 peer；命中进入该 peer 的独立发送队列；未知目的地址丢弃并计数，不广播、不跨 peer 发送。
- 每个 peer 收到的包写入同一个 TUN；TUN 写路径使用有界队列；每个 peer 的发送队列、probe 事件、候选表、链路、统计和清理独立。
- 一个 peer 断开、失败、超时或发送阻塞只影响该 peer；其他 peer 继续。
- 进程退出时关闭所有 peer 链路、relay 多会话、rendezvous、共享 socket、多 peer listener 和 TUN，并删除本进程创建的每 peer 路由。

### 12.3 共享资源与映射

- 一个 UDP socket / QUIC transport：rendezvous、直连/多 peer listener 和 relay 共用。
- 一个 rendezvous 连接：节点只注册一次；各 peer 独立查询；不会为每个 peer 重复注册替换旧连接。
- 一个 relay 连接：节点只注册一次；同一连接可承载多个 peer 会话；每个会话有独立 session ID、E2E 密钥/序列和关闭句柄。
- 一个多 peer 直连 listener：TLS 认证后按客户端公钥映射到配置 peer；未配置公钥、重复 link、非响应方 link、force-relay peer 的 inbound link 会被关闭。
- 每个 peer 有独立 inbound direct/relay channel、probe channel、发送队列和统计；慢 peer 不会阻塞其他 peer。

### 12.4 兼容性

- 单 peer `--listen`/`--connect`、`--rendezvous`、`--relay`/`--force-relay` 的线格式和行为保持不变。
- `--config` 与单 peer flag 互斥；`--print-key` 优先且不需要 TUN/读取配置；`--wintun-dll` 仍通过 CLI 提供。
- 多 peer 模式不做自动虚拟 IP 分配、账号、服务发布、LAN 网关、GUI、移动端、断线重连或跨节点路由。
