# OpenWrt 24.10 / 25.12 安装与运行

**首次加入网络**：安装后登录 LuCI，在 **Network → ltmesh → One-click join** 粘贴管理员提供的 `ltmesh://join?...`，点击 **Import invite and start**。确认后会替换控制面配置并启动或重启核心，现有连接可能中断，节点身份保留。无需预先创建配置，也无需在浏览器输入节点管理 token。操作反馈与排错见第 11 节。

ltmesh 的 OpenWrt 包提供一个节点/网关进程 `/usr/sbin/ltmeshd`、procd 服务和 fw4/nftables LAN 网关后端。管理 UI/API 只监听 loopback；P5C 增加原生 LuCI 页面，由本机 helper 访问 7781 API，页面通过 LuCI 登录在 LAN 访问。桌面/服务器 Linux 继续使用 systemd 和 iptables 网关后端，Windows 行为不变。

## 1. 支持范围与包

| OpenWrt | 包管理器/格式 | 架构 | 包内依赖 |
|---|---|---|---|
| 24.10.x | opkg `.ipk`（gzip tar：`debian-binary` + `control.tar.gz` + `data.tar.gz`） | x86_64（VM 实测）；arm64/armv7 构建配置已支持 | `kmod-tun`, `ip-full`, `firewall4`, `nftables-json`, `uci`, `luci-base`, `rpcd`, `curl` |
| 25.12.x | apk-tools ADB `.apk` | x86_64（VM 实测）；arm64/armv7 构建配置已支持 | 同上 |

OpenWrt 包只包含 `ltmeshd`、procd 服务、网关辅助脚本和 P5C LuCI 文件（菜单/ACL/JS/helper），不打包 control/rendezvous/relay 服务端、Wintun、真实身份、配置、token、日志或状态。`.apk` 未签名，安装必须使用 `apk add --allow-untrusted`（或管理员自行签名/建立信任）。

版本来自仓库根 [`VERSION`](../VERSION)，当前 `0.4.0`，SDK 包版本为 `0.4.0-r1`。

## 2. 使用官方 SDK 构建

需要 Go 1.27 构建静态 `ltmeshd`（`-tags openwrt`），以及官方 OpenWrt SDK 负责 `.ipk`/`.apk` 格式、metadata、control scripts、conffiles 和依赖生成。构建脚本不手工拼装 `.ipk`/`.apk`。

```sh
# 例：OpenWrt 24.10.8 x86_64 SDK；25.12 使用对应 SDK。
sh scripts/build-openwrt.sh \
  --sdk /path/to/openwrt-sdk-24.10.8-x86-64 \
  --version 24.10 --goarch amd64 --arch x86_64 --out dist/openwrt

sh scripts/build-openwrt.sh \
  --sdk /path/to/openwrt-sdk-25.12.7-x86-64 \
  --version 25.12 --goarch amd64 --arch x86_64 --out dist/openwrt
```

产物：

- `dist/openwrt/ltmesh-0.4.0-openwrt-24.10-amd64.ipk`
- `dist/openwrt/ltmesh-0.4.0-openwrt-25.12-amd64.apk`

arm64/armv7 的构建入口相同，传对应 SDK 和 `--goarch arm64 --arch aarch64_generic` 或 `--goarch arm --goarm 7 --arch arm_cortex-a7_neon-vfpv4`。本轮 x86_64 包在真实 VM 验证；arm64/armv7 做了 Go 静态交叉编译验证，未下载对应目标 SDK/VM 生成或实测包，需按目标设备选择正确 SDK 构建。构建脚本默认 `--release 1`；做升级验证可再用 `--release 2 --out <另一目录>` 构建新 release 包。

SDK 构建需要宿主 `grep` 为 GNU grep（OpenWrt 构建系统自带 prereq 检查）；SDK 首次 `make defconfig` 可能编译所选依赖/内核包，耗时较长但最终只复制仓库预编译的静态 `ltmeshd`。`PKG_ARCH`、包依赖和 control scripts 由 SDK 生成，`scripts/build-openwrt.sh` 只注入本地 package Makefile 和预编译二进制。

## 3. 安装后布局

| 路径 | 内容 | 备注 |
|---|---|---|
| `/usr/sbin/ltmeshd` | 核心+管理进程 | 用 `-tags openwrt` 编译，fw4 后端 |
| `/etc/init.d/ltmesh` | procd 服务 | `USE_PROCD=1`；`/etc/rc.d/S95ltmesh` |
| `/usr/lib/ltmesh/ltmesh-run` | procd 包装器 | 启动/崩溃清理、恢复 `ip_forward` |
| `/usr/lib/ltmesh/ltmesh-fw4-setup` | UCI fw4 include 管理 | 只增删 `firewall.ltmesh_*` 两节 |
| `/etc/ltmesh/config.json` | 用户配置 | 包不包含；用户/UI 创建/保存，0600 |
| `/etc/ltmesh/config.example.json` | 示例配置 | 只有占位符，不是真实配置 |
| `/etc/ltmesh/identity.json` | 节点身份 | 包不包含；首次启动由 init 创建，0600，不覆盖已有 |
| `/etc/ltmesh/management.token` | 管理 token | 首次管理启动创建，0600 |
| `/etc/ltmesh/settings.json` | 管理设置 | 例如 Windows 的 `wintun_dll`，OpenWrt 不用 |
| `/etc/ltmesh/fw4-forward.nft`, `fw4-srcnat.nft` | 运行时 nftables include 文件 | 停止/崩溃后变为 inactive 注释；不是包内配置 |
| `/etc/ltmesh/ip_forward.original` | wrapper 记录的原 `ip_forward` | 正常停止/崩溃清理后删除 |
| `/var/run`、`/tmp` | 仅运行时临时文件 | 身份/配置/token 不在 tmpfs 中 |

`/etc` 持久区保存配置、身份和 token；OpenWrt 的 `/var` 可能是 tmpfs，不能把身份/配置放那里。日志走 procd/logd（`logread`），不依赖 systemd/journald。

## 4. 安装、启动、升级、卸载

### 24.10（opkg）

```sh
# 先把 ipk 传到路由器 /tmp
opkg update
opkg install /tmp/ltmesh-0.4.0-r1_x86_64.ipk
```

包安装会安装依赖、启用 `/etc/init.d/ltmesh` 并尝试启动。没有 `/etc/ltmesh/config.json` 时，管理进程仍可启动以便通过 LuCI 导入邀请；核心在配置可用前不会正常运行。检查服务与日志：

```sh
/etc/init.d/ltmesh start
/etc/init.d/ltmesh status
logread -f | grep ltmesh
```

升级使用带新版本/新 release 的 ipk 执行 `opkg install <new.ipk>`；配置、身份、token 不是包内文件，不会被覆盖（状态目录内容保留）。OpenWrt 的默认升级脚本在 `PKG_UPGRADE=1` 时不自动启动服务；升级后若服务未运行，执行 `/etc/init.d/ltmesh start`（或重启路由器）。

卸载：

```sh
/etc/init.d/ltmesh stop
opkg remove ltmesh
# 包管理器/默认 prerm 也会停止并禁用服务。
# 用户配置/身份/token 不会由 opkg 删除；确认不需要后手动删除 /etc/ltmesh。
```

### 25.12（apk-tools，未签名）

```sh
apk update
apk add --allow-untrusted /tmp/ltmesh-0.4.0-r1.apk
```

apk 包未签名；`--allow-untrusted` 是本地测试/自管设备的明确要求。不要在生产设备上全局关闭信任校验；管理员可自行签名并建立信任后再用正常 `apk add`。

升级使用新 release 的 `.apk`：`apk add --allow-untrusted /tmp/ltmesh-<new>.apk`（包管理器按版本替换并运行脚本）；升级后如服务未运行，执行 `/etc/init.d/ltmesh start`（或重启路由器）。

卸载：

```sh
/etc/init.d/ltmesh stop
apk del ltmesh
```

用户创建的 `/etc/ltmesh/config.json`、身份和 token 不在包文件列表，通常会被保留；确认不需要后手动删除 `/etc/ltmesh`。包内的 `config.example.json` 是 conffile，升级/卸载行为由包管理器按 conffile 规则处理。

### 首次配置

1. `cp /etc/ltmesh/config.example.json /etc/ltmesh/config.json` 并用实际 control/relay/公钥替换占位符（配置 JSON 与桌面版相同，支持 control 自动 IP、static peers、services、LAN routes 等），或通过管理 API 写入。
2. 确保配置中的 `lan_interface` 是 OpenWrt 真实、UP、IPv4 的接口（例如 `br-lan` 或独立 LAN 物理口），LAN CIDR 经该接口可达。
3. 设置 `chmod 600 /etc/ltmesh/config.json`。
4. 启动 `/etc/init.d/ltmesh start`；`identity.json` 不存在时 init 自动创建并记录公钥，已有文件不覆盖。`management.token` 也首次创建为 0600。
5. 若要临时验证配置：`/usr/sbin/ltmeshd --check-config --config /etc/ltmesh/config.json --identity /etc/ltmesh/identity.json`。

## 5. procd 行为

- `/etc/init.d/ltmesh`：`USE_PROCD=1`，启动检查 `/usr/sbin/ltmeshd`、wrapper、fw4/nft/uci/ip 命令、`/dev/net/tun` ；若 `/etc/ltmesh/config.json` 已存在则校验它。配置非法、身份创建失败或依赖缺失会阻止实例启动。
- `start`：创建/保留 identity，执行 `--check-config`，再用 procd 启动 `/usr/lib/ltmesh/ltmesh-run`。wrapper 运行 `ltmeshd --manage --manage-auto-restart --config ... --identity ... --manage-state-dir /etc/ltmesh --manage-token-file /etc/ltmesh/management.token --manage-addr 127.0.0.1:7781`。
- `stop`：procd 停止实例；wrapper 转发终止信号、等待 ltmeshd 退出并写 inactive fw4 include、删除 UCI include 节、重载 fw4、恢复 `ip_forward`。`stop` 是显式停止，`--manage-auto-restart` 不会把核心重新拉起。
- `restart`：stop + start。`reload` 定义为完整 stop/start（配置重载落在这个语义），不做运行中热更新。
- `procd` respawn：wrapper 进程异常退出后 procd 重新拉起 wrapper；wrapper 启动前清理上一次残留的 fw4 include、UCI 节、inactive 文件并恢复 `ip_forward`，随后重新配置 fw4。
- manager 的 `--manage-auto-restart`：如果核心因 control 不可用、网络/接口暂未就绪等原因失败，manager 每 3 秒重试启动核心（例如路由器重启时网络接口尚未就绪）；`/etc/init.d/ltmesh stop` 和 API stop 会设置停止标志，不再自动重启。管理 UI/API 在核心重试期间仍可用并显示 `core.last_error`。
- 日志通过 procd stdout/stderr 进入 logd；`logread -f` 可查看。管理日志 ring 仍可用 API 读取和脱敏。

## 6. fw4/nftables 网关后端

桌面/服务器 Linux 的 `internal/gateway/gateway_linux.go` 保留 iptables 实现（build tag `linux && !openwrt`）。OpenWrt 包用 `-tags openwrt` 编译，`internal/gateway/gateway_openwrt.go` 编译为独立后端，不要求 `iptables`。

规则生成和接入方式：

- 使用 UCI firewall include：

```text
config include 'ltmesh_forward'
  option type 'nftables'
  option path '/etc/ltmesh/fw4-forward.nft'
  option position 'chain-prepend'
  option chain 'forward'
config include 'ltmesh_srcnat'
  option type 'nftables'
  option path '/etc/ltmesh/fw4-srcnat.nft'
  option position 'chain-prepend'
  option chain 'srcnat'
```

`ltmesh-fw4-setup ensure` 只增删这两个固定名称的 sections；不触碰用户其他 firewall 规则，也不修改 WAN/default 配置。fw4 会把 include 文件直接插到其真实 `table inet fw4` 的 `forward` 和 `srcnat` 链开头，而不是依赖一个优先级更高、随后被 fw4 forward 策略继续 drop 的独立 base chain。

forward 文件在授权规则之后为每个配置 peer 虚拟 IP 增加 `iifname "ltmesh0" ip saddr <peer>/32 drop` 兜底，防止用户宽松的 zone/forward 策略把 overlay peer 转发到 WAN 或其他未发布网络。对每个 `lan_routes` 的已授权 peer 生成：

```text
iifname "ltmesh0" ip saddr <peer>/32 ip daddr <LAN CIDR> oifname "lan_interface" accept
iifname "lan_interface" ip saddr <LAN CIDR> ip daddr <peer>/32 oifname "ltmesh0" accept
```

`masquerade=true` 的已授权 route/peer 在 `srcnat` include 中生成：

```text
ip saddr <peer>/32 ip daddr <LAN CIDR> oifname "lan_interface" masquerade
```

只有显式 LAN CIDR、授权 peer、lan interface 和 tun 的组合会被接受/NAT；没有 `0.0.0.0/0`、没有对 WAN/默认路由的转发。userspace P3D ACL 仍在写 TUN 前做授权/ingress 检查。

生命周期：

- `Open` 在任何规则前验证 `lan_interface`/IPv4/路由、生成 include 文件前调用 `ltmesh-fw4-setup ensure`，随后写 0600 文件并 `fw4 reload`；仅在存在授权 accept 时按需把 `ip_forward` 从 0 置 1，记录原值。写入/`fw4 reload` 失败会恢复之前文件、转发状态并回滚。
- `Close` 把本实例 include 文件改为 inactive 注释、`fw4 reload`、恢复 `ip_forward`；不清空用户 fw4 规则。若 `fw4 reload` 失败会恢复旧文件并返回错误。
- `fw4 reload`：UCI include 节存在时，fw4 从 include 文件重新生成规则，因此运行中的网关规则不会因 `fw4 reload` 静默丢失。wrapper 启动前/崩溃后删除旧 UCI 节、inactive 文件并 reload，再让核心重新安装。
- wrapper 另外记录/恢复 `ip_forward` 原值（`/etc/ltmesh/ip_forward.original`），确保即使 manager 被 SIGKILL，下一次 wrapper cleanup/启动也能恢复原值；正常 stop 时核心和 wrapper 都清理。
- 不提供 `iptables` 依赖；OpenWrt 包依赖 `firewall4`、`nftables-json`。桌面 Linux iptables 后端和 P3D/P3D.1 行为未改变。

## 7. 管理界面（SSH 隧道）

OpenWrt 节点管理界面仍是内嵌在 `ltmeshd` 的 loopback Web UI/API；P5C 另加原生 LuCI 页面和本机 helper，见第 9 节。SSH 隧道访问旧 loopback UI 的方式仍可用：

```sh
# 在宿主机建立隧道（把 17781 映射到路由器的 127.0.0.1:7781）
ssh -N -L 17781:127.0.0.1:7781 root@<router>

# 另一个终端读取 token（仅 root 可读）
TOKEN=$(ssh root@<router> 'cat /etc/ltmesh/management.token')
curl -H "Authorization: Bearer $TOKEN" http://127.0.0.1:17781/api/status
```

浏览器打开 `http://127.0.0.1:17781/`，输入 token 即可。API 认证、CSRF、无 CORS、CSP、配置备份/原子写、日志脱敏等与 P3E 相同；OpenWrt 管理进程与核心使用同一 `ltmeshd`，token 在 `/etc/ltmesh/management.token`（0600，root-only），`/etc/ltmesh/settings.json` 和日志 ring 也保存在持久区/受限权限下。OpenWrt 上管理 UI 不需要也不依赖 systemd。

## 8. 真实 VM 测试记录

测试环境：BHF-b KVM，OpenWrt 官方 x86/64 ext4 combined 镜像，隔离的 QEMU user-net 和管理 hostfwd；主机侧用 ltmesh control/relay 和 host peer。VM 内测试用的 LAN `veth`/`netns` 和 `socat` 是测试辅助，不是包依赖；生产 OpenWrt 应使用持久 UCI 网络配置的真实 LAN 接口。

已验证：

- **24.10.8**：全新官方镜像 SSH/网络就绪后 `opkg update; opkg install ltmesh...ipk` 成功；依赖解析安装 `kmod-tun`/`ip-full` 等；服务安装并启用；无 config 时明确报错不启动核心；有 config 后首次服务启动自动创建 0600 identity/token；`opkg install --force-reinstall` 更新包时 config/identity hash 保持不变；实际构建 r2 包后 `opkg install` 完成 `0.4.0-r1` → `0.4.0-r2` 版本升级，升级后 config/identity hash 保持，`/etc/init.d/ltmesh start` 可重新拉起核心和网关。直接从运行状态执行 `opkg remove ltmesh` 时，自定义 prerm hook 删除 UCI include、fw4 reload、服务停止并保留用户 config/identity/token。
- **24.10.8 网关/ACL**：OpenWrt 网关 B 作为 control 节点 `.11`，设 LAN 接口 `lan0` 和 LAN 主机 `192.168.2.50`；授权 peer A（`.10`，经 relay）ping/TCP/UDP 到 LAN 主机均成功；未授权 peer C（`.12` 静态本地路由强制）被网关 ACL 拒绝；未发布 `192.168.3.0/24` 目标被拒绝；没有默认路由/公网目标；`masquerade=true` 工作。guest peer 作为客户端访问 host A 的 TCP 9090 服务成功（服务 ACL/返回路径）。
- **24.10.8 fw4**：`fw4 reload` 后 `nft list chain inet fw4 forward` 仍有 ltmesh 规则（4 条）和 srcnat masquerade（1 条），A 的 LAN ping/TCP 继续成功，C 仍被拒绝；UCI 仅 `firewall.ltmesh_forward`/`firewall.ltmesh_srcnat` 两节。
- **24.10.8 生命周期**：`stop` 后 ltmesh0 消失、fw4 forward 规则 0、UCI 两节消失、`ip_forward` 从 1 恢复为 0；`start` 恢复 TUN/规则/ip_forward；重启 VM 后 config/identity hash 不变、服务自动启动；SIGKILL manager 后 wrapper 清理 TUN/规则/UCI 并恢复 `ip_forward`（0），procd 重新拉起 wrapper，核心重新启动；显式 stop 后 `--manage-auto-restart` 不会把核心拉起；manager 在 LAN 接口尚未就绪时（启动竞态）每 3 秒重试，接口出现后自动进 TUN；卸载后 `/usr/sbin/ltmeshd`、init、UCI 节和规则消失，用户 config/identity/token 保留。
- **25.12.7**：官方镜像 `apk update; apk add --allow-untrusted ltmesh...apk` 成功，依赖解析安装；首次启动自动 identity/token；服务/管理 API/SSH 隧道 `curl` status 显示 control/lease、peer relay 路径和 LAN route；A 到 LAN 主机 ping/TCP/UDP 成功、C 未授权和未发布 CIDR 被拒绝；`fw4 reload` 后规则和 A 访问保持；SIGKILL manager 后 wrapper 清理并由 procd 恢复；`stop`/`start` 清理与重建；重启 VM 后 config/identity hash 保持、服务自动启动；`apk del ltmesh` 移除包文件，用户配置/身份/token 保留。25.12 还验证了 `apk add --allow-untrusted` 的未签名流程、r2 包 `apk add` 完成 `0.4.0-r1` → `0.4.0-r2` 升级（config/identity hash 保持），以及直接 `apk del` 时自定义 prerm 删除 UCI include、fw4 无残留规则。
- **跨架构**：`GOOS=linux GOARCH=arm64` 和 `GOARCH=arm GOARM=7` 的 `ltmeshd -tags openwrt` Go 静态编译通过；未下载/运行 arm64/armv7 OpenWrt SDK 或 VM，故未生成/实测对应架构包。
- **单测**：`go test -tags openwrt ./internal/gateway` 覆盖授权 forward/return 规则、peer 来源 DROP 兜底、无默认路由、masquerade/NAT 和不进行 NAT 的 route；`go test ./internal/manage` 覆盖自动重启重试失败核心、显式 stop 后不再重试，以及原有认证/配置/日志/核心管理测试。
- **桌面回归**：P0–P3E `go vet`/`go test`/`-race`、Linux netns 脚本、Linux systemd/Windows 安装脚本和 Windows 交叉编译/单元测试（含 `internal/gateway` OpenWrt-tag 测试）按 README 验证结果保持通过。Linux 桌面 iptables 后端未被 OpenWrt build tag 改变。

## 9. 已知限制

- 配置仍是 JSON（可用管理 UI/API 或 P5C LuCI 的邀请导入）；UCI 配置生成器仍不提供。OpenWrt 上只安装 `ltmeshd`，没有 control/rendezvous/relay 服务端包。
- 25.12 `.apk` 未签名，必须 `--allow-untrusted` 或管理员自签名；生产使用应签名/建立信任。
- 本轮 x86_64 虚拟机实测；arm64/armv7 仅 Go 构建配置/交叉编译验证，未生成或实测对应架构包/VM。
- 需要 `kmod-tun`、`kmod-veth`（仅测试 LAN netns 需要，不是包依赖）、`ip-full`、`firewall4`、`nftables-json`、`uci`；OpenWrt 内核配置须提供 TUN 和所需 netfilter/nftables 模块（依赖包/镜像提供）。
- 不提供 OpenWrt 原生 `iptables` 网关；桌面/服务器 Linux 继续使用 iptables 后端。Windows LAN 网关仍不实现。
- P5C 已加入原生 LuCI 页面（`/www/luci-static/resources/view/ltmesh.js`）、菜单/ACL、本机 helper `/usr/libexec/ltmesh-luci` 和包安装/检查脚本更新。LuCI 浏览器只调用受限 rpcd/file RPC；helper 在本机读取 `/etc/ltmesh/management.token` 调用 7781 API，浏览器不接触 node manage token，不暴露 LAN CGI 代理。邀请导入通过 0600 临时 JSON 文件和 helper 完成，导入后删除。P5C 的 SDK 构建与 VM 验收见第 10 节。
- 不做默认出口/WAN 代理、跨节点路由、服务代理/用户态 TCP 栈、动态热更新、断线重连、账号、云托管、自动升级、移动端；不改变 P0–P3E 的协议、ACL、控制面或安全边界。
- 管理 token 是 root-only 本地凭据；通过 SSH 隧道时不要把 7781 暴露到 WAN。`/etc/ltmesh` 是持久配置区，管理 token/身份/配置必须按 0600 权限保护。

## 10. P5C 原生 LuCI 构建与 VM 验收（2026-12-25）

- 官方 SDK：OpenWrt 24.10.8 x86_64（GCC 13.3.0/musl）与 25.12.7 x86_64（GCC 14.3.0/musl）；分别构建
  `ltmesh-0.4.0-openwrt-24.10-amd64.ipk`（SHA-256 `5117bcdf6b051ece9dc51c51d3608e9876a51711f5782ab2b59af182de9fbae1`）和
  `ltmesh-0.4.0-openwrt-25.12-amd64.apk`（SHA-256 `272d114e505fa4a69478ad284e8eda973808a37914f244d22585f59fff7f8071`）。
- `scripts/check-openwrt-package.py` 对两个包均通过：9/12 个文件、依赖 `kmod-tun ip-full firewall4 nftables-json uci luci-base rpcd curl`、无真实身份/token/日志/密钥。
- 24.10.8 VM：`opkg install` 成功；无 config 时 manager 仍启动并创建 0600 `management.token`（修复 `8f87186`）；LuCI 登录后打开 `/admin/network/ltmesh`，导入邀请无需先有 config；control connected、lease `10.240.0.11`、peer `linux-peer 10.240.0.10 connected path=relay`；页面 Stop/Start 可清理并恢复，日志可见。helper 退出码修复 `566bc10`。
- 25.12.7 VM：`apk add --allow-untrusted` 成功；manager 无 config 启动；LuCI 登录、邀请导入、control connected、lease `10.240.0.10`、Stop/Start 和页面刷新后状态正常。25.12 SDK feeds 对 `openappid`/`knot-resolver`/`snort3`/`gensio` 存在无关递归依赖警告，本地构建移除了这些未使用包的 feed 链接；不影响 ltmesh 包。
- 验证环境为 BHF-b KVM 的隔离 QEMU user-net VM（24.10.8/25.12.7）；VM 网络为测试用静态 `10.0.2.15` 和 hostfwd；未验证真实物理 LAN 网桥。`.apk` 未签名，仍需 `--allow-untrusted` 或管理员自签。
- LuCI 页面提供状态、control/lease、peer/relay、服务/LAN 路由、启停/重启、邀请导入、脱敏日志；页面不再直接暴露 node manage token。Android/iOS 客户端以外的 OpenWrt 节点现在有原生 LuCI 入口。

## 11. P6A 原生 LuCI 操作与验收

- **加入与状态**：邀请输入默认遮挡，导入成功后清空。只有确认才会写入临时文件并调用原 helper。`Request accepted` 或核心 `Running` 不代表已取到租约；稍后点 **Refresh**，核对 **Control & lease** 中的 `Connected`、网络名、IP、剩余秒数和到期时间。刚启动时可能短暂显示 `Disconnected` 或 peer `Offline`。Peer 的 `Path` 是实际路径，`Relay: Allowed` 只表示允许中继。服务和 LAN 路由为只读摘要。
- **操作与日志**：Start / Restart / Stop core 均需确认，仅控制核心，不停止 procd 管理进程。日志区可滚动，最多读取最近 200 条，在管理 API 脱敏基础上再次遮挡邀请、凭据和 64 位十六进制串。**Copy logs** 复制当前显示的文本；浏览器不支持或拒绝剪贴板时会选中文本，需手动复制。对外分享前仍须复查主机名、地址等信息。
- **排错**：未登录时访问 `/cgi-bin/luci/admin/network/ltmesh` 可能返回 403，登录页还可能出现 `uci/get` RPC 拒绝。先登录并刷新；登录后若状态和日志仍不可用，检查 LuCI 会话权限、rpcd、`/etc/init.d/ltmesh status` 与系统日志，不要向 LAN 开放 7781。页面使用原生主题、告警、按钮和确认框，不新增 CGI、ACL 或管理接口。
- **验收范围**：官方 x86_64 SDK 24.10.8 / 25.12.7，使用已配置的 feeds 和 `NO_DEPS=1` 构建静态节点包（不重编依赖；运行依赖在 VM 内由包管理器安装）。`scripts/check-openwrt-package.py` 校验通过，IPK 9 个文件、APK 12 个文件；两个隔离 QEMU/KVM 实例均安装成功，安装后的视图与源码 SHA-256 一致。Chrome/Playwright 使用原生 Bootstrap 浅色与暗色、1440 和 390 像素宽度，无横向溢出。验证了无效输入、邀请确认及取消、隔离 control 租约、双向 peer 的 relay 路径、启停重启、刷新、滚动及复制脱敏日志。两版仅登录前观察到上述 403 和 RPC 拒绝；登录后未观察到页面异常。服务和 LAN 路由本次仅检查空态；未复测真实 LAN 转发、其他主题或 ARM 设备。
