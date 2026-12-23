# ltmesh

`ltmesh` 是一个独立实现的轻量 P2P 虚拟组网项目，首发以 Windows + Linux 为目标平台。

当前仓库处于 **P2A 阶段**：在 P0/P1 的 QUIC/TLS 固定公钥直连和 Linux/Windows TUN 基础上，加入自建 rendezvous 发现服务、同一 UDP socket 上的 UDP 打洞和经认证的直接 P2P 连接。中继回退（P2B）、多节点、账号、GUI 和移动端仍不在当前阶段。项目不复用 Gullix、WireGuard 或其他上游源码；协议、身份、路由和数据面逻辑独立实现。

## 许可证与 Wintun 边界

本项目采用 **MIT + NO CLAUDE License (MITNC-1.0)**，SPDX：`LicenseRef-MITNC-1.0`。完整条款见 `LICENSE`。它不是 OSI 认可的开源许可证，包含针对 Anthropic/Claude 相关主体的排除条款；分发时请保留完整条款。

Windows TUN 通过用户在运行环境中提供的 `wintun.dll` 动态接入：

- Wintun 源码采用 **GPL-2.0**；官方发布包中的 `wintun.h` 标注 `GPL-2.0 OR MIT`；官方 ZIP 中的预编译已签名 DLL 另有 **Prebuilt Binaries License**（详见官方 ZIP 内 `LICENSE.txt`）。
- 本仓库**不包含、不提交、不分发** `wintun.dll`、`wintun.h`、Wintun 源码或其 ZIP 包。
- 如果未来要随产品一起分发 `wintun.dll`，必须由项目方先完成相关许可证评估或另行取得授权；本轮不做该判断，也不擅自更改本项目许可证。
- 完整事实记录和放置方式见 [`docs/WINTUN.md`](docs/WINTUN.md)。

## 当前范围（P0 + P1 + P2A）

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

当前**不包含**：中继/relay 回退、多节点、自动虚拟 IP 分配、断线重连、账号/激活、好友/权限、服务发布、LAN 网关、GUI、移动端。

## 构建

需要 Go 1.27+（`go.mod` 使用 Go 1.27，`quic-go v0.67.0`）。

```sh
# Linux
go build -o bin/ltmeshd ./cmd/ltmeshd
go build -o bin/ltmesh-server ./cmd/ltmesh-server

# Windows（在 Windows 上执行）
go build -o bin\ltmeshd.exe .\cmd\ltmeshd
go build -o bin\ltmesh-server.exe .\cmd\ltmesh-server

# 从 Linux 交叉编译 Windows 可执行文件
GOOS=windows GOARCH=amd64 go build -o bin/ltmeshd.exe ./cmd/ltmeshd
GOOS=windows GOARCH=amd64 go build -o bin/ltmesh-server.exe ./cmd/ltmesh-server
```

## Windows 依赖：wintun.dll（用户自备）

1. 从 <https://www.wintun.net/builds/wintun-0.14.1.zip> 下载官方 Wintun 0.14.1（SHA-256：`07c256185d6ee3652e09fa55c0b673e2624b565e02c4b9091c79ca7d2f24ef51`），自行核对。
2. 按上面“许可证与 Wintun 边界”的说明确认许可义务；不要提交到版本库。
3. 选择与进程架构一致的 DLL，例如 amd64 节点使用 `wintun/bin/amd64/wintun.dll`。
4. 将 DLL 放到以下任一位置：
   - `ltmeshd.exe` 同目录；
   - `%SystemRoot%\System32\wintun.dll`；
   - 启动时通过 `--wintun-dll <路径>` 指定。

在 Windows 上创建适配器、配置虚拟地址/路由和 MTU 需要管理员权限：请从“以管理员身份运行”的 PowerShell 启动 ltmeshd。`--print-key` 不需要 TUN 或管理员权限。`ltmesh-server` 只监听 UDP/QUIC，不需要 TUN 或管理员权限。缺少 DLL、DLL 路径错误、非管理员、非法虚拟 IP 等情况会输出明确错误。

## 自建 rendezvous 服务

`ltmesh-server` 只交换节点地址和在线元数据，不转发任何业务 IP 数据；本轮没有中继。

在可被节点访问的公网/测试主机上生成服务端身份并启动：

```sh
./bin/ltmesh-server --identity server.identity --print-key
# 把输出的 64 位十六进制公钥作为客户端的 --server-key

./bin/ltmesh-server --identity server.identity --listen 0.0.0.0:7778
```

需要允许节点访问 UDP 7778（或你指定的端口）。服务端使用独立的 ALPN `ltmesh-rendezvous/1`，与数据面 `ltmesh/0` 分离。客户端必须通过 `--server-key` 固定服务端公钥；服务端要求客户端提供有效的自签 Ed25519 证书，并从 TLS 连接状态取得节点公钥，不信任请求中声称的节点 ID。

服务端默认限制：单条控制消息最大 4096 字节；每连接令牌桶 10 请求/秒、突发 20；最多 1024 个并发连接、4096 个在线注册；单连接最多 8 条入站流；单请求读写超时 5 秒；注册 TTL 90 秒，客户端每 30 秒刷新。查询前必须先注册；查询只按精确公钥返回元数据，不提供节点列表。

## 手工直连（P0/P1 兼容模式）

不提供 `--rendezvous` 时，原有 `--listen` / `--connect` 手工直连继续工作。`--direct` 可显式强制该模式；`--listen`/`--connect` 不能与 `--rendezvous` 同时使用。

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

两个节点都使用同一个 rendezvous 服务，并显式配置对端公钥；不会自动连接未配置的节点。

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

Windows 节点额外传入 `--wintun-dll .\wintun.dll`（若 DLL 已在可执行文件同目录可省略）。`--udp-listen` 是**同一个** UDP socket：它既连接 rendezvous，也发送/接收打洞探测，并承载最终 peer QUIC 连接。服务端观察到的源地址就是该 socket 的 NAT 映射地址，因此可以用于后续打洞；客户端还会把实际绑定的 listen 地址作为候选（`0.0.0.0` 通配地址会被跳过）。如果希望额外通告某个局域网地址，可把 `--udp-listen` 设为具体本地 IP 和端口。

节点启动后日志会显示：UDP socket 本地地址、rendezvous 连接、注册成功及 observed/listen 地址、查询到的对端地址、打洞候选、探测来源、拨号/接受结果和最终直连地址。默认等待对端注册 30 秒（`--rendezvous-wait`），打洞/直连超时 20 秒（`--punch-timeout`）。打洞失败会返回明确的 `direct connection failed` 错误并清理 TUN、路由和 socket；本轮没有中继回退。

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

按 `Ctrl+C` 退出后，进程会停止转发、关闭 QUIC 连接、结束 rendezvous 注册、关闭共享 UDP socket、关闭 TUN/Wintun 适配器，并在 Windows 上删除本次创建的 `/32` 路由和虚拟地址。Windows 防火墙不由 ltmesh 修改；若 Linux→Windows 的 ping 被防火墙阻断，请在测试环境中按需允许该虚拟适配器上的入站 ICMPv4 Echo。

## 测试

```sh
go vet ./...
go test -count=1 ./...
```

Linux 隔离网络演示：

```sh
# P0/P1 手工直连回归
sudo sh scripts/demo-netns.sh

# P2A：rendezvous + 单侧 NAT 打洞 + TUN 双向 ping
sudo sh scripts/demo-rendezvous-netns.sh

# P2A 诊断：双方都在 Linux MASQUERADE NAT 后（端口受限 NAT，预期失败；P2B 中继待实现）
sudo sh scripts/demo-rendezvous-double-nat.sh
```

Windows 单元测试覆盖 Wintun DLL 查找、配置校验、IP Helper 行构造和 Wintun packet ring 缓冲区释放逻辑，不依赖真实管理员权限。P2A 的 rendezvous、打洞和握手 deadline 测试也可在 Windows 上运行；真实 Windows/Linux 双机 TUN 联调需要在管理员 PowerShell 中手动执行。

## 当前验证状态

- Linux netns 手工直连回归通过：双向 ping 与 1172 字节 payload。
- Linux netns 单侧 NAT 集成通过：公网节点 + MASQUERADE 后的节点经 rendezvous 注册/查询、UDP 打洞、QUIC 固定公钥认证，双向 ping 和 1172 字节 payload 通过。日志显示公网节点先尝试 observed 地址失败，随后从对端探测包学习到 reflexive 地址并直连成功。
- Linux netns 双侧 NAT 诊断失败：Linux MASQUERADE 是端口受限 NAT，双方都无法收到对方发往 observed 地址的探测包；P2A 按设计返回 `direct connection failed`，需要 P2B 中继回退。该脚本是诊断脚本，不是必须通过的 P2A 测试。
- Windows 交叉编译、`GOOS=windows go vet` 和 Windows 上的 identity/tunnel/rendezvous/p2p/tun/wintun 单元测试通过；Windows `ltmesh-server` 可在非管理员会话启动监听。
- 当前开发环境（Windows BHF）是普通权限会话，无法创建 Wintun 适配器，因此**尚未在本环境实机通过经 rendezvous 的 Windows↔Linux TUN ping**。P1 的手工直连 Windows↔Linux TUN 基线此前已由项目方验证；本轮未重新执行该管理员级实机测试。详见 [`docs/WINTUN.md`](docs/WINTUN.md)。

## 安全说明

- TLS 证书从 Ed25519 身份派生并自签；握手时只接受与预先配置公钥完全一致的证书，并通过 TLS 证明对端持有对应私钥。
- 控制握手确认双方已通过固定公钥认证后才进入数据面；错误公钥无法建立数据面。握手读取有 deadline，不会等待 QUIC idle timeout。
- rendezvous 服务端固定公钥由客户端校验；服务端要求客户端证书并验证自签 Ed25519 证书，节点公钥只从 TLS 连接状态取得。服务端只交换元数据，不转发业务数据。
- 打洞探测包使用 Ed25519 签名，绑定发送方/接收方公钥和时间戳；只接受配置的对端公钥，只对有效请求回复，避免成为开放反射器。
- 当前没有中心服务以外的自动发现，公钥通过手工交换；不要在不信任的网络中运行未配置 `--peer-key` 的服务。
- 私钥保存在 `--identity` 指定的本地文件中（权限 0600），不要提交到版本库；日志不输出私钥。
- Windows 上只关闭本进程创建的 Wintun 适配器和路由，不调用 `WintunDeleteDriver`，不影响其他程序创建的适配器。

详见 [`docs/DESIGN.md`](docs/DESIGN.md)、[`docs/PROTOCOL.md`](docs/PROTOCOL.md) 和 [`docs/WINTUN.md`](docs/WINTUN.md)。
