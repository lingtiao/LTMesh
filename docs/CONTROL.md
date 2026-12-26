# 控制面管理后台、邀请与动态成员（P5A）

P5A 为 `ltmesh-control` 增加管理 HTTP/UI、邀请链接和动态成员加入协议。它不改变数据面协议、mesh/ACL/relay/rendezvous 行为；旧客户端的 `acquire`/`renew`/`sync` 流程继续工作。

**P6 管理流程**：登录后在 Overview 查看控制服务与只读 advertised 参数。在 Networks 按名称、ID 或 CIDR 过滤，选择网络后切换 Members、Invites、Leases、Services、LAN routes 和 Join history。Active invites 单独统计仍有效的邀请，All invites 是包含历史记录的总数。邀请创建后请立即安全交付链接或二维码；关闭面板后不能从列表取回。撤销邀请不能代替移除已加入的成员。操作前请核对网络与目标，失败时先刷新确认状态，再决定是否重试写操作。

## 1. 进程与默认端口

- Control QUIC：默认 `0.0.0.0:7780`（原行为）
- Admin WebUI：默认 `127.0.0.1:7782`；显式 `--admin-listen 0.0.0.0:7782` 或局域网地址才对外开放
- 输出风险提示：非 loopback 监听时日志会提示 token 保护
- 节点 manage WebUI 仍为 7781；节点 manage token、control admin token、邀请 token 互不复用
- Admin token 文件默认在 control state 同目录的 `control-management.token`，0600；首次启动生成；不打印 token

启动示例：

```sh
ltmesh-control \
  --identity control.identity \
  --config control.json \
  --state control-state.json \
  --listen 0.0.0.0:7780 \
  --admin-listen 0.0.0.0:7782 \
  --admin-token-file /etc/ltmesh/control-management.token \
  --advertise-control 203.0.113.10:7780 \
  --advertise-relay 203.0.113.10:7779 \
  --advertise-relay-key <64-hex-relay-public-key>
```

邀请必须先配置可连接的 advertised 地址（`--advertise-control` + `--advertise-relay/relay-key` 或 `--advertise-rendezvous/server-key`），否则创建邀请会失败；后台不会根据浏览器访问的 Host 猜测地址，也不允许把 loopback 地址作为远程客户端地址。`--advertise-control` 是客户端可达的 control 地址；不要在公网 control 主机上把 admin 端口暴露到 WAN 后再把端口转发当成默认行为。

## 2. 管理后台能力

WebUI 与 API 提供：

- 网络列表、CIDR、地址池、成员数、lease 数、邀请数
- 成员列表/公钥/虚拟 IP/lease/来源（static/dynamic）
- 移除成员（写入撤销记录并释放 lease/services/routes）
- 添加或恢复成员（创建动态成员或恢复已撤销静态成员）
- 邀请创建：名称、TTL（1 分钟–7 天）、最大使用次数（1–100）；创建时一次性展示链接和 QR（PNG data URI）
- 邀请列表：状态（active/revoked/expired/exhausted）、使用次数、使用记录、过期时间；不返回 token/hash
- 邀请撤销；不删除已经授权的成员
- 服务与 LAN route 的 owner/端口/CIDR/授权 peer 查看

API 认证和写保护：

- `Authorization: Bearer <control admin token>`；无 token/wrong token 返回 401
- 写操作必须 POST + `X-LTmesh-CSRF: 1`，并检查同源 `Origin`/`Sec-Fetch-Site`；跨源写返回 403
- 禁止宽泛 CORS；HTML 的 `Content-Security-Policy` 为 `default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'`
- 页面不使用 CDN，不嵌入 admin token；QR 在 control 进程内本地生成（`github.com/skip2/go-qrcode`，MIT）
- 列表响应不含完整邀请 token；state 文件不保存明文邀请 token，只保存 SHA-256 hash

API 路由：

| 方法 | 路径 | 用途 |
|---|---|---|
| GET | `/`、`/admin.js`、`/admin.css` | 本地 WebUI 资源 |
| GET | `/api/health` | 健康检查（无认证） |
| GET | `/api/status` | 网络概览、control 公钥、advertised 配置 |
| POST | `/api/networks` | 新建网络；body `id, name, cidr, pool_start, pool_end`；写回 `control.json`，重启后保留 |
| GET | `/api/networks/{id}` | 成员、lease、邀请、服务/路由详情 |
| POST | `/api/networks/{id}/invites` | 创建邀请；body `name, ttl_seconds, max_uses`；一次性返回 `code/token/link/qr` |
| POST | `/api/networks/{id}/invites/{invite}/revoke` | 撤销邀请 |
| POST | `/api/networks/{id}/members` | 添加/恢复成员；body `name, public_key` |
| POST | `/api/networks/{id}/members/remove` | 移除/撤销成员；body `public_key` |
| GET | `/api/join-codes/{code}` | 公开的数字加入码解析（无认证、只读），返回该邀请的 join profile |

## 3. 成员模型与持久化

有效成员：

```text
有效成员 = 静态 control.json 成员 ∪ state 动态成员 − state 撤销列表
```

- 静态成员仍来自 `control.json` 的 network `members`；静态列表是授权来源，不因动态成员而修改 `control.json`
- 动态成员和撤销列表写入 `control-state.json`；管理后台写操作通过运行时内存模型和原子 state 持久化
- `stateNetwork` 新增可选字段：`members`（动态成员名）、`revoked`（公钥列表）、`invites`（hash/状态/使用记录）
- 旧 state 文件没有这些字段时可以加载；旧 `control.json` 不变
- 控制面重启后动态成员、撤销、邀请、使用记录和 lease 保持
- `Reload` 保持动态成员、撤销列表、邀请和已有 lease；不会静默删除动态成员
- 管理后台移除成员写入撤销并删除其 lease/services/routes；重新添加清除撤销（静态成员恢复原静态名字，动态成员使用提交的名字）
- 已撤销成员的 `acquire`/`renew`/`sync` 返回 `unauthorized_member`；已建立的数据链路处理取决于现有 mesh/relay 行为，不额外推送撤销（需在后续阶段/文档中明确设备行为）
- 移除静态成员后，`control.json` 仍保留静态定义但被 state 撤销；移除动态成员后不会误删同名静态成员

## 4. 邀请与 Join 协议

控制协议新增 `join` 请求（版本仍为 1，旧客户端不受影响）：

```json
{"version":1,"type":"join","network":"net-a","invite":"<token>"}
```

服务端从 TLS 客户端证书取得公钥，处理顺序：

1. 若客户端已是有效成员：分配/续租 lease，返回成员，不消耗邀请；过期/已用/撤销 token 不影响已存在成员
2. 否则校验邀请：
   - 邀请 token 为 10 位数字加入码（旧的长随机 token 与长链接仍兼容）；state 中只保存其 SHA-256 hash，常量时间比较
   - 撤销/过期/次数耗尽分别返回 `invite_revoked`/`invite_expired`/`invite_exhausted`
   - 成员上限/地址池耗尽/名称冲突/无效参数时不消耗邀请
3. 原子地在控制面锁内分配 IP、添加动态成员、记录 invite 使用、持久化状态
4. 同一一次性邀请并发使用时只允许一个成功；同一公钥并发 join 只产生一个成员/一次使用
5. 成员名字：优先 invite 指定名字；为空时使用 `member-<公钥前6位>`；冲突时追加公钥前缀或数字后缀；客户端不需要手工改名

成功 join 返回与 acquire 相同的 lease/member 字段；客户端已有成员时也可直接改用 acquire 重连。邀请只在创建响应/链接/QR 中完整出现，状态文件与 API 列表只保存/展示 hash、ID、状态和使用记录。

## 5. 邀请 profile / deep link

版本 1 profile：

```json
{
  "v": 1,
  "network": "net-a",
  "control": "203.0.113.10:7780",
  "control_key": "64-hex",
  "rendezvous": "203.0.113.10:7778",
  "server_key": "64-hex",
  "relay": "203.0.113.10:7779",
  "relay_key": "64-hex",
  "invite": "token",
  "name": "phone"
}
```

- 深度链接：`ltmesh://join?profile=<base64url(JSON)>`
- 强制校验版本、network ID、必填 control/control_key、64-hex key、host:port、邀请 token 最大 256 字节、链接最大 4096 字节
- 至少包含 relay 或 rendezvous，并成对要求 key；否则无法建立 peer 连接，管理后台会拒绝创建
- 不包含私钥、admin token 或节点 manage token
- 管理后台创建邀请时本地生成 QR PNG 和 link；创建后不再存储 clear token，因此列表/详情不可重建链接
- 数字加入码是邀请 token 本身：有效期和次数仍由邀请的 `ttl_seconds`/`max_uses` 控制
- 公开解析接口 `GET /api/join-codes/{10 位数字}` 无需认证，返回与链接等价的 join profile；若部署在 Cloudflare 后面，需配置 `real_ip_header CF-Connecting-IP` 与 `set_real_ip_from` 才能按真实来源 IP 限速（参考 `/api/join-codes/` 的 Nginx `limit_req`）

## 6. 当前测试与未验证

已执行（本地/构建主机 Go 测试）：

- `go test ./internal/control ./internal/joinprofile`：邀请创建/撤销/过期、一次性并发、失败不消耗、已有成员不消耗、动态成员/撤销/恢复/重载/重启持久化、admin 认证/CSRF/跨源/CSP/敏感字段过滤、profile link roundtrip/不安全输入拒绝
- `go test ./internal/config` 覆盖加入字段后的配置校验
- `gofmt`、`go vet` 结果见各阶段交付报告

尚未完成（P5A 之外的 P5B/P5C）：

- iOS/Android 深度链接/二维码扫描和 UI 一键入网
- Linux 节点 WebUI 的邀请导入入口
- OpenWrt 原生 LuCI 页面和 24.10/25.12 包验证
- 真实局域网浏览器访问 admin WebUI 的 P5A 验收与真实设备一键入网验收；这些将在 P5B/P5C 阶段执行并报告

## 7. 安全边界

- 管理后台默认 loopback；显式 LAN/WAN 监听需要操作者承担风险，必须使用随机 0600 token，不要把端口暴露到公网
- 不修改生产 Gullix/lighthouse/Nginx/activation 服务
- Token、私钥、邀请 hash 不写入日志或 HTML；Admin UI 只在创建时显示完整邀请链接/QR
- 管理后台不直接编辑 state 文件，所有修改通过 control 运行时锁和原子持久化
- 旧客户端协议/数据面不回退；动态成员撤销的已建立数据链路行为将在客户端/设备集成阶段验证并记录

## 8. P5.1 验收与修订

- **relay 策略**：join profile 新增可选 `force_relay`（缺省 false）。控制面 `--advertise-force-relay` 显式开启时才把它写入 profile；默认保持“优先直连，失败回退 relay”。iOS/Android/Linux 导入不再因为存在 relay 而隐式设置 `force_relay=true`。
- **邀请生命周期**：`control.AcquireOrJoin` 对重连先调用 `Acquire`；只有控制面返回 `unauthorized_member` 时才用 invite 调用 `Join`。首次加入成功后，邀请已用/过期/撤销仍是成员时可正常 Acquire；被 `RemoveMember` 的成员因 a3d183b 的 tombstone 检查，旧邀请 Join 仍返回 unauthorized，且不消耗邀请。管理员 `AddMember` 后可 Acquire。
- **浏览器验收（Chrome/Playwright，隔离的 203.88.112.227:8782 测试实例）**：已登录并操作网络/成员/邀请页面；创建并展示一次性邀请 QR/链接、有限次数邀请、撤销、移除并恢复动态成员、等待过期邀请显示 `expired`；通过 Go control 客户端消耗邀请后后台显示 `exhausted` 和使用者；页面无控制台错误、无 URL/HTML 中的 admin token、CSP 生效、无 CORS、无 CSRF 与跨源写请求均被 403 拒绝。截图/证据保存于本地 `dist/p51-evidence/`（未提交）。
- **验收测试**：`TestRemovedMemberCannotRejoinWithOldInvite`、`TestAcquireOrJoinPrefersAcquireAfterInviteInvalid` 通过；`go test ./...`、`-race ./internal/control ./internal/manage`、`go vet ./...`、iostest/androidtest 通过。
- **未完成**：P5B iOS/Android 构建与真机/模拟器一键入网；P5C OpenWrt SDK 包构建与 LuCI VM 验收。当前环境没有 Android SDK/NDK 或 OpenWrt SDK；iOS 构建和真机验收将在 CI 完成后报告。
