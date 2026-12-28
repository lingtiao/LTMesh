import Foundation

/// Only read display fields from PacketTunnel's status response, never configuration.
struct TunnelSnapshot: Decodable {
    struct Member: Decodable {
        let name: String
        let virtualIp: String
    }

    struct Lease: Decodable {
        let network: String
        let remainingSeconds: Int
        let members: [Member]?
    }

    struct Peer: Decodable {
        let name: String
        let virtualIp: String
        let connected: Bool
        let path: String?
        let lanRoutes: [String]?
    }

    let state: String
    let mode: String?
    let virtualIp: String?
    let lease: Lease?
    let peers: [Peer]?

    static func decode(_ data: Data?) -> TunnelSnapshot? {
        guard let data,
              let object = try? JSONSerialization.jsonObject(with: data) as? [String: Any],
              let state = object["state"] as? String, !state.isEmpty else {
            return nil
        }
        let leaseObject = object["lease"] as? [String: Any]
        let lease = leaseObject.map { leaseObject in
            Lease(
                network: leaseObject["network"] as? String ?? "",
                remainingSeconds: intValue(leaseObject["remaining_seconds"]),
                members: (leaseObject["members"] as? [[String: Any]])?.map { member in
                    Member(
                        name: member["name"] as? String ?? "",
                        virtualIp: member["virtual_ip"] as? String ?? ""
                    )
                }
            )
        }
        let peerObjects = object["peers"] as? [[String: Any]]
        let peers = peerObjects?.map { peer in
            Peer(
                name: peer["name"] as? String ?? "",
                virtualIp: peer["virtual_ip"] as? String ?? "",
                connected: (peer["connected"] as? Bool) ?? ((peer["connected"] as? NSNumber)?.boolValue ?? false),
                path: peer["path"] as? String,
                lanRoutes: peer["lan_routes"] as? [String]
            )
        }
        return TunnelSnapshot(
            state: state,
            mode: object["mode"] as? String,
            virtualIp: object["virtual_ip"] as? String,
            lease: lease,
            peers: peers
        )
    }

    private static func intValue(_ value: Any?) -> Int {
        if let number = value as? NSNumber { return number.intValue }
        if let value = value as? Int { return value }
        if let value = value as? String { return Int(value) ?? 0 }
        return 0
    }

    var controlSummary: String {
        if let lease {
            let remaining = lease.remainingSeconds > 0 ? "\(lease.remainingSeconds) 秒" : "已过期"
            return "\(lease.network) · \(remaining)"
        }
        switch mode {
        case "static": return "静态"
        case "control": return "无租约"
        default: return "—"
        }
    }

    var peerSummary: String {
        guard mode == "static" || mode == "control" else { return "—" }
        let all = peers ?? []
        let online = all.filter(\.connected)
        let relayed = online.filter { $0.path == "relay" }
        return "\(online.count)/\(all.count) 在线 · \(relayed.count) 中继"
    }
}
