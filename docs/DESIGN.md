# ltmesh 设计（P0）

## 1. 目标

做一个独立实现的 P2P 组网：设备间直接建立加密链路，把原始 IP 包送入虚拟网卡，让上层应用像在同一局域网/虚拟网络中一样通信。

P0 只验证最关键的一条链路：

```text
应用 --(IP)--> Linux TUN A --(noise-free raw IP)--> QUIC datagram --> QUIC/TLS 1.3 --> B TUN --(IP)--> 应用
```

## 2. 身份与信任

- 节点身份是 Ed25519 密钥对；公钥的 64 位小写十六进制作为节点 ID。
- 身份文件为 JSON，权限 0600；首次运行自动生成。
- TLS 证书使用同一 Ed25519 密钥自签，证书仅用于 TLS 握手中的密钥证明，不作为 X.509 公钥基础设施信任链。
- 双方都预先配置对端公钥（`--peer-key`）。TLS 握手必须验证：
  - 对端证书公钥与配置的公钥字节完全相等；
  - 证书自签名有效且在有效期内；
  - TLS 1.3 CertificateVerify 证明对端持有私钥。
- 第一版每个连接只接受一个配置的对端公钥；拒绝其他任何公钥。

## 3. 传输

- 使用 `quic-go`，ALPN 固定为 `ltmesh/0`。
- TLS 最小版本 1.3；使用自签 Ed25519 证书和 `VerifyPeerCertificate` 固定公钥。
- QUIC 使用 datagram 扩展承载完整 IP 包；不在 P0 实现自定义重传，IP 本身允许丢包，内层 TCP 自行重传。
- 控制信息通过 QUIC 连接/TLS 完成；P0 不引入独立控制流协议，后续版本再定义握手和路由控制流。
- KeepAlive 10s，MaxIdle 60s。

## 4. TUN 数据面

- Linux：打开 `/dev/net/tun`，`IFF_TUN|IFF_NO_PI`，默认名 `ltmesh0`。
- 配置：
  - `ip link set dev ltmesh0 mtu 1200`
  - `ip addr replace <local-ip>/32 dev ltmesh0`
  - `ip link set dev ltmesh0 up`
  - `ip route replace <peer-ip>/32 dev ltmesh0`
- 从 TUN 读取的每个 IP 包作为一条 QUIC datagram 发往对端；收到的 datagram 原样写入 TUN。
- 关闭时删除对端 /32 路由并关闭 TUN fd。
- TUN MTU 默认 1200，给 QUIC datagram 封装和未来扩展留出余量；后续可做路径 MTU 探测。

## 5. 生命周期

- 服务端先创建 TUN，再监听 UDP 端口，接受一个通过公钥校验的 QUIC 连接。
- 客户端先创建 TUN，再主动连接服务端；连接成功后才开始转发。
- 连接错误或退出信号时关闭 TUN/QUIC，清理路由。
- P0 不做自动重连；重连和路由更新放到 P1。

## 6. 平台

- **Linux**：本轮实现 TUN、路由、直接链路和 netns 演示。
- **Windows**：目标是 Wintun；在 P0 仅保留构建占位并在使用 TUN 时返回明确错误。Wintun 的许可证、DLL 分发和驱动安装必须在接入前审查；不能因为主项目使用 MITNC 就默认兼容。
- macOS、iOS、Android、macOS 不在 P0。

## 7. 后续路线

- P1：自建 rendezvous、UDP 打洞、中继回退；中继端到端不可读；Windows Wintun 接入。
- P2：多节点、自动虚拟 IP 分配、断线重连、设备白名单/权限、服务发布、LAN 网关、CLI 状态管理。
- 之后再考虑 GUI、移动端、账号体系和运维部署。

## 8. 安全边界

- 不自行实现密码学原语；使用 Go 标准库 Ed25519/X.509/TLS 1.3 和 `quic-go`。
- P0 无中心发现服务，无元数据保护承诺；未来 rendezvous/relay 必须防止未授权注册与流量读取。
- P0 只转发本机 TUN 发出的包，不做 NAT/转发到外部局域网。
