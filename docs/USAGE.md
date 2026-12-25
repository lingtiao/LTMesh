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

## 5. Windows 节点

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
