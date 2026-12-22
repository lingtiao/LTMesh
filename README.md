# ltmesh

`ltmesh` 是一个独立实现的轻量 P2P 虚拟组网项目，首发以 Windows + Linux 为目标平台。

当前仓库处于 **P1 阶段**：在 P0 的 Linux TUN 直连基础上，接入 Windows Wintun TUN，并支持 Linux/Windows 节点之间手工配置公钥和地址后的 QUIC/TLS 1.3 直连。rendezvous、UDP 打洞、中继、多节点、账号、GUI 和移动端仍不在当前阶段。项目不复用 Gullix、WireGuard 或其他上游源码；协议、身份、路由和数据面逻辑独立实现。

## 许可证与 Wintun 边界

本项目采用 **MIT + NO CLAUDE License (MITNC-1.0)**，SPDX：`LicenseRef-MITNC-1.0`。完整条款见 `LICENSE`。它不是 OSI 认可的开源许可证，包含针对 Anthropic/Claude 相关主体的排除条款；分发时请保留完整条款。

Windows TUN 通过用户在运行环境中提供的 `wintun.dll` 动态接入：

- Wintun 源码采用 **GPL-2.0**；官方发布包中的 `wintun.h` 标注 `GPL-2.0 OR MIT`；官方 ZIP 中的预编译已签名 DLL 另有 **Prebuilt Binaries License**（详见官方 ZIP 内 `LICENSE.txt`）。
- 本仓库**不包含、不提交、不分发** `wintun.dll`、`wintun.h`、Wintun 源码或其 ZIP 包。
- 如果未来要随产品一起分发 `wintun.dll`，必须由项目方先完成相关许可证评估或另行取得授权；本轮不做该判断，也不擅自更改本项目许可证。
- 完整事实记录和放置方式见 [`docs/WINTUN.md`](docs/WINTUN.md)。

## 当前范围（P0 + P1）

- Ed25519 设备身份（公钥即节点身份）与 `--print-key`
- 自签 Ed25519 证书，TLS 1.3 双向认证，公钥固定校验
- 控制流握手：客户端发送 `LTMESH/0\n`，服务端回复 `OK\n`，之后进入数据面
- `quic-go` QUIC datagram 承载原始 IPv4 包
- Linux `/dev/net/tun` TUN：`/32` 虚拟地址、对端 `/32` 路由、MTU 1200、退出清理
- Windows Wintun TUN：动态加载用户提供的 `wintun.dll`，创建适配器，通过 Windows IP Helper API 配置 `/32` 地址、对端 `/32` 路由和 MTU 1200，退出时清理
- 手工 `--listen` / `--connect`、`--peer-key` / `--peer-ip` 单对端直连

当前**不包含**：rendezvous / 自动发现、UDP 打洞、NAT 穿透、中继、多节点、自动 IP 分配、断线重连、账号/激活、好友/权限、服务发布、LAN 网关、GUI、移动端。

## 构建

需要 Go 1.27+（`go.mod` 使用 Go 1.27，`quic-go v0.67.0`）。

```sh
# Linux
go build -o bin/ltmeshd ./cmd/ltmeshd

# Windows（在 Windows 上执行）
go build -o bin\ltmeshd.exe .\cmd\ltmeshd

# 从 Linux 交叉编译 Windows 可执行文件
GOOS=windows GOARCH=amd64 go build -o bin/ltmeshd.exe ./cmd/ltmeshd
```

## Windows 依赖：wintun.dll（用户自备）

1. 从 <https://www.wintun.net/builds/wintun-0.14.1.zip> 下载官方 Wintun 0.14.1（SHA-256：`07c256185d6ee3652e09fa55c0b673e2624b565e02c4b9091c79ca7d2f24ef51`），自行核对。
2. 按上面“许可证与 Wintun 边界”的说明确认许可义务；不要提交到版本库。
3. 选择与进程架构一致的 DLL，例如 amd64 节点使用 `wintun/bin/amd64/wintun.dll`。
4. 将 DLL 放到以下任一位置：
   - `ltmeshd.exe` 同目录；
   - `%SystemRoot%\System32\wintun.dll`；
   - 启动时通过 `--wintun-dll <路径>` 指定。

在 Windows 上创建适配器、配置虚拟地址/路由和 MTU 需要管理员权限：请从“以管理员身份运行”的 PowerShell 启动 ltmeshd。`--print-key` 不需要 TUN 或管理员权限。缺少 DLL、DLL 路径错误、非管理员、非法虚拟 IP 等情况会输出明确错误。

## 手工双机直连示例（Linux 服务端 + Windows 客户端）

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

如果 `wintun.dll` 已放在 `ltmeshd.exe` 同目录，可省略 `--wintun-dll`。`<LINUX_ADDR>` 是 Windows 可访问的 Linux 主机地址；如果让 Windows 作为服务端，需要确保 Windows 的 UDP 7777 端口可从 Linux 访问，并由 Linux 侧主动 `--connect`。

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

按 `Ctrl+C` 退出后，进程会停止转发、结束 QUIC 会话、关闭 TUN/Wintun 适配器，并在 Windows 上删除本次创建的 `/32` 路由和虚拟地址。Windows 防火墙不由 ltmesh 修改；若 Linux→Windows 的 ping 被防火墙阻断，请在测试环境中按需允许该虚拟适配器上的入站 ICMPv4 Echo。

Linux 侧脚本验证可使用 `scripts/demo-netns.sh`（需要 root、`ip` 和 `/dev/net/tun`）。

## 测试

```sh
go vet ./...
go test ./...
```

Windows 单元测试覆盖 Wintun DLL 查找、配置校验、IP Helper 行构造和 Wintun packet ring 缓冲区释放逻辑，不依赖真实管理员权限。真实 Windows/Linux 双机 TUN 联调需要在管理员 PowerShell 中手动执行。

## 当前验证状态

- Linux netns 双节点回归已通过：双向 ping 与 1172 字节 payload。
- Windows 构建、`go vet`、单元测试和错误路径已在 Windows 上验证；官方 Wintun 0.14.1 DLL 可以真实动态加载。
- 当前开发环境（Windows BHF）是普通权限会话，无法创建 Wintun 适配器（返回 `Access is denied.`），因此**尚未在本环境实机通过 Windows TUN 双机 ping**。详见 [`docs/WINTUN.md`](docs/WINTUN.md)。

## 安全说明

- TLS 证书从 Ed25519 身份派生并自签；握手时只接受与预先配置公钥完全一致的证书，并通过 TLS 证明对端持有对应私钥。
- 控制握手确认双方已通过固定公钥认证后才进入数据面；错误公钥无法建立数据面。
- 当前没有中心服务，公钥通过手工交换；不要在不信任的网络中运行未配置 `--peer-key` 的服务。
- 私钥保存在 `--identity` 指定的本地文件中（权限 0600），不要提交到版本库；日志不输出私钥。
- Windows 上只关闭本进程创建的 Wintun 适配器和路由，不调用 `WintunDeleteDriver`，不影响其他程序创建的适配器。

详见 [`docs/DESIGN.md`](docs/DESIGN.md)、[`docs/PROTOCOL.md`](docs/PROTOCOL.md) 和 [`docs/WINTUN.md`](docs/WINTUN.md)。
