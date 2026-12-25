import SwiftUI
import NetworkExtension
import Combine
import UIKit

@main
struct LtmeshApp: App {
    var body: some Scene {
        WindowGroup {
            ContentView()
        }
    }
}

final class VPNController: ObservableObject {
    static let providerBundleID = "com.ltmesh.ios.tunnel"
    @Published var status: NEVPNStatus = .disconnected
    @Published var manager: NETunnelProviderManager?
    private var statusObserver: NSObjectProtocol?

    init() {
        loadManager()
    }

    deinit {
        if let observer = statusObserver {
            NotificationCenter.default.removeObserver(observer)
        }
    }

    func loadManager() {
        NETunnelProviderManager.loadAllFromPreferences { [weak self] managers, _ in
            DispatchQueue.main.async {
                guard let self else { return }
                if let manager = managers?.first(where: {
                    ($0.protocolConfiguration as? NETunnelProviderProtocol)?.providerBundleIdentifier == Self.providerBundleID
                }) {
                    self.attach(manager)
                }
            }
        }
    }

    private func attach(_ manager: NETunnelProviderManager) {
        self.manager = manager
        self.status = manager.connection.status
        if let observer = statusObserver {
            NotificationCenter.default.removeObserver(observer)
        }
        statusObserver = NotificationCenter.default.addObserver(
            forName: .NEVPNStatusDidChange,
            object: manager.connection,
            queue: .main
        ) { [weak self, weak manager] _ in
            guard let self, let manager else { return }
            self.status = manager.connection.status
        }
    }

    func connect(configJSON: String, completion: @escaping (Error?) -> Void) {
        NETunnelProviderManager.loadAllFromPreferences { [weak self] managers, error in
            if let error {
                completion(error)
                return
            }
            let manager = managers?.first(where: {
                ($0.protocolConfiguration as? NETunnelProviderProtocol)?.providerBundleIdentifier == Self.providerBundleID
            }) ?? NETunnelProviderManager()

            let protocolConfig: NETunnelProviderProtocol
            if let existing = manager.protocolConfiguration as? NETunnelProviderProtocol {
                protocolConfig = existing
            } else {
                protocolConfig = NETunnelProviderProtocol()
            }
            protocolConfig.providerBundleIdentifier = Self.providerBundleID
            protocolConfig.serverAddress = "ltmesh"
            protocolConfig.providerConfiguration = [SharedStorage.providerConfigKey: configJSON]
            manager.protocolConfiguration = protocolConfig
            manager.localizedDescription = "ltmesh"
            manager.isEnabled = true
            manager.isOnDemandEnabled = false

            manager.saveToPreferences { error in
                if let error {
                    completion(error)
                    return
                }
                manager.loadFromPreferences { error in
                    if let error {
                        completion(error)
                        return
                    }
                    DispatchQueue.main.async {
                        self?.attach(manager)
                    }
                    do {
                        try manager.connection.startVPNTunnel()
                        completion(nil)
                    } catch {
                        completion(error)
                    }
                }
            }
        }
    }

    func disconnect() {
        manager?.connection.stopVPNTunnel()
    }

    func sendProviderMessage(_ message: String, completion: @escaping (Data?) -> Void) {
        guard let session = manager?.connection as? NETunnelProviderSession else {
            completion(nil)
            return
        }
        do {
            try session.sendProviderMessage(Data(message.utf8)) { response in
                completion(response)
            }
        } catch {
            completion(nil)
        }
    }

    var statusText: String {
        switch status {
        case .connected: return "connected"
        case .connecting: return "connecting"
        case .disconnecting: return "disconnecting"
        case .reasserting: return "reasserting"
        case .disconnected: return "disconnected"
        case .invalid: return "invalid"
        @unknown default: return "unknown"
        }
    }
}

struct ContentView: View {
    private let core = LtmeshCore.shared
    @StateObject private var vpn = VPNController()

    @State private var prepared = false
    @State private var appGroupAvailable = true
    @State private var storageWarning = ""
    @State private var name = "ios-\(UIDevice.current.name)"
    @State private var control = ""
    @State private var controlKey = ""
    @State private var network = ""
    @State private var preferredIP = ""
    @State private var rendezvous = ""
    @State private var rendezvousKey = ""
    @State private var relay = ""
    @State private var relayKey = ""
    @State private var forceRelay = true
    @State private var advanced = ""
    @State private var inviteLinkInput = ""
    @State private var pendingInviteConfig = ""
    @State private var publicKey = ""
    @State private var message = ""
    @State private var logs = ""

    var body: some View {
        NavigationView {
            Form {
                Section("Identity") {
                    Text(publicKey.isEmpty ? "Initializing..." : publicKey)
                        .font(.system(.footnote, design: .monospaced))
                        .textSelection(.enabled)
                    if !storageWarning.isEmpty {
                        Text(storageWarning).font(.footnote).foregroundColor(.orange)
                    }
                }
                Section("One-click join") {
                    TextField("Paste invite link (ltmesh://join?...)", text: $inviteLinkInput)
                        .autocapitalization(.none)
                        .autocorrectionDisabled()
                    Button("Import invite and connect") {
                        importInviteLink(inviteLinkInput)
                    }
                    Text("Or open a ltmesh:// join link/QR on this device.")
                        .font(.caption)
                        .foregroundColor(.secondary)
                }
                Section("Node") {
                    TextField("Node name", text: $name)
                    TextField("Control address (host:port)", text: $control)
                        .autocapitalization(.none)
                    TextField("Control public key (64 hex)", text: $controlKey)
                        .autocapitalization(.none)
                    TextField("Network id", text: $network)
                    TextField("Preferred virtual IP (optional)", text: $preferredIP)
                        .autocapitalization(.none)
                    TextField("Rendezvous address (host:port)", text: $rendezvous)
                        .autocapitalization(.none)
                    TextField("Rendezvous public key (64 hex)", text: $rendezvousKey)
                        .autocapitalization(.none)
                    TextField("Relay address (host:port)", text: $relay)
                        .autocapitalization(.none)
                    TextField("Relay public key (64 hex)", text: $relayKey)
                        .autocapitalization(.none)
                    Toggle("Force relay (skip direct P2P)", isOn: $forceRelay)
                    Text("Advanced / static JSON (optional, overrides form)")
                        .font(.footnote)
                    TextEditor(text: $advanced)
                        .frame(minHeight: 80)
                        .font(.system(.footnote, design: .monospaced))
                }
                Section("VPN") {
                    HStack {
                        Text("Status")
                        Spacer()
                        Text(vpn.statusText).foregroundColor(statusColor)
                    }
                    Button("Save") { saveConfig() }
                    Button("Connect") { connect() }
                        .disabled(vpn.status == .connected || vpn.status == .connecting)
                    Button("Disconnect") { vpn.disconnect() }
                        .disabled(vpn.status == .disconnected || vpn.status == .invalid)
                    Button("Refresh extension status/logs") { refreshExtension() }
                }
                Section("Logs") {
                    Text(logs.isEmpty ? "No logs" : logs)
                        .font(.system(.caption, design: .monospaced))
                        .textSelection(.enabled)
                }
                if !message.isEmpty {
                    Section("Message") {
                        Text(message).font(.footnote)
                    }
                }
            }
            .navigationTitle("ltmesh")
            .onAppear { prepare() }
            .onOpenURL { url in importInviteLink(url.absoluteString) }
        }
    }

    private var statusColor: Color {
        switch vpn.status {
        case .connected: return .green
        case .connecting, .reasserting: return .orange
        case .disconnecting: return .orange
        default: return .secondary
        }
    }

    private func prepare() {
        guard !prepared else { return }
        prepared = true
        do {
            let storage = try SharedStorage.configPath()
            let identity = try SharedStorage.identityPath()
            appGroupAvailable = storage.appGroupAvailable && identity.appGroupAvailable
            if !appGroupAvailable {
                storageWarning = "App Group container unavailable. The extension receives config via providerConfiguration and uses its own identity path; check the extension logs."
            }
            _ = try core.initialize(configPath: storage.path, identityPath: identity.path, name: name)
            publicKey = try core.publicKey()
            let config = try core.loadConfig()
            if !config.isEmpty {
                apply(config)
            }
            if !pendingInviteConfig.isEmpty {
                let pending = pendingInviteConfig
                pendingInviteConfig = ""
                advanced = pending
                message = "Invite imported; connecting..."
                connect()
            }
        } catch {
            message = error.localizedDescription
        }
    }

    private func importInviteLink(_ rawLink: String) {
        let link = rawLink.trimmingCharacters(in: .whitespacesAndNewlines)
        if link.isEmpty {
            message = "Paste a ltmesh:// join link first"
            return
        }
        do {
            let profile = try parseJoinLink(link)
            guard let control = profile["control"] as? String,
                  let controlKey = profile["control_key"] as? String,
                  let network = profile["network"] as? String,
                  let invite = profile["invite"] as? String,
                  !control.isEmpty, !controlKey.isEmpty, !network.isEmpty, !invite.isEmpty else {
                throw CoreError.message("incomplete join profile")
            }
            let relay = profile["relay"] as? String ?? ""
            let relayKey = profile["relay_key"] as? String ?? ""
            let rendezvous = profile["rendezvous"] as? String ?? ""
            let serverKey = profile["server_key"] as? String ?? ""
            if relay.isEmpty && rendezvous.isEmpty {
                throw CoreError.message("join profile needs relay or rendezvous")
            }
            var config: [String: Any] = [
                "name": (profile["name"] as? String).flatMap { $0.isEmpty ? nil : $0 } ?? name,
                "control": control,
                "control_key": controlKey,
                "network": network,
                "invite": invite,
            ]
            if !rendezvous.isEmpty {
                config["rendezvous"] = rendezvous
                config["server_key"] = serverKey
            }
            if !relay.isEmpty {
                config["relay"] = relay
                config["relay_key"] = relayKey
                if (profile["force_relay"] as? NSNumber)?.boolValue == true {
                    config["force_relay"] = true
                }
            }
            let data = try JSONSerialization.data(withJSONObject: config, options: [.sortedKeys])
            guard let text = String(data: data, encoding: .utf8) else {
                throw CoreError.message("unable to encode join profile")
            }
            _ = try core.validateConfig(text)
            inviteLinkInput = ""
            if !prepared {
                pendingInviteConfig = text
                message = "Invite imported; initializing identity..."
                return
            }
            if vpn.status == .connected || vpn.status == .connecting {
                message = "Disconnect the current VPN before importing a new invite"
                return
            }
            advanced = text
            message = "Invite imported; connecting..."
            connect()
        } catch {
            message = error.localizedDescription
        }
    }

    private func parseJoinLink(_ link: String) throws -> [String: Any] {
        guard let components = URLComponents(string: link),
              components.scheme == "ltmesh", components.host == "join",
              let encoded = components.queryItems?.first(where: { $0.name == "profile" })?.value,
              !encoded.isEmpty else {
            throw CoreError.message("not a valid ltmesh://join link")
        }
        var base64 = encoded
            .replacingOccurrences(of: "-", with: "+")
            .replacingOccurrences(of: "_", with: "/")
        let padding = (4 - base64.count % 4) % 4
        if padding > 0 { base64 += String(repeating: "=", count: padding) }
        guard let data = Data(base64Encoded: base64),
              let profile = try JSONSerialization.jsonObject(with: data) as? [String: Any],
              (profile["v"] as? NSNumber)?.intValue == 1 else {
            throw CoreError.message("invalid join profile payload")
        }
        return profile
    }

    private func apply(_ config: String) {
        guard let data = config.data(using: .utf8),
              let object = try? JSONSerialization.jsonObject(with: data) as? [String: Any] else {
            return
        }
        if object["control"] as? String == nil || object["peers"] != nil || object["services"] != nil || object["lan_routes"] != nil || object["invite"] != nil {
            advanced = config
            return
        }
        name = object["name"] as? String ?? name
        control = object["control"] as? String ?? ""
        controlKey = object["control_key"] as? String ?? ""
        network = object["network"] as? String ?? ""
        preferredIP = object["preferred_virtual_ip"] as? String ?? ""
        rendezvous = object["rendezvous"] as? String ?? ""
        rendezvousKey = object["server_key"] as? String ?? ""
        relay = object["relay"] as? String ?? ""
        relayKey = object["relay_key"] as? String ?? ""
        forceRelay = object["force_relay"] as? Bool ?? false
    }

    private func buildConfig() throws -> String {
        let trimmed = advanced.trimmingCharacters(in: .whitespacesAndNewlines)
        if !trimmed.isEmpty {
            _ = try core.validateConfig(trimmed)
            return trimmed
        }
        var object: [String: Any] = [
            "name": name,
            "control": control,
            "control_key": controlKey,
            "network": network,
        ]
        if !preferredIP.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
            object["preferred_virtual_ip"] = preferredIP
        }
        if !rendezvous.isEmpty {
            object["rendezvous"] = rendezvous
            object["server_key"] = rendezvousKey
        }
        if !relay.isEmpty {
            object["relay"] = relay
            object["relay_key"] = relayKey
        }
        if forceRelay {
            object["force_relay"] = true
        }
        let data = try JSONSerialization.data(withJSONObject: object, options: [.sortedKeys])
        guard let text = String(data: data, encoding: .utf8) else {
            throw CoreError.message("unable to encode config")
        }
        _ = try core.validateConfig(text)
        return text
    }

    private func saveConfig() {
        do {
            let config = try buildConfig()
            try core.saveConfig(config)
            message = "Configuration saved"
        } catch {
            message = error.localizedDescription
        }
    }

    private func connect() {
        do {
            let config = try buildConfig()
            try core.saveConfig(config)
            message = "Configuring VPN..."
            vpn.connect(configJSON: config) { error in
                DispatchQueue.main.async {
                    if let error {
                        message = "VPN start failed: \(error.localizedDescription)"
                    } else {
                        message = "VPN connection requested"
                    }
                }
            }
        } catch {
            message = error.localizedDescription
        }
    }

    private func refreshExtension() {
        vpn.sendProviderMessage("status") { data in
            var text = "extension did not respond"
            if let data, let object = try? JSONSerialization.jsonObject(with: data) as? [String: Any] {
                text = (object["state"] as? String) ?? "status unavailable"
                if let peers = object["peers"] as? [[String: Any]] {
                    for peer in peers {
                        let pname = peer["name"] as? String ?? "peer"
                        let path = peer["path"] as? String ?? ""
                        text += "\n\(pname): \(path)"
                    }
                }
                if let error = object["error"] as? String, !error.isEmpty {
                    text += "\nerror: \(error)"
                }
            }
            vpn.sendProviderMessage("logs") { logData in
                var logText = ""
                if let logData,
                   let object = try? JSONSerialization.jsonObject(with: logData) as? [String: Any],
                   let entries = object["entries"] as? [[String: Any]] {
                    logText = entries.map { entry in
                        let time = entry["time"] as? String ?? ""
                        let level = entry["level"] as? String ?? ""
                        let line = entry["message"] as? String ?? entry["line"] as? String ?? ""
                        return "\(time) \(level) \(line)"
                    }.joined(separator: "\n")
                }
                DispatchQueue.main.async {
                    logs = "\(text)\n\n\(logText)"
                }
            }
        }
    }
}
