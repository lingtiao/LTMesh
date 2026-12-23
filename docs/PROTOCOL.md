# ltmesh P0/P1/P2A 线协议

P2A 不修改数据面协议：ALPN 仍为 `ltmesh/0`，TLS 1.3 双向认证、控制握手 `LTMESH/0` / `OK`、QUIC datagram 原始 IPv4 载荷均与 P0/P1 相同。P2A 新增独立的 rendezvous 控制协议和 UDP 打洞探测包。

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
8. 打洞/直连超时或失败时返回 `direct connection failed`，关闭监听、socket、rendezvous 连接和 TUN；本轮没有中继回退。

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
- 接收方必须验证：magic、版本、类型、`sender == 已配置对端公钥`、`recipient == 本地公钥`、时间戳在 ±30 秒内、Ed25519 签名有效
- 只对通过验证的 request 向来源地址回复 response；不回复未知/无效包
- 首字节 `0x00` 不是合法 QUIC 长/短包头；共享 socket 的解复用器按 magic 截获探测包，其余数据包交给 QUIC
- 畸形探测包被丢弃，不 panic；未知非探测包由 QUIC 处理

## 6. 候选地址、发起方与超时

- 候选顺序：observed 地址优先，其次 listen 地址；IPv4 优先于 IPv6；去重；通配 listen 地址跳过
- 收到有效探测包的源地址会作为 reflexive 候选加入
- 发起方：比较双方 Ed25519 公钥字节，较小的一方发起 QUIC dial，较大的一方等待 accept
- 双方都创建监听；响应方接受第一条有效链路后关闭监听，后续重复连接被拒绝
- 默认：打洞总超时 20 秒（`--punch-timeout`），单次 dial 3 秒，控制握手 10 秒，探测间隔 250 毫秒，初始打洞延迟 200 毫秒，候选重试间隔 500 毫秒
- 等待对端注册默认 30 秒（`--rendezvous-wait`）
- 失败返回 `direct connection failed`，不建立数据面，不静默降级为明文或中继

## 7. 兼容性与限制

- 不提供 `--rendezvous` 时，原有 `--listen`/`--connect` 手工直连和 `LTMESH/0` / `OK` 握手保持兼容
- `--direct` 可显式强制手工模式；`--listen`/`--connect` 不能与 `--rendezvous` 同时使用
- 当前只接受一个预设对端和一组 `/32` 虚拟 IPv4 地址；多节点和路由控制留给后续阶段
- 当前没有中继；双方都在端口受限 NAT 后时打洞会失败，需要 P2B 中继回退
- Windows 侧 TUN 的创建需要管理员权限；`--print-key` 不需要；Windows 防火墙不由本程序修改
- 尚无可用的自动发现、NAT 穿越中继、重放/防滥用控制；不要直接暴露在公网作为通用 VPN 服务
