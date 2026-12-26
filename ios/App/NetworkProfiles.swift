import Foundation

/// One saved network profile. The config is the same client JSON accepted by
/// the PacketTunnel extension; profiles are switched by restarting the VPN.
struct NetworkProfile: Codable, Identifiable {
    let id: String
    var name: String
    var network: String
    var config: String
}

struct NetworkProfileStore: Codable {
    var profiles: [NetworkProfile] = []
    var selected: String?
}

enum NetworkProfileStorage {
    static let fileName = "networks.json"

    static func load() -> NetworkProfileStore {
        guard let base = try? SharedStorage.base() else { return NetworkProfileStore() }
        let url = base.url.appendingPathComponent(fileName)
        guard let data = try? Data(contentsOf: url),
              let store = try? JSONDecoder().decode(NetworkProfileStore.self, from: data) else {
            return NetworkProfileStore()
        }
        return store
    }

    static func save(_ store: NetworkProfileStore) {
        guard let base = try? SharedStorage.base() else { return }
        let url = base.url.appendingPathComponent(fileName)
        guard let data = try? JSONEncoder().encode(store) else { return }
        try? data.write(to: url, options: .atomic)
        SharedStorage.secureFile(url.path)
    }
}
