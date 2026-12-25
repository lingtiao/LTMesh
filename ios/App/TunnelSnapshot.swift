import Foundation

/// Only read display fields from PacketTunnel's status response, never configuration.
struct TunnelSnapshot: Decodable {
    struct Lease: Decodable {
        let network: String
        let remainingSeconds: Int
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
        guard let data else { return nil }
        let decoder = JSONDecoder()
        decoder.keyDecodingStrategy = .convertFromSnakeCase
        return try? decoder.decode(Self.self, from: data)
    }

    var controlSummary: String {
        if let lease {
            let remaining = lease.remainingSeconds > 0 ? "\(lease.remainingSeconds)s" : "Expired"
            return "\(lease.network) · \(remaining)"
        }
        switch mode {
        case "static": return "Static"
        case "control": return "No lease"
        default: return "—"
        }
    }

    var peerSummary: String {
        guard mode == "static" || mode == "control" else { return "—" }
        let all = peers ?? []
        let online = all.filter(\.connected)
        let relayed = online.filter { $0.path == "relay" }
        return "\(online.count)/\(all.count) online · \(relayed.count) relay"
    }
}
