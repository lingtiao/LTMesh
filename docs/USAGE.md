# LTMesh 使用说明

本文是面向普通用户/个人管理员的上手说明。协议、字段和验收细节见：

- [控制面管理后台](CONTROL.md)
- [Linux/Windows 部署](DEPLOYMENT.md)
- [OpenWrt/LuCI](OPENWRT.md)
- [Android](ANDROID.md)
- [iOS](IOS.md)
- [界面与入口](UI.md)

## 1. 先认识两个管理界面

LTMesh 有两个不同的管理入口，token 也完全不同：

| 入口 | 默认地址 | 用途 | token 文件 |
|---|---|---|---|
| 控制面管理后台 | `http://127.0.0.1:7782/` | 网络、成员、邀请、租约、服务/路由、加入记录 | `control-management.token` |
| 节点管理 WebUI | `http://127.0.0.1:7781/` | 本节点的配置、状态、peer、服务、LAN 路由、日志、启停 | `management.token` |

不要把控制面管理 token 和节点管理 token 混用，也不要把它们发给客户端。

## 2. 控制面管理后台

成员列表支持重命名（静态成员写入控制配置，动态成员写入状态文件），网络详情页支持删除网络；最后一个网络不允许删除。

启动控制面时显式设置管理监听地址和邀请中使用的公网地址：

```sh
ltmesh-control \
  --config control.json \
  --state control-state.json \
  --admin-listen 127.0.0.1:7782 \
  --advertise-control 203.0.113.10:7780 \
  --advertise-relay 203.0.113.10:7779 \
  --advertise-relay-key <relay public key>
```

首次启动会在 state 文件旁生成 `control-management.token`（0600）。读取后打开：

```text
http://127.0.0.1:7782/
```

输入 token 登录。后台可以：

- 查看网络、成员、租约、服务、LAN 路由和加入记录
- 创建一次性或有限次数的邀请
- 设置邀请有效期、撤销邀请
- 创建成功后一次性显示邀请链接和二维码
- 添加/恢复成员、移除/撤销成员
- 查看控制面对外公布的 control/relay/rendezvous 地址

邀请链接只显示一次；关闭弹窗后不会再显示。二维码由管理后台生成，客户端不提供相机扫码，使用粘贴邀请链接或系统深链。

如果要从局域网访问管理后台，必须显式监听局域网地址，例如：

```sh
--admin-listen 0.0.0.0:7782
```

同时确保网络环境可信；不要把 7782 直接暴露到公网。

## 3. 一键入网流程

1. 管理员在控制面管理后台创建邀请。
2. 复制邀请链接或二维码。
3. 用户在客户端粘贴链接，或点击 `ltmesh://join?...` 深链。
4. 客户端生成/复用本机 Ed25519 身份，提交加入请求。
5. 控制面自动添加动态成员、分配虚拟 IP。
6. 客户端保存配置并启动 VPN/核心。
7. 首次连接仍需要系统 VPN 授权弹窗；拒绝授权时不会启动 VPN。

邀请 token 是一次性/有限次数凭据。客户端成功加入后使用已授权身份续租/重连，不依赖邀请 token 一直有效。

## 4. Linux 节点管理 WebUI

Linux 节点可以通过 `--manage` 启动管理界面：

```sh
ltmeshd \
  --manage \
  --config /etc/ltmesh/config.json \
  --identity /var/lib/ltmesh/identity.json \
  --manage-state-dir /var/lib/ltmesh \
  --manage-addr 127.0.0.1:7781
```

默认 token 在 state 目录的 `management.token`。浏览器打开：

```text
http://127.0.0.1:7781/
```

输入 token 后可查看：

- 概览：核心状态、虚拟 IP、连接 peer、流量
- 状态：control/lease、peer/relay 路径、服务、LAN 路由
- 配置：基础配置、传输/网关设置、peer、服务、LAN 路由、高级 JSON
- 一键加入：粘贴邀请链接并启动/重启核心
- 日志：过滤、刷新、复制脱敏日志

使用 systemd 安装的版本可通过服务管理：

```sh
systemctl status ltmesh
systemctl restart ltmesh
```

开机自启说明：Linux 安装脚本默认执行 `systemctl enable ltmesh.service`。可显式检查或启用：

```sh
sudo systemctl enable --now ltmesh.service
systemctl is-enabled ltmesh.service
```

多网络实例使用模板单元，每个实例单独开机自启：

```sh
sudo systemctl enable --now 'ltmesh@net2.service'
systemctl is-enabled 'ltmesh@net2.service'
```

排查服务是否自启：

```sh
systemctl list-unit-files | grep ltmesh
journalctl -u ltmesh -b
```

### 服务端固定 IP

控制面成员列表新增“固定 IP”按钮。管理后台可以把成员的虚拟 IP 保存在控制面配置/状态中：

```text
成员列表 → 固定 IP → 输入 IP → 保存
```

服务端在分配和续租租约时优先强制使用该固定 IP；客户端设置的首选 IP 只是建议，服务端固定 IP 优先。固定 IP 必须位于网络地址池内，不能是保留地址，也不能与其他成员重复。

当前 `main` 网络已设置：

```text
windows-BHF = 10.242.0.10
LT          = 10.242.0.11
ios-iPhone  = 10.242.0.12
```

修改固定 IP 后，已在线节点可能需要重新连接或重启核心才能切换到新地址。

## 4.1 端口访问边界

默认情况下，组网内的授权 peer 可以直接访问本机所有 TCP/UDP 端口，不需要逐端口发布服务。需要恢复显式端口白名单时，在节点配置中写：

```json
"allow_all_services": false
```

Windows 系统防火墙仍然生效；跨设备访问某个端口前，需要确保 Windows 防火墙允许该端口。

## 5. Windows 节点

安装后从开始菜单启动 **LTMesh** 原生 GUI（Flutter 桌面端，`C:\Program Files\ltmesh\gui\ltmesh_gui.exe`）；它直接调用本机管理 API，不使用浏览器网页。本机管理 API 仍在 `http://127.0.0.1:7781/`（供兼容/调试），但 Windows 日常操作使用原生 GUI。

- GUI 的清单申请管理员权限（UAC 确认）：管理 token 与状态目录只允许 Administrators，GUI 需要提权才能读取 token。
- 网络页可切换/刷新实例、用 10 位数字加入码添加网络（自动选一个未使用的 `ltmeshN` TUN 名并调用 `ltmesh-networks.ps1 add ... -StartNow`）、删除非主网络实例（调用 `ltmesh-networks.ps1 remove`，需确认）。
- 重新构建/安装：`powershell -ExecutionPolicy Bypass -File scripts\build-windows-flutter.ps1 -Install`（复制到 `C:\Program Files\ltmesh\gui` 并更新开始菜单快捷方式；会先停止正在运行的 GUI）。
- 旧的 C# GUI（`LTMeshGui.exe`）保留为备用，开始菜单 **LTMesh** 指向 Flutter 版本。


管理员 PowerShell 运行发布包中的 `install.ps1`。安装后会创建开机任务和 Start Menu 管理入口。

管理界面：

```text
http://127.0.0.1:7781/
```

token 位于：

```text
%ProgramData%\ltmesh\state\management.token
```

Windows 还需要用户自备 `wintun.dll`，在管理界面设置 DLL 路径或安装时传入 `-WintunDll`。TUN 需要管理员权限；Windows 不实现 LAN 网关转发/NAT。

## 5.1 多网络：同一台 Linux / Windows 同时运行多个网络

一个 `ltmeshd` 进程只服务一个网络（一个 config、一个 TUN、一个管理端口）。要同时连接多个网络，就在同一主机上运行多个**相互独立**的实例：每个实例有自己的 config、identity、state/token、TUN 名称和 `127.0.0.1:<端口>` 管理地址。

> 注意：控制面里每个网络用同一个设备公钥注册；不同实例使用不同 identity 就是不同设备。换 identity 需要新的邀请码/数字码。手机端（iOS/Android）是 profile 切换，同一时间只能连一个 VPN。

### Linux（systemd 模板 `ltmesh@<net>`）

安装包会安装 `/usr/bin/ltmesh-networks` 和 `/lib/systemd/system/ltmesh@.service`。

```sh
# 先准备该网络对应的 config（包含 control、network、tun 等字段，tun 名不要和别的实例重复）
ltmesh-networks add net2 /path/to/net2.json

# 查看实例、状态和各自的管理地址
ltmesh-networks list

# 启停全部实例
ltmesh-networks start
ltmesh-networks stop
ltmesh-networks restart

# 删除一个实例（停用并删除该实例的 config/identity/state）
ltmesh-networks remove net2
```

行为说明：

- 配置文件：`/etc/ltmesh/networks/<net>.json`
- 身份：`/var/lib/ltmesh/networks/<net>/identity.json`（新建时自动生成 0600）
- 状态/token：`/var/lib/ltmesh/networks/<net>/`（`management.token` 首次启动后生成）
- 管理地址：`/etc/ltmesh/networks/<net>.env` 的 `LTMESH_MANAGE_ADDR=127.0.0.1:<端口>`，端口从 7790 起自动分配
- 单个实例单元：`systemctl status ltmesh@net2`、`journalctl -u ltmesh@net2`
- 每个实例的 config 里必须使用不同的 `tun` 名称（例如 `ltmesh0`/`ltmesh1`），否则内核 TUN 设备冲突
- 单实例的 `ltmesh.service` 与 `/etc/ltmesh/config.json` 不受多网络脚本影响

### OpenWrt 开机自启

OpenWrt 包提供 procd 服务 `/etc/init.d/ltmesh`，安装后检查或显式启用：

```sh
/etc/init.d/ltmesh enable
/etc/init.d/ltmesh start
/etc/init.d/ltmesh status
ls -l /etc/rc.d/S95ltmesh
```

重启路由器后由 procd 自动拉起；查看日志：

```sh
logread -f | grep ltmesh
```

LuCI 中也可在 **System → Startup** 查看 `ltmesh` 是否启用。停止只影响当前运行，不会撤销开机自启；要关闭开机自启：

```sh
/etc/init.d/ltmesh disable
```

### Windows（计划任务）

Windows 计划任务通过 `ltmesh-hidden.vbs` 隐藏启动 `ltmeshd.exe`，不会显示控制台窗口；任务使用 `--manage-auto-restart`，登录后核心会自动启动并自动连接网络，网络/控制面尚未就绪时每 3 秒自动重试。Windows GUI 总览显示并可修改本机节点名称。网络页允许删除主网络实例（`ltmesh-networks.ps1 remove-primary`）和其他实例。发布包内的 `ltmesh-networks.ps1`（安装后位于 `%ProgramFiles%\ltmesh\ltmesh-networks.ps1`）用管理员 PowerShell 运行：

```powershell
# 添加并启动一个网络实例（config 里的 tun 名不要与其他实例重复）
.\ltmesh-networks.ps1 add net2 C:\work\net2.json -StartNow

# 查看
.\ltmesh-networks.ps1 list
.\ltmesh-networks.ps1 status net2

# 启停
.\ltmesh-networks.ps1 stop net2
.\ltmesh-networks.ps1 start net2
.\ltmesh-networks.ps1 startall
.\ltmesh-networks.ps1 stopall

# 删除
.\ltmesh-networks.ps1 remove net2
```

行为说明：

- 配置：`%ProgramData%\ltmesh\networks\<net>\<net>.json`
- 身份/状态：`%ProgramData%\ltmesh\networks-state\<net>\`（受限权限：Administrators + SYSTEM）
- 管理地址：`%ProgramData%\ltmesh\networks\<net>\<net>.port` 记录端口，从 7790 起
- 登录任务：`ltmesh Management (<net>)`；`-NoStartupTask` 可只登记配置不创建任务
- Wintun DLL 可用 `-WintunDll <path>` 在添加时写入该实例设置
- 卸载脚本会停止并注销所有 `ltmesh Management (*)` 任务

## 6. OpenWrt

安装对应版本包：

```sh
# 24.10
opkg update
opkg install ltmesh-0.4.0-openwrt-24.10-amd64.ipk

# 25.12（未签名测试包）
apk update
apk add --allow-untrusted ltmesh-0.4.0-openwrt-25.12-amd64.apk
```

然后：

1. 登录 LuCI。
2. 打开 `Network → LTMesh`。
3. 在“一键加入”粘贴邀请链接，确认导入。
4. 核心会自动启动/重启；可在页面查看状态、租约、peer、服务、LAN 路由和日志。
5. 启动/停止/重启核心都有确认弹窗。

LuCI 页面通过本机 helper 访问 `127.0.0.1:7781`，浏览器不会接触节点管理 token。OpenWrt 的 7781 仍然只监听 loopback。

如果无法直接使用 LuCI，也可以通过 SSH 隧道访问旧节点管理界面：

```sh
ssh -N -L 17781:127.0.0.1:7781 root@<router>
```

然后在浏览器打开 `http://127.0.0.1:17781/`，token 位于路由器 `/etc/ltmesh/management.token`。

## 7. Android

安装 APK：

```text
dist/android/ltmesh-0.4.3-android-debug.apk
```

当前 APK 是 debug 签名，仅用于个人测试。打开后：

- “状态”：查看 VPN、虚拟 IP、租约、peer/relay、服务、LAN 路由
- “加入”：粘贴 `ltmesh://join?...` 邀请链接，确认导入并连接
- “设置”：身份、控制面、打洞服务、中继、路由、高级 JSON
- “日志”：刷新和查看脱敏日志

首次连接会弹出通知/VPN 授权；拒绝 VPN 授权时不会启动。Android 只做客户端，不实现 LAN 网关。

## 8. iOS

使用 TrollStore 安装：

```text
dist/ios/ltmesh-0.4.3-ios-trollstore.ipa
```

打开后：

- 顶部状态卡片显示 VPN、虚拟 IP、控制面/租约、peer/中继
- “一键加入”粘贴 `ltmesh://join?...` 邀请链接
- “设置”分组：身份、网络、路由、高级 JSON、日志
- 首次连接需要 iOS VPN 授权

iOS 真机一键入网和界面验收仍按当前计划暂缓；IPA 已通过构建、签名和 entitlements 检查。当前版本仅支持粘贴链接/系统深链，不支持相机扫码。

## 9. 常见问题

**管理后台打不开**

- 确认进程启动参数包含 `--admin-listen`（控制面）或 `--manage`（节点）
- 确认端口没有被防火墙/其他进程占用
- 控制面默认 7782，节点默认 7781

**登录 token 错误**

- 控制面读取 `control-management.token` 或 `--admin-token-file`
- 节点读取 state 目录下 `management.token`
- token 不在 HTML、URL 或日志中，只从本地文件读取

**邀请过期/已用/撤销**

- 邀请是一次性/有限次数凭据
- 已加入成员仍可使用自己的身份重连；不需要重新使用邀请
- 被管理员移除的成员不能通过旧邀请重新加入，需管理员恢复成员

**客户端连接后没有 peer**

- 确认 control/relay/rendezvous 地址对客户端可达
- 确认双方都已在同一网络并取得 lease
- 检查节点日志中的 relay 注册/peer 连接状态

**OpenWrt 页面报 RPC/权限错误**

- 先确认已登录 LuCI
- 检查 `rpcd`、LuCI 会话权限和 `/etc/init.d/ltmesh status`
- 不要把 7781 暴露到 LAN/WAN；LuCI helper 只在本机访问 7781
