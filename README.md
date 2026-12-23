# ltmesh

`ltmesh` 是一个独立实现的轻量 P2P 虚拟组网项目，首发以 Windows + Linux 为目标平台。

当前仓库处于 **P3A 阶段**：在 P0/P1 的 QUIC/TLS 固定公钥直连、Linux/Windows TUN 和 P2A 的 rendezvous、UDP 打洞直连、P2B 的自建认证 relay 与端到端加密回退基础上，加入单节点多 peer 组网。一个节点使用一个 TUN、一个本地虚拟 IP、多个 peer 虚拟 IP 和每 peer 独立 `/32` 路由；每个 peer 可独立选择直连或 relay，一个 peer 失败不影响其他 peer。默认仍然优先直连；直连失败时才使用 relay。自动虚拟 IP 分配、账号、GUI、移动端、服务发布和 LAN 网关仍不在当前阶段。项目不复用 Gullix、WireGuard 或其他上游源码；协议、身份、路由、加密和中继逻辑独立实现。

## 许可证与 Wintun 边界

本项目采用 **MIT + NO CLAUDE License (MITNC-1.0)**，SPDX：`LicenseRef-MITNC-1.0`。完整条款见 `LICENSE`。它不是 OSI 认可的开源许可证，包含针对 Anthropic/Claude 相关主体的排除条款；分发时请保留完整条款。

Windows TUN 通过用户在运行环境中提供的 `wintun.dll` 动态接入：

- Wintun 源码采用 **GPL-2.0**；官方发布包中的 `wintun.h` 标注 `GPL-2.0 OR MIT`；官方 ZIP 中的预编译已签名 DLL 另有 **Prebuilt Binaries License**（详见官方 ZIP 内 `LICENSE.txt`）。
- 本仓库**不包含、不提交、不分发** `wintun.dll`、`wintun.h`、Wintun 源码或其 ZIP 包。
- 如果未来要随产品一起分发 `wintun.dll`，必须由项目方先完成相关许可证评估或另行取得授权；本轮不做该判断，也不擅自更改本项目许可证。
- 完整事实记录和放置方式见 [`docs/WINTUN.md`](docs/WINTUN.md)。

## 当前范围（P0 + P1 + P2A + P2B + P3A）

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

当前**不包含**：自动虚拟 IP 分配、断线重连、账号/激活、好友/权限、服务发布、LAN 网关、GUI、移动端。relay 不是通用代理，不按任意 `IP:port` 转发；多 peer 模式使用节点级单 relay 连接上的多个会话，不做跨节点路由。

## 构建

需要 Go 1.27+（`go.mod` 使用 Go 1.27，`quic-go v0.67.0`）。

```sh
# Linux
go build -o bin/ltmeshd ./cmd/ltmeshd
go build -o bin/ltmesh-server ./cmd/ltmesh-server
go build -o bin/ltmesh-relay ./cmd/ltmesh-relay

# Windows（在 Windows 上执行）
go build -o bin\ltmeshd.exe .\cmd\ltmeshd
go build -o bin\ltmesh-server.exe .\cmd\ltmesh-server
go build -o bin\ltmesh-relay.exe .\cmd\ltmesh-relay

# 从 Linux 交叉编译 Windows 可执行文件
GOOS=windows GOARCH=amd64 go build -o bin/ltmeshd.exe ./cmd/ltmeshd
GOOS=windows GOARCH=amd64 go build -o bin/ltmesh-server.exe ./cmd/ltmesh-server
GOOS=windows GOARCH=amd64 go build -o bin/ltmesh-relay.exe ./cmd/ltmesh-relay
```

## Windows 依赖：wintun.dll（用户自备）

1. 从 <https://www.wintun.net/builds/wintun-0.14.1.zip> 下载官方 Wintun 0.14.1（SHA-256：`07c256185d6ee3652e09fa55c0b673e2624b565e02c4b9091c79ca7d2f24ef51`），自行核对。
2. 按上面“许可证与 Wintun 边界”的说明确认许可义务；不要提交到版本库。
3. 选择与进程架构一致的 DLL，例如 amd64 节点使用 `wintun/bin/amd64/wintun.dll`。
4. 将 DLL 放到以下任一位置：
   - `ltmeshd.exe` 同目录；
   - `%SystemRoot%\System32\wintun.dll`；
   - 启动时通过 `--wintun-dll <路径>` 指定。

在 Windows 上创建适配器、配置虚拟地址/路由和 MTU 需要管理员权限：请从“以管理员身份运行”的 PowerShell 启动 ltmeshd。`--print-key` 不需要 TUN 或管理员权限。`ltmesh-server` 和 `ltmesh-relay` 只监听 UDP/QUIC，不需要 TUN 或管理员权限。缺少 DLL、DLL 路径错误、非管理员、非法虚拟 IP 等情况会输出明确错误。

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

可用服务端参数（默认值）：`--registration-ttl 90s`、`--max-connections 1024`、`--max-registrations 4096`、`--max-sessions 1024`、`--session-idle-timeout 2m`、`--max-session-bytes 67108864`。服务端默认还会限制：单条控制消息 4096 字节、单帧 8192 字节、每方向队列 32 帧、每连接控制令牌桶 10 请求/秒（突发 20）、每节点数据 2000 帧/秒（突发 4000）和 4 MiB/s（突发 8 MiB）、会话建立超时 10 秒、注册 TTL 90 秒且客户端每 30 秒刷新。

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
6. 会话建立后，双方在 relay 数据流上进行 3 条 E2E 握手消息（Hello/Reply/Confirm），然后才允许 TUN 数据帧。E2E 失败、序列错误、重放、认证失败或超时都会关闭会话，不会降级为明文。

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
  ]
}
```

字段说明：

- 节点级：`name`（1..64 Unicode 字符）、`virtual_ip`（本地虚拟 IPv4）、`tun`（默认 `ltmesh0`）、`mtu`（默认 1200，范围 68..4096）、`udp_listen`（默认 `0.0.0.0:0`）、`rendezvous`/`server_key`、`relay`/`relay_key`、`rendezvous_wait`（默认 30s）、`punch_timeout`（默认 20s）、`relay_wait`（默认 30s）、`force_relay`。
- `peers`：1..64 项；每项必须有 `name`、`public_key`、`virtual_ip`；可选 `relay`（布尔，覆盖节点级 relay 可用性）和 `force_relay`（布尔，跳过该 peer 的直连）。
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
go test -race -count=1 ./internal/e2e ./internal/relay ./internal/p2p ./internal/rendezvous ./internal/tunnel ./internal/config ./internal/mesh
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

# P3A：三节点多 peer（A 同时连接 B/C；A-B 直连、A-C relay；B-C ping；停止 B 后 A-C 仍可用）
sudo sh scripts/demo-multipeer-netns.sh
```

这些脚本要求 root、`ip`、`iptables`（double-NAT/单侧 NAT/多 peer 场景）、`ping` 和 `/dev/net/tun`；脚本自行创建/删除 netns、veth、bridge、NAT 规则、临时身份、临时配置和日志，退出时清理进程。`demo-relay-*` 和 `demo-multipeer-*` 脚本使用本仓库构建的 `bin/ltmeshd`、`bin/ltmesh-server`、`bin/ltmesh-relay`。

Windows 单元测试覆盖 Wintun DLL 查找、配置校验、IP Helper 行构造和 Wintun packet ring 缓冲区释放逻辑，不依赖真实管理员权限。P2B/P3A 的 e2e、relay、p2p、rendezvous、tunnel、config、mesh 单元测试也可在 Windows 上运行；Windows `ltmesh-relay` 可在非管理员会话启动监听。真实 Windows/Linux 双机 TUN 联调（单 peer 直连/relay 或多 peer 配置）需要在管理员 PowerShell 中手动执行。

## 当前验证状态

- Linux `go vet ./...`、`go test -count=1 ./...` 通过；`-race` 在 `e2e`、`relay`、`p2p`、`rendezvous`、`tunnel`、`config`、`mesh` 上通过。
- Linux netns 手工直连回归通过：双向 ping 与 1172 字节 payload。
- Linux netns 单侧 NAT 集成通过：公网节点 + MASQUERADE 后的节点经 rendezvous 注册/查询、UDP 打洞、QUIC 固定公钥认证，双向 ping 和 1172 字节 payload 通过。日志显示公网节点先尝试 observed 地址失败，随后从对端探测包学习到 reflexive 地址并直连成功。
- Linux netns 双侧 NAT 集成通过：直连在 `--punch-timeout` 内失败后自动回退 relay；relay 认证/注册/会话/E2E 握手成功；双向 ping 和 1172 字节 payload 通过。日志显示 direct 失败原因、relay session ID 和最终 `remote=relay:<session-id>`。
- Linux netns `--force-relay` 通过：两个节点在同一个可直连的 L2 上，仍只使用 relay 会话，双向 ping 和 1172 字节 payload 通过。
- Linux netns 直连优先通过：配置了 relay，但直连成功；relay 日志没有 `relay session opened`。
- Linux netns relay 关闭清理通过：杀掉 relay 进程后双方转发失败并退出，netns 内 `ltmesh0` 已被删除。
- Linux netns 三节点 P3A 集成通过：A 同时连接 B、C；A-B 走直连，A-C 双侧 NAT 直连失败后走 relay；B-C 可 ping（参考运行中为直连，必要时可回退 relay）；每个节点都有两个独立 `/32` peer 路由；A↔B、A↔C、B↔C 双向 ping 和 1172 字节 payload 通过；停止 B 后 A-C 仍可通信，B 的 TUN 已清理；进程和 netns 无残留。
- relay 单元测试覆盖：服务端/客户端 TLS 固定公钥与自签证书、未认证客户端拒绝、非自签客户端拒绝、未注册目标拒绝、错误 peer key 拒绝、单节点单连接多会话、目标映射、会话关闭隔离、控制与帧封装、消息/帧大小、控制限流、最大连接/注册/会话、会话建立/空闲超时、会话字节预算、数据速率、队列容量、转发载荷不包含 TUN 明文、关闭后资源清理和 goroutine 检查。
- P3A 单元测试覆盖：配置解析/校验（重复 key/IP、本地同 key/IP、非法 IP、peer 上限、未知字段、时长、MTU、relay/force_relay 组合）、多 peer 路由查找与未知目的丢弃、A→B 不走 C、多 peer probe 允许集合、多 peer listener 按 TLS 公钥分派、共享 socket 反射候选直连、relay 单连接多会话和关闭隔离、并发 map/race 与 goroutine 清理。
- Windows 交叉编译、`GOOS=windows go vet` 和 Windows 上的 e2e/relay/p2p/rendezvous/tunnel/identity/tun/wintun/config/mesh 单元测试通过；Windows `ltmesh-relay` 在非管理员会话启动监听并输出公钥；Windows 配置模式在非管理员会话下，非法配置在 TUN 之前失败，合法配置会明确报告缺少 Wintun DLL/管理员权限。
- 当前开发环境（Windows BHF）是普通权限会话，无法创建 Wintun 适配器，因此**尚未在本环境实机通过 Windows↔Linux 的 TUN ping（单 peer 直连/relay 或多 peer 配置）**。P1 的手工直连 Windows↔Linux TUN 基线此前已由项目方验证；本轮未重新执行该管理员级实机测试。详见 [`docs/WINTUN.md`](docs/WINTUN.md)。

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
- 当前没有中心服务以外的自动发现，公钥通过手工交换；不要在不信任的网络中运行未配置 `--peer-key` 的服务。
- 私钥保存在 `--identity` 指定的本地文件中（权限 0600），不要提交到版本库；日志不输出私钥、E2E 会话密钥、TUN 明文或 relay 载荷。
- Windows 上只关闭本进程创建的 Wintun 适配器和路由，不调用 `WintunDeleteDriver`，不影响其他程序创建的适配器。

详见 [`docs/DESIGN.md`](docs/DESIGN.md)、[`docs/PROTOCOL.md`](docs/PROTOCOL.md) 和 [`docs/WINTUN.md`](docs/WINTUN.md)。
