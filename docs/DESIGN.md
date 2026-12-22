# ltmesh 设计（P0/P1）

## 1. 目标

做一个独立实现的 P2P 组网：设备间直接建立加密链路，把原始 IP 包送入虚拟网卡，让上层应用像在同一局域网/虚拟网络中一样通信。

P1 在 P0 的最小链路上增加 Windows TUN 后端：

```text
Linux/Windows 应用 --(IP)--> TUN --(raw IP)--> QUIC datagram --> QUIC/TLS 1.3 --> 对端 TUN --(IP)--> 应用
```

Linux 使用 `/dev/net/tun`，Windows 使用用户提供的 `wintun.dll`。当前仍是单对端、手工配置公钥与虚拟 IP 的直连，不包含发现、打洞和中继。

## 2. 身份与信任

- 节点身份是 Ed25519 密钥对；公钥的 64 位小写十六进制作为节点 ID。
- 身份文件为 JSON，权限 0600；首次运行自动生成。
- TLS 证书使用同一 Ed25519 密钥自签，证书仅用于 TLS 握手中的密钥证明，不作为 X.509 公钥基础设施信任链。
- 双方都预先配置对端公钥（`--peer-key`）。TLS 握手必须验证：
  - 对端证书公钥与配置的公钥字节完全相等；
  - 证书自签名有效且在有效期内；
  - TLS 1.3 CertificateVerify 证明对端持有私钥。
- 每个连接只接受一个配置的对端公钥；拒绝其他任何公钥。

## 3. 传输

- 使用 `quic-go`，ALPN 固定为 `ltmesh/0`。
- TLS 最小版本 1.3；使用自签 Ed25519 证书和 `VerifyPeerCertificate` 固定公钥。
- QUIC 使用 datagram 扩展承载完整 IP 包；IP 本身允许丢包，内层 TCP 自行重传。MTU 默认 1200，为 datagram 封装留出余量。
- 连接建立后，客户端打开一个控制流发送 `LTMESH/0\n`；服务端校验后回复 `OK\n`，随后关闭控制流并进入数据面。该控制握手从 P0 起就存在，P1 未修改其字节格式。
- KeepAlive 10s，MaxIdle 60s。

## 4. TUN 数据面

### 4.1 通用行为

- 从 TUN 读取的每个 IP 包作为一条 QUIC datagram 发送；收到的 datagram 原样写入 TUN。
- Windows 和 Linux 都按 IPv4 `/32` 虚拟地址、对端 `/32` 路由配置，MTU 默认 1200；本阶段不支持 IPv6 地址配置。
- 关闭时停止转发、结束 QUIC 连接并清理 TUN/路由。命令入口在 `main` 的 `run()` 中使用 defer，确保在 TUN 已创建后即使拨号、监听或接受连接失败也会关闭 TUN 并清理。

### 4.2 Linux（保持 P0 行为）

- 打开 `/dev/net/tun`，`IFF_TUN|IFF_NO_PI`，默认名 `ltmesh0`。
- 使用 `ip` 配置：
  - `ip link set dev ltmesh0 mtu 1200`
  - `ip addr replace <local-ip>/32 dev ltmesh0`
  - `ip link set dev ltmesh0 up`
  - `ip route replace <peer-ip>/32 dev ltmesh0`
- 关闭时删除本进程配置的对端 `/32` 路由并关闭 fd。Linux 实现文件 `internal/tun/tun_linux.go` 未因 P1 改动。

### 4.3 Windows（Wintun）

分层：

```text
cmd/ltmeshd
  -> internal/tun (Device 接口、Windows 生命周期与 IP 配置)
       -> internal/wintun (DLL 路径解析、动态加载、Adapter/Session 封装)
       -> iphlpapi.dll (Windows IP Helper API)
       -> 用户提供的 wintun.dll (通过公开导出函数，GetProcAddress 动态解析)
```

- **DLL 加载**：`internal/wintun` 用 `syscall.NewLazyDLL` 加载绝对路径，再通过 `NewProc` 按名称解析公开 API。未复制头文件或源码，仓库不含 DLL。`--wintun-dll` 优先；未指定时查找可执行文件同目录，再查找 `%SystemRoot%\System32`。所有公开 API 解析成功后才开始创建适配器。
- **适配器生命周期**：用 `WintunCreateAdapter` 创建本进程独占的新适配器，池名为 `ltmesh`，适配器别名来自 `--tun`（默认 `ltmesh0`）。不会打开、修改或删除其他进程已有的适配器；如名称冲突则报错退出。关闭时对本次创建的适配器调用 `WintunCloseAdapter`。不调用 `WintunDeleteDriver`，因为驱动可能被其他程序共享。
- **地址、路由和 MTU**：用 `WintunGetAdapterLUID` 获取接口 LUID，再通过 IP Helper API 配置活动（非持久）状态：
  - `GetIpInterfaceEntry` / `SetIpInterfaceEntry` 设置 IPv4 接口 MTU；
  - `CreateUnicastIpAddressEntry` 添加本地 `/32` 虚拟地址，并设置手动来源和 Windows 10+ 的 optimistic DAD 状态；
  - `CreateIpForwardEntry2` 添加对端 `/32` on-link 路由（下一跳为 `0.0.0.0`）。
  这些条目不是永久路由；关闭时按相反顺序删除对端路由、虚拟地址。若创建中途失败，也走同一清理路径并关闭适配器。
- **会话与缓冲区**：启动 4 MiB ring 的 Wintun session。接收使用 `WintunReceivePacket` 并在处理后始终调用 `WintunReleaseReceivePacket`；接收缓冲区不足、长度为零、空指针或错误路径都不会泄漏 ring packet 或 panic。发送使用 `WintunAllocateSendPacket` 拷贝数据后调用 `WintunSendPacket`（由发送调用释放缓冲区）；ring 满时按 Wintun 文档建议丢弃该包，不终止守护进程。
- **读取等待与并发**：读路径在 `ERROR_NO_MORE_ITEMS` 时等待 `WintunGetReadWaitEvent` 返回的事件，每次最多等待 100ms 并检查关闭状态；关闭会话会先阻止新等待，并等待正在等待的读操作观察到关闭状态后再调用 `WintunEndSession`，避免使用已销毁的 event。会话的 ring 操作由互斥锁串行化；跨 ring 的数据拷贝通过 `RtlMoveMemory` 完成，不在 Go 中解引用 DLL 返回的裸指针。
- **权限**：创建适配器和修改 IP 配置需要管理员权限。`WintunCreateAdapter` 或 IP Helper 返回 `ERROR_ACCESS_DENIED` 时，错误包含“以管理员身份运行 / Run as administrator”提示。`--print-key` 在这些步骤之前返回，不需要管理员权限。
- **日志**：启动日志包含 TUN 名、本地/对端虚拟 IP、MTU；Windows 额外输出 DLL 路径、当前运行驱动的原始版本号（十六进制）和适配器 LUID。日志不输出私钥。
- **防火墙**：ltmesh 不修改 Windows 防火墙。跨平台入站 ping 需要测试环境允许虚拟适配器上的 ICMPv4 Echo。

许可证边界详见 [`docs/WINTUN.md`](WINTUN.md)。

## 5. 生命周期

- 服务端先创建 TUN，再监听 UDP 端口并等待一个通过公钥校验的 QUIC 连接。
- 客户端先创建 TUN，再主动连接服务端；控制握手完成后才开始转发。
- 连接或握手失败、收到中断信号、转发循环退出时，统一通过 defer 关闭 QUIC 连接、监听器和 TUN。Windows 清理顺序为：结束 Wintun session → 删除对端 `/32` 路由 → 删除虚拟 `/32` 地址 → 关闭 Wintun 适配器。
- 不自动重连，不保留持久路由或适配器。

## 6. 平台

- **Linux**：P0 已实现 TUN、路由、直连连路和 netns 演示；P1 保持兼容。
- **Windows 10/11 amd64**：P1 通过用户提供的 Wintun DLL 实现 TUN；驱动和 DLL 的许可、放置由部署者处理。Windows 7/8 等旧系统未作为本轮验证目标。
- macOS、iOS、Android 不在当前阶段。

## 7. 后续路线

- **P2（下一步）**：自建 rendezvous、UDP 打洞、NAT 穿透与中继回退；继续保证中继端不可读取端到端内容。
- 后续再考虑多节点、自动虚拟 IP 分配、断线重连、设备白名单/权限、服务发布、LAN 网关、CLI 状态管理、GUI 和移动端。

## 8. 安全边界

- 不自行实现密码学原语；使用 Go 标准库 Ed25519/X.509/TLS 1.3 和 `quic-go`。
- 当前无中心发现服务，无元数据保护承诺；未来 rendezvous/relay 必须防止未授权注册与流量读取。
- 只转发本机 TUN 发出的包，不做 NAT/转发到外部局域网。
- Wintun 是外部可选运行依赖；仓库不分发 DLL，不调用会删除共享驱动的 API；测试临时 DLL 和身份文件在验证后删除。
