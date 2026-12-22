# ltmesh

`ltmesh` 是一个独立实现的轻量 P2P 虚拟组网项目，首发以 Windows + Linux 为目标平台。

当前仓库处于 **P0 阶段**：先完成 Linux 上的双节点 QUIC/TLS 认证直连与 TUN 数据面（互 ping），随后再接入 Windows TUN、发现服务和 NAT 穿透/中继。项目不复用 Gullix 或上游源码；协议、身份、路由与数据面逻辑独立实现。

## 许可证

本项目采用 **MIT + NO CLAUDE License (MITNC-1.0)**，SPDX：`LicenseRef-MITNC-1.0`。完整条款见 `LICENSE`。它不是 OSI 认可的开源许可证，包含针对 Anthropic/Claude 相关主体的排除条款；分发时请保留完整条款。

## P0 范围

- Ed25519 设备身份（公钥即节点身份）
- 手工配置对端公钥，TLS 1.3 双向证书固定
- `quic-go` 上的 QUIC 连接，使用 QUIC datagram 承载原始 IP 包
- Linux `/dev/net/tun` 创建 TUN、配置虚拟地址和到对端的 /32 路由
- 两个节点直连后，在 TUN 虚拟 IP 上互 ping

当前**不包含**：Windows TUN（Wintun 许可证与驱动接入下一阶段处理）、自动发现、UDP 打洞、中继、账号/激活、好友、权限、服务发布、LAN 网关、GUI、移动端。

## 构建

需要 Go 1.27+（当前 `go.mod` 使用 Go 1.27 与 `quic-go v0.67`）。

```sh
go build -o bin/ltmeshd ./cmd/ltmeshd
```

## 手工双机直连示例（Linux）

在节点 A（服务端）生成身份并打印公钥：

```sh
./bin/ltmeshd --identity a.identity --print-key
```

在节点 B（客户端）生成身份：

```sh
./bin/ltmeshd --identity b.identity --print-key
```

交换两个公钥（64 位十六进制）。在 A 上：

```sh
sudo ./bin/ltmeshd \
  --identity a.identity --name node-a \
  --listen 0.0.0.0:7777 \
  --peer-key <B_PUBLIC_KEY> \
  --tun ltmesh0 --local-ip 10.200.0.1 --peer-ip 10.200.0.2
```

在 B 上：

```sh
sudo ./bin/ltmeshd \
  --identity b.identity --name node-b \
  --connect <A_ADDR>:7777 \
  --peer-key <A_PUBLIC_KEY> \
  --tun ltmesh0 --local-ip 10.200.0.2 --peer-ip 10.200.0.1
```

验证：

```sh
ping 10.200.0.2   # 在 A 上
ping 10.200.0.1   # 在 B 上
```

需要 root 权限创建 TUN、配置地址与路由；需要系统有 `ip` 命令。默认 TUN MTU 为 1200。

## 测试

```sh
go test ./...
```

网络命名空间双节点演示脚本见 `scripts/demo-netns.sh`（Linux root）。

## 安全说明

- TLS 证书从 Ed25519 身份派生并自签；握手时只接受与预先配置公钥完全一致的证书，并通过 TLS 证明对端持有对应私钥。
- 当前没有中心服务，公钥通过手工交换；不要在不信任的网络中运行未配置 `--peer-key` 的服务。
- 私钥保存在 `--identity` 指定的本地文件中（权限 0600），不要提交到版本库。

详见 `docs/DESIGN.md` 和 `docs/PROTOCOL.md`。
