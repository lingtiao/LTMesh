# ltmesh 部署、管理界面与安装包（P3E / P4A）

本文覆盖本地管理界面、配置/状态目录、Linux systemd、Windows 登录任务、OpenWrt procd/fw4 和发布包。核心协议与安全边界见 [`DESIGN.md`](DESIGN.md)、[`PROTOCOL.md`](PROTOCOL.md) 和 [`WINTUN.md`](WINTUN.md)。

**P6 节点界面**：登录后在 Overview 启停核心，Status 查看租约，Peers、Services 和 LAN routes 分别查看实际状态。One-click join 会替换配置并启动或重启核心，请先核对来源。Configuration 默认使用表单；编辑高级 JSON 后请先应用到表单，校验后再保存。已导入的邀请不会回填到 JSON 编辑器，不能把该文本当成完整凭据备份。Logs 可过滤、限制条数和复制；非安全上下文可能需要手动选择复制。见[界面规范](UI.md)。

## 1. 构建与发布包

要求 Go 1.27.0；不要求 CGO。仓库根目录的 `VERSION` 是唯一版本来源（当前 `0.4.0`），构建脚本把它注入 `internal/version.Version`。

```sh
sh scripts/build-release.sh
```

生成：

- `dist/ltmesh-<version>-linux-amd64.tar.gz`
- `dist/ltmesh-<version>-windows-amd64.zip`

脚本使用 `CGO_ENABLED=0`、`-trimpath -buildvcs=false`，并调用 `scripts/check-release.py` 检查包内容。发布包**不包含** `wintun.dll`、`config.json`、身份/私钥、管理 token、日志、状态、测试二进制或测试 key。

Linux tar.gz 内容顶层为 `ltmesh-<version>-linux-amd64/`：

```text
bin/ltmeshd, ltmesh-server, ltmesh-relay, ltmesh-control
share/ltmesh/ltmesh.service
share/ltmesh/ltmesh@.service        # 多网络实例模板单元（ltmesh@<net>.service）
share/ltmesh/ltmesh-networks.sh     # 多网络实例管理脚本（安装为 /usr/bin/ltmesh-networks）
share/ltmesh/install.sh
share/ltmesh/uninstall.sh
config.example.json
VERSION, README.md, LICENSE, THIRD_PARTY_NOTICES.md, docs/DEPLOYMENT.md
```

Windows zip 内容顶层为 `ltmesh-<version>-windows-amd64/`：

```text
bin/ltmeshd.exe, ltmesh-server.exe, ltmesh-relay.exe, ltmesh-control.exe
install.ps1
uninstall.ps1
ltmesh-networks.ps1               # 多网络实例管理脚本（安装到 %ProgramFiles%\ltmesh）
config.example.json
VERSION, README.md, LICENSE, THIRD_PARTY_NOTICES.md, docs/DEPLOYMENT.md
```

## 2. 直接运行管理界面（Linux/Windows 通用）

```sh
ltmeshd --manage \
  --config /path/config.json \
  --identity /path/identity.json \
  --wintun-dll /path/wintun.dll        # Windows 可选
```

管理服务默认只监听 `127.0.0.1:7781`，并自动尝试启动配置有效的核心；配置缺失/无效时管理 API/UI 仍可用，并在状态中显示错误。`--manage-addr` 只接受 loopback 地址；`--manage-no-auto-start` 可禁止自动启动核心。

浏览器打开 <http://127.0.0.1:7781/>，输入管理 token。token 首次启动随机生成，默认在 `<state-dir>/management.token`（`--manage-token-file` 可覆盖），权限 0600；不会显示在 API、HTML、日志或 URL 中。token 属于本地管理员凭据，不要分享或提交到版本库。

管理 API 使用 `Authorization: Bearer <token>`；所有写请求还要求 `X-LTmesh-CSRF: 1` 和同源检查。停止/重启核心和配置回滚需要显式确认头。API 详见 [`PROTOCOL.md`](PROTOCOL.md) 第 14 节。不要用反向代理把管理端口暴露到公网。

常用参数：

- `--manage-state-dir DIR`：token、`settings.json` 等管理状态；默认配置文件所在目录。
- `--manage-token-file FILE`：显式 token 文件。
- `--manage-log-file FILE`：额外写 0600、2 MiB 上限、2 个轮转备份的脱敏日志；Linux systemd 默认不用文件，走 journald。
- `--manage-no-auto-start`：只启动管理界面，核心由状态页启动。

核心停止、重启、管理器退出都使用原有 context 取消路径等待核心完成 TUN、peer 路由、LAN 网关 iptables/NAT、`ip_forward` 和 peer/control 资源清理；不会只杀进程留下半套网络状态（Windows 安装/卸载脚本也先请求 `/api/core/stop`）。核心运行时的 TUN 名称、MTU、网关等仍由节点 JSON 配置决定。

## 3. 目录与权限

| 内容 | Linux 安装布局 | Windows 安装布局 | 权限/说明 |
|---|---|---|---|
| 二进制 | `/usr/bin/ltmeshd` 等 | `%ProgramFiles%\ltmesh` | 可执行 |
| 节点配置 | `/etc/ltmesh/config.json`（示例 `config.example.json`） | `%ProgramData%\ltmesh\config.json`（示例 `config.example.json`） | 保存后 0600（Linux）；严格 JSON，未知字段拒绝 |
| 身份 | `/var/lib/ltmesh/identity.json` | `%ProgramData%\ltmesh\state\identity.json` | 0600；只在不存在时由安装器/首次 `--identity` 创建，绝不由管理 API 覆盖 |
| 管理 token | `/var/lib/ltmesh/management.token` | `%ProgramData%\ltmesh\state\management.token` | 0600；随机生成；仅管理员/root 可读 |
| 管理 settings | `/var/lib/ltmesh/settings.json` | `%ProgramData%\ltmesh\state\settings.json` | 0600；保存 `wintun_dll` |
| 日志 | journald（默认）或 `--manage-log-file` | `%ProgramData%\ltmesh\state\logs\ltmeshd.log` | 0600；轮转；脱敏 |
| 核心身份/状态 | `/var/lib/ltmesh` | `%ProgramData%\ltmesh\state` | 0700/受限 ACL |
| systemd unit | `/lib/systemd/system/ltmesh.service` | 不适用 | root/CAP_NET_ADMIN 说明见下 |
| 文档 | `/usr/share/doc/ltmesh` | `%ProgramFiles%\ltmesh\docs` | README/LICENSE/THIRD_PARTY/DEPLOYMENT |

管理界面只显示身份**路径和公钥**，不提供身份写入/覆盖 API。安装器在身份文件不存在时创建它，已有文件原样保留。`config.example.json` 只含占位符，不是可直接运行的配置；在页面保存后才会生成真实 `config.json`（并保留上一份 `.bak`）。

## 4. Linux 安装/systemd

```sh
tar xzf ltmesh-0.4.0-linux-amd64.tar.gz
cd ltmesh-0.4.0-linux-amd64
sudo ./share/ltmesh/install.sh
```

安装脚本：

- 复制二进制到 `/usr/bin`、文档到 `/usr/share/doc/ltmesh`、systemd unit 到 `/lib/systemd/system/ltmesh.service`；另安装模板单元 `/lib/systemd/system/ltmesh@.service` 和多网络脚本 `/usr/bin/ltmesh-networks`（源文件缺失时跳过）；
- 创建 `/etc/ltmesh`（0750）、`/var/lib/ltmesh`（0700）；
- 复制示例配置，不覆盖已有 `config.example.json`；不创建 `config.json`；
- 只在 `/var/lib/ltmesh/identity.json` 不存在时执行 `ltmeshd --identity ... --print-key` 创建身份（不覆盖已有身份）；
- systemd 可用时 `daemon-reload`、`enable`、`restart ltmesh.service`，否则提示；`--no-systemd` 跳过 systemctl。

systemd unit `ltmesh.service` 以 `User=root`、`UMask=0077`、`NoNewPrivileges=true`、`PrivateTmp=true`、`ProtectHome=true`、`ProtectSystem=yes` 运行：

```text
ExecStart=/usr/bin/ltmeshd --manage \
  --config /etc/ltmesh/config.json \
  --identity /var/lib/ltmesh/identity.json \
  --manage-state-dir /var/lib/ltmesh \
  --manage-addr 127.0.0.1:7781
```

为什么需要 root/CAP_NET_ADMIN：创建 Linux TUN、设置 peer/LAN 路由、修改 `/proc/sys/net/ipv4/ip_forward`、安装自己的 iptables FORWARD/POSTROUTING 规则。没有权限时核心启动会明确失败，状态页/日志会显示错误，管理 API 仍可用。若管理员选择以专用用户运行，需要给它 `/dev/net/tun` 访问、`CAP_NET_ADMIN`（以及写入 ip_forward/iptables 所需权限），并保证 `/etc/ltmesh`、`/var/lib/ltmesh` 对该用户可写；不要放宽 token 文件给无权限用户。

常用命令：

```sh
sudo systemctl status ltmesh
sudo journalctl -u ltmesh -f
# 查看 token（仅管理员）后打开 http://127.0.0.1:7781/
sudo cat /var/lib/ltmesh/management.token
```

停止/重启用 systemctl 或页面操作；systemd 发 SIGTERM 时管理进程会取消核心 context 并等待现有清理。卸载：

```sh
sudo ./share/ltmesh/uninstall.sh            # 删除二进制、unit、文档；保留配置/身份/状态/token/日志
sudo ./share/ltmesh/uninstall.sh --purge    # 额外删除 /etc/ltmesh 与 /var/lib/ltmesh
```

隔离验证或非系统安装：`./share/ltmesh/install.sh --prefix /tmp/root --no-systemd`，再用同前缀 `uninstall.sh`，不会触碰宿主 `/usr` 或 systemd。脚本不修改 WAN 默认路由，也不删除用户自有防火墙规则；核心退出只删除自己的 `LTM3D-*` 链/跳转并恢复 `ip_forward`。

多网络实例（同一主机运行多个网络）：`ltmesh@<net>.service` 模板单元使用 `/etc/ltmesh/networks/<net>.json`、`/etc/ltmesh/networks/<net>.env`（`LTMESH_MANAGE_ADDR`）、`/var/lib/ltmesh/networks/<net>/identity.json` 和同名状态目录。用 `ltmesh-networks add <net> <config.json>` 创建并启动，`ltmesh-networks list|start|stop|restart|remove|status` 管理；每个实例的 config 必须使用不同的 `tun` 名称。单实例 `ltmesh.service` 不受影响。详见 [`USAGE.md`](USAGE.md) 第 5.1 节。

## 5. Windows 安装/后台运行

在**管理员 PowerShell** 中：

```powershell
Expand-Archive ltmesh-0.4.0-windows-amd64.zip
cd ltmesh-0.4.0-windows-amd64
.\install.ps1 -WintunDll 'C:\ProgramData\ltmesh\wintun.dll' -StartNow
```

安装脚本：

- 复制 exe/文档到 `%ProgramFiles%\ltmesh`；
- 创建 `%ProgramData%\ltmesh`、受限 `%ProgramData%\ltmesh\state`（ACL 仅 Administrators/SYSTEM）、`state\logs`；
- 只在 `state\identity.json` 不存在时创建身份并打印公钥；
- 复制示例配置，不创建/覆盖真实 `config.json`；
- 如果传入 `-WintunDll`，写入 `state\settings.json`；**不复制、不打包 DLL**；
- 注册 `ltmesh Management` Scheduled Task：当前用户登录时以最高权限（管理员）启动 `ltmeshd.exe --manage ... --manage-addr 127.0.0.1:7781 --manage-log-file ...`；创建 Start Menu 的 `ltmesh Management.url`；
- 不在管理员权限或需要管理员的操作会明确报错。

本阶段**没有原生 Windows Service 或系统托盘程序**；后台方式是上述最高权限 logon Scheduled Task，管理界面/API 由该进程提供，浏览器访问 loopback。注销会结束任务；Windows 的 TUN/Wintun 仍需要管理员权限和用户提供的 `wintun.dll`。TUN 适配器由核心在启动时创建、在 API 停止/重启/退出清理时删除；不要直接强杀进程后期待清理。

管理 token 在 `%ProgramData%\ltmesh\state\management.token`（仅管理员/SYSTEM 可读）。打开 <http://127.0.0.1:7781/> 输入 token；如需手工前台运行：

```powershell
ltmeshd.exe --manage --config "$env:ProgramData\ltmesh\config.json" --identity "$env:ProgramData\ltmesh\state\identity.json" --manage-state-dir "$env:ProgramData\ltmesh\state" --manage-log-file "$env:ProgramData\ltmesh\state\logs\ltmeshd.log"
```

卸载（管理员）：

```powershell
.\uninstall.ps1            # 停止核心/任务、删除程序/任务/快捷方式；保留配置/身份/状态
.\uninstall.ps1 -Purge     # 额外删除 ProgramData 下 ltmesh 配置/状态/日志/token
```

卸载脚本先尝试调用本地 `/api/core/stop` 以便核心执行 TUN/路由清理，然后停止任务/进程。`wintun.dll` 若在安装目录由用户自行放置，卸载不会删除它（包从未安装该文件）。

## 6. 管理页面与配置操作

- **Status**：identity/name/public key/virtual IP、control/lease/剩余 TTL、核心运行/启动时间/最后操作/最后错误、每个 peer 的 direct/relay/离线、连接状态、TX/RX 包/字节/丢包、当前 services、LAN routes、未知目的丢弃。
- **Configuration**：control/static 模式、control/rendezvous/relay/TUN/MTU/UDP/超时、peer 表、services、LAN routes 和 allowed_peers 多选、高级 JSON、校验、保存、恢复上一备份、Windows Wintun DLL 设置。保存需要页面确认；运行中的核心不会自动热加载新配置，保存后页面会提示 `restart_required`，用 Restart core 应用。配置未知字段/非法值由严格解析拒绝，旧文件和 `.bak` 保留。危险操作（停止/重启核心、恢复备份）有确认框和 API 确认头。
- **Logs**：按级别和有限行数读取脱敏日志；刷新/自动刷新。日志不包含 token、私钥、E2E/session key、载荷或 HTTP 认证头。
- 浏览器只从 loopback 请求 API；token 存 `sessionStorage`，不会放进 URL。不要把端口/反向代理暴露到公网；本阶段不提供远程管理。
- 当前管理 API 只控制一个本地核心（节点配置），不管理 control/relay/rendezvous 服务端；服务端仍按 README 的 CLI 方式部署。

## 7. 测试与当前限制

- Linux P3E 集成脚本 `scripts/demo-manage-netns.sh`：隔离 netns 中启动 control/rendezvous/relay、manager、peer，验证 loopback/非 loopback 拒绝、token/CSRF/Origin/无 CORS、内嵌 UI、status/lease/peer/LAN route、日志脱敏与权限、配置严格校验/保存/备份、API 停止/启动/重启和 manager 退出后的 TUN/iptables/`ip_forward` 清理。运行要求 root、`/dev/net/tun`、`ip`、`iptables`、`curl`、`python3`。
- 单元测试覆盖管理认证/CSRF/CORS/loopback、配置未知字段/备份/回滚/权限、identity 不被修改、status 与 fake core、settings 持久化、日志脱敏/过滤/轮转、版本一致性。
- 发布脚本生成 tar.gz/zip 并检查包内容；安装/卸载脚本可在 `--prefix`/临时目录以及可用的 root/systemd 环境验证。
- Windows 实机 TUN 验证需要管理员权限和用户提供的 `wintun.dll`；当前开发会话为普通权限且无 DLL，无法执行真实 Windows↔Linux TUN/LAN 联调。Windows 原生 Service/托盘、远程管理、账号/云托管、自动升级、移动端、动态热更新和断线重连不在 P3E。
- Windows 作为 LAN 网关的 IPv4 forwarding/NAT 仍明确未实现；Linux systemd unit 默认 root，实际以 `CAP_NET_ADMIN` 最小权限运行需要管理员按环境配置 `/dev/net/tun`、sysctl 和 iptables 权限；管理 API 只监听 loopback。

## 8. OpenWrt 24.10 / 25.12（P4A）

OpenWrt 使用 procd 和 fw4/nftables，不使用 systemd/iptables。完整说明（路径、SSH 隧道、fw4 规则、升级/卸载、真实 VM 验证和限制）见 [`OPENWRT.md`](OPENWRT.md)。要点：

```sh
# 由官方 SDK 构建
sh scripts/build-openwrt.sh --sdk /path/to/sdk-24.10 --version 24.10 --goarch amd64 --arch x86_64 --out dist/openwrt
sh scripts/build-openwrt.sh --sdk /path/to/sdk-25.12 --version 25.12 --goarch amd64 --arch x86_64 --out dist/openwrt

# 24.10 安装
opkg update
opkg install /tmp/ltmesh-0.4.0-r1_x86_64.ipk

# 25.12 安装（apk 未签名）
apk update
apk add --allow-untrusted /tmp/ltmesh-0.4.0-r1.apk

# 创建 /etc/ltmesh/config.json 后
/etc/init.d/ltmesh start
/etc/init.d/ltmesh status
logread -f | grep ltmesh

# 管理 UI 经 SSH 隧道
ssh -N -L 17781:127.0.0.1:7781 root@router
# 浏览器打开 http://127.0.0.1:17781/，token 在 /etc/ltmesh/management.token
```

- `/etc/ltmesh` 为用户配置/身份/token 持久区；包不包含真实 config/identity/token/日志/状态。首次启动自动创建 0600 identity/token，已有文件不覆盖；`/var` 临时文件不承载身份/配置。日志走 procd/logd。
- `/etc/init.d/ltmesh` 是 procd 服务（`USE_PROCD=1`）；wrapper 启动/停止/崩溃时清理 fw4 include、UCI `firewall.ltmesh_*` 两节、TUN 和 `ip_forward`。manager 在 core 因启动竞态失败时自动重试；显式 stop 不重试。管理 API 仅 loopback，不安装 LuCI/uhttpd 页面。
- OpenWrt 网关由 OpenWrt build tag 的 nftables 后端实现，经 fw4 UCI include 插入真实 `forward`/`srcnat` 链头；只匹配授权 peer、显式 LAN CIDR、`lan_interface` 和本进程 TUN，不处理 WAN/默认路由，不修改用户规则。桌面 Linux 继续使用 iptables 后端。
- 升级/卸载由 opkg/apk 管理；用户 config/identity/token 不与包文件重名，升级/卸载保留；包移除 hook 和服务 wrapper 负责清理 UCI include/fw4/TUN/`ip_forward`。25.12 包未签名，必须 `--allow-untrusted` 或由管理员签名/建立信任。
- 24.10/25.12 x86_64 已在真实 OpenWrt VM 验证（安装/升级重装/卸载、procd、fw4 reload、真 LAN 转发/ACL/NAT、重启/崩溃清理和管理 API）。arm64/armv7 只做 Go 交叉编译验证，未生成/实测该架构 SDK/VM 包；不提供 OpenWrt 服务端包或 LuCI 页面。

## 开机自启检查

- Linux：`systemctl is-enabled ltmesh`；未启用时执行 `sudo systemctl enable --now ltmesh`。多网络用 `systemd` 模板：`sudo systemctl enable --now ltmesh@net2`。
- OpenWrt：`/etc/init.d/ltmesh enable`；检查 `/etc/rc.d/S95ltmesh`、`/etc/init.d/ltmesh status` 和 `logread -f`。也可在 LuCI 的 System → Startup 中检查。
- Windows：Flutter GUI 的“设置 → 开机自启动 LTMesh GUI”会创建当前用户 Startup 快捷方式，通过 `wscript.exe` 启动 GUI；GUI manifest 要求管理员权限，登录时会弹出 UAC。后台核心的管理计划任务是独立的登录任务。
