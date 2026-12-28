import Foundation

/// Written by PacketTunnel before the periodic core log publisher exists.
/// Keep only the latest attempt; never serialize a configuration or NSError.userInfo.
struct TunnelReport: Codable {
    static let fileName = "tunnel-start.json"
    static let attemptKey = "ltmesh_attempt"
    static let errorDomain = "top.lt12138.ltmesh.tunnel.start"

    let id: UUID
    private(set) var lines: [String] = []
    private(set) var failure: String?

    init(id: UUID) {
        self.id = id
    }

    mutating func record(_ event: String, failed: Bool = false) {
        if failed && failure == nil { failure = event }
        let time = ISO8601DateFormatter().string(from: Date())
        lines.append("\(time) \(failed ? "ERROR" : "INFO") \(event)")
    }

    static func read(from url: URL, matching id: UUID?) -> TunnelReport? {
        guard let data = try? Data(contentsOf: url),
              let report = try? JSONDecoder().decode(Self.self, from: data),
              id == nil || report.id == id else { return nil }
        return report
    }

    // Go errors may include a server-supplied message, a path or user input.
    // Emit known causes only, not the original text or the invitation.
    static func coreReason(_ text: String) -> String {
        let causes = [
            ("unauthorized_member", "此设备未获授权，请核对成员身份或重新导入有效邀请"),
            ("invite_invalid", "邀请无效"), ("invite_expired", "邀请已过期"),
            ("invite_exhausted", "邀请次数已用完"), ("invite_revoked", "邀请已撤销"),
            ("network_not_found", "控制面找不到该网络"), ("pool_exhausted", "没有可用的虚拟 IP"),
            ("member_limit", "网络成员数已达上限"), ("invalid_preferred_ip", "首选虚拟 IP 无效"),
            ("no such host", "无法解析服务器地址"), ("connection refused", "服务器拒绝连接"),
            ("network is unreachable", "网络不可达"), ("deadline exceeded", "连接超时"),
            ("timeout", "连接超时"), ("permission denied", "存储权限不足"),
            ("connect control", "无法连接控制面，请核对服务器地址、网络和公钥"),
            ("control acquire", "获取网络租约失败"), ("control sync", "同步成员失败"),
            ("control services", "同步服务失败"), ("control LAN route", "同步局域网路由失败"),
            ("config invalid", "配置校验失败"), ("socketpair failed", "无法创建分组通道"),
            ("default route", "不允许设置默认路由"), ("invalid IPv4 route", "IPv4 路由无效"),
            ("invalid local virtual IP", "本机虚拟地址无效"), ("invalid prepareVPN", "核心返回的网络设置无效"),
            ("another iOS VPN operation", "上一次连接仍在清理，请稍后重试"),
            ("load identity", "无法加载本机身份"), ("secure identity", "无法设置身份文件权限"),
            ("no configuration", "没有可用配置，请重新保存网络")
        ]
        for (key, description) in causes where text.contains(key) {
            return "\(description) (\(key))"
        }
        return "核心返回错误"
    }

    static func systemReason(_ error: Error) -> String {
        let ns = error as NSError
        let code = "\(ns.domain) / \(ns.code)"
        if ns.domain == errorDomain || ns.domain.hasPrefix("NEVPN") {
            return "\(ns.localizedDescription) (\(code))"
        }
        return code
    }
}
