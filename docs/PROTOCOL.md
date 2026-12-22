# ltmesh P0/P1 线协议

P1 只增加 Windows TUN 接入，**不修改** P0 的 QUIC/TLS、ALPN、控制握手或 datagram 载荷格式。Linux 与 Windows 节点使用同一套线协议，可以按 README 示例手工直连。

## 1. 传输

- UDP + QUIC（`quic-go`），ALPN：`ltmesh/0`
- TLS 1.3，双向认证
- 双方各持有 Ed25519 身份；客户端和服务端都在 TLS 握手中发送证书
- 证书由身份私钥自签；握手完成后用 `VerifyPeerCertificate` 校验证书公钥与预先配置的 64 位十六进制节点公钥一致

## 2. 数据单元

QUIC datagram 的载荷就是一个完整的 IPv4 数据包（原始 IP 头开始，不含任何自定义包头）。本阶段按 IPv4 TUN 使用。

- TUN `IFF_NO_PI`（Linux）/ Wintun layer 3 模式（Windows）读到的就是 IP 包
- 每个 TUN 读包对应一条 QUIC datagram
- 单包不超过 TUN MTU（默认 1200 字节）
- 不对 IP 包做额外加密：QUIC datagram 已在 TLS 1.3 连接内加密
- 不保证 datagram 必达、不重排；由内层 IP/TCP 处理

## 3. 连接流程（P0 起未变）

1. 节点加载/生成 Ed25519 身份。
2. 服务端打开 TUN、配置本地 IP 和对端 `/32` 路由，在配置地址监听 QUIC。
3. 客户端打开 TUN、配置本地 IP 和对端 `/32` 路由，主动连接服务端地址。
4. 双方使用 TLS 1.3 验证对方证书公钥。
5. 客户端打开一个控制流并发送 `LTMESH/0\n`；服务端校验后回复 `OK\n`，然后双方都关闭该控制流。只有双方都通过 TLS 固定密钥校验且控制握手完成，才进入数据面（避免客户端在服务端拒绝其身份时误以为已连接）。
6. 启动 TUN→QUIC 与 QUIC→TUN 两个转发循环。
7. 进程退出/连接关闭时停止转发并关闭 TUN。

## 4. 错误和限制

- 对端公钥不匹配：TLS 握手失败，不建立连接，不进入数据面。Windows 上即使 TUN 已提前创建，退出路径也会结束会话、删除本次创建的地址/路由并关闭适配器。
- Windows 缺少 `wintun.dll`、DLL 路径错误、非管理员或虚拟 IP 非法：在打开 TUN 阶段返回明确错误，不建立链路，也不会修改不属于本进程的适配器或路由。
- 当前只接受一个预设对端和一组 `/32` 虚拟 IPv4 地址；多节点和路由控制留给后续阶段。
- Windows 侧 TUN 的创建需要管理员权限；`--print-key` 不需要。
- 尚无可用的自动发现、NAT 穿越、中继、重放/防滥用控制；不要直接暴露在公网作为通用 VPN 服务。
- Windows 防火墙不由本程序修改；入站 ICMPv4 Echo 是否可达取决于系统防火墙策略。
