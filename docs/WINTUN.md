# Windows TUN（Wintun）接入与许可证说明

本文件记录 ltmesh P1 接入 Wintun 时核对的官方材料、仓库的许可证边界以及当前环境的验证情况。它不是法律意见。

## 1. 官方材料与许可证事实

核对日期：2026-12-22。

- 官方站点：<https://www.wintun.net/>
- 官方文档/README：<https://git.zx2c4.com/wintun/plain/README.md>
- 官方源码仓库：<https://git.zx2c4.com/wintun>
- 本轮核对和使用的发布版本：**Wintun 0.14.1**
- 官方下载包：<https://www.wintun.net/builds/wintun-0.14.1.zip>
  - SHA-256：`07c256185d6ee3652e09fa55c0b673e2624b565e02c4b9091c79ca7d2f24ef51`
  - 包内包含 `wintun/bin/{amd64,x86,arm64,arm}/wintun.dll`、`wintun/include/wintun.h`、`wintun/LICENSE.txt` 和 `wintun/README.md`。

官方材料中的许可证陈述：

- 官网与官方 README 说明 Wintun **源码**采用 **GPL-2.0**。
- 官方发布包中的 `wintun.h` 文件头标注 `SPDX-License-Identifier: GPL-2.0 OR MIT`。
- 官方发布包中的预编译、已签名 `wintun.dll` 随附的 `wintun/LICENSE.txt` 标题为 **“Prebuilt Binaries License”**，并非 GPL-2.0 全文；它包含使用及再分发限制，官方站点也说明预编译 DLL 的许可证与源码 GPL-2.0 不同。具体条款以官方 ZIP 内 `LICENSE.txt` 原文为准。
- 上述是官方公开材料陈述的事实。GPL-2.0 与 Prebuilt Binaries License 对具体分发方式的适用性、合规义务需要由项目方自行评估或咨询专业意见。

## 2. ltmesh 当前的处理方式

- 本仓库、提交、Release 和安装包**不包含** `wintun.dll`、`wintun.h`、Wintun 源码、官方 ZIP，也不包含从这些文件中复制出来的实现代码。
- `internal/wintun` 只通过 Windows API 动态加载用户运行环境中已有的 `wintun.dll`，使用 `syscall.NewLazyDLL`/`NewProc` 解析公开导出的 Wintun API：
  `WintunCreateAdapter`、`WintunOpenAdapter`、`WintunCloseAdapter`、`WintunGetAdapterLUID`、`WintunGetRunningDriverVersion`、`WintunStartSession`、`WintunEndSession`、`WintunGetReadWaitEvent`、`WintunReceivePacket`、`WintunReleaseReceivePacket`、`WintunAllocateSendPacket`、`WintunSendPacket`。
- 该封装只依据公开文档、公开协议说明和公开头文件中的函数签名独立编写；没有复制或移植 Wintun、WireGuard 或既有项目的源码。
- ltmesh 不下载、不解压、不复制、不部署 `wintun.dll` 文件。`--wintun-dll` 只读取一个已存在的本地 DLL 文件；未指定时依次查找可执行文件同目录和 `%SystemRoot%\System32`。调用公开的 Wintun API 创建适配器时，驱动加载由用户提供的官方 DLL 按其自身机制完成，不属于 ltmesh 的分发行为。
- ltmesh 不调用 `WintunDeleteDriver`，只结束自己的会话并关闭**由本进程创建**的 Wintun 适配器。
- 缺省 DLL 的来源与合规由部署者负责。测试用的官方 0.14.1 amd64 DLL 只放在临时目录，验证后已删除，没有进入版本库。

## 3. 未来随产品分发 DLL 的前置条件

本轮**不分发** `wintun.dll`。如果项目方未来希望随产品、安装包或 Release 一起提供该 DLL，必须先由项目方完成许可证评估并作出决定，至少包括：

- 源码 GPL-2.0 的相关义务是否适用于拟定的组合/分发方式；
- 官方 ZIP 中预编译 DLL 的 Prebuilt Binaries License（与源码 GPL-2.0 不同）的再分发条件、随附声明和许可文本要求；
- 是否需要另行获得授权；
- 如何在不改变本项目 MITNC-1.0 主许可证的前提下完成第三方声明与合规。

在这些评估完成前，不应把 `wintun.dll` 放进仓库、Release 或安装包。ltmesh 不擅自变更主许可证，也不对 Wintun 的许可兼容性作法律判断。

## 4. 用户/部署者放置 DLL 的方式

1. 从官方地址下载 Wintun 0.14.1 ZIP，自行核对上文的 SHA-256。
2. 选择与进程架构一致的 DLL；`amd64` 的 ltmeshd 使用 `wintun/bin/amd64/wintun.dll`。
3. 任选一种方式提供：
   - 放到 `ltmeshd.exe` 同目录；
   - 放到 `%SystemRoot%\System32\wintun.dll`；
   - 启动时传入 `--wintun-dll <路径>`。
4. 在“以管理员身份运行”的 PowerShell 中启动 ltmeshd（创建适配器、配置地址/路由和修改 MTU 需要管理员权限）。`--print-key` 不需要 TUN 或管理员权限。
5. 不要把 `wintun.dll` 提交到版本库。测试结束后清理临时 DLL 副本。

Windows 防火墙策略不在 ltmesh 的修改范围内。若 Linux 侧无法 ping 通 Windows 的虚拟 IP，需要由用户按 Windows 防火墙策略允许该虚拟适配器上的入站 ICMPv4 Echo。

## 5. 本轮验证记录

验证日期：2026-12-22。

- **Windows 主机 BHF（当前会话为普通权限，medium integrity）**
  - Go 1.27.5 临时工具链：`go vet ./...` 通过，`go test ./...` 通过（包含 `internal/wintun`、`internal/tun`、`internal/tunnel`、`internal/identity` 的 Windows 构建）。
  - 使用官方 Wintun 0.14.1 `amd64/wintun.dll` 临时副本运行 `ltmeshd.exe`：DLL 加载和公开 API 解析成功；因会话未提升为管理员，`WintunCreateAdapter` 返回 `Access is denied.`，程序输出管理员权限提示并以非零状态退出。未创建适配器、未修改路由。
  - 非管理员 `--print-key` 成功；缺少 DLL、显式 DLL 路径不存在、非法虚拟 IP 等错误路径均返回了明确错误。
  - **未在本机执行**：创建 Wintun 适配器、配置虚拟 IP/路由/MTU、Linux 与 Windows 之间的真实双向 ping 和 1172 字节 payload ping。阻塞原因：当前 Windows 会话没有管理员权限，无法完成创建适配器和配置系统网络所需的 UAC 提升。需要在管理员 PowerShell 中按 README 示例人工验证。
- **Linux 主机 BHF-b（root，Go 1.27.0）**
  - `go vet ./...`、`go test ./...`、`GOOS=windows GOARCH=amd64 go build ./cmd/ltmeshd` 通过。
  - `scripts/demo-netns.sh` 双 netns 回归通过：A→B、B→A 双向 ping 成功，1172 字节（1200 字节 IP 包）ping 成功。该验证覆盖 Linux TUN 与 P0 协议，不包含 Windows 适配器。
