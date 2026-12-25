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

    @Environment(\.scenePhase) private var scenePhase
    @State private var snapshot: TunnelSnapshot?
    @State private var starting = false
    @State private var requestID = UUID()
    @State private var inviteConfig = ""

    private var canImport: Bool {
        !starting && (vpn.status == .disconnected || vpn.status == .invalid)
    }

    var body: some View {
        NavigationView {
            ScrollView {
                VStack(alignment: .leading, spacing: 16) {
                    Dashboard(vpn: vpn, snapshot: snapshot, starting: starting,
                              refresh: refreshExtension, connect: connect)
                    if !message.isEmpty {
                        Text(message).font(.callout).foregroundColor(.secondary)
                    }
                    if !storageWarning.isEmpty {
                        Text(storageWarning).font(.footnote).foregroundColor(.orange)
                    }
                    joinCard
                    Text("Settings").font(.title2.bold())
                    settingsCard
                    Button("Save configuration") { saveConfig() }
                        .buttonStyle(.bordered).disabled(starting)
                }
                .padding(16)
            }
            .background(Color(uiColor: .systemGroupedBackground))
            .navigationTitle("ltmesh")
            .onAppear { prepare() }
            .onOpenURL { url in importInviteLink(url.absoluteString) }
            .onChange(of: vpn.status) { _ in
                message = ""
                logs = ""
                refreshExtension()
            }
            .onChange(of: scenePhase) { phase in
                if phase == .active { refreshExtension() }
            }
            .onReceive(Timer.publish(every: 15, on: .main, in: .common).autoconnect()) { _ in
                if scenePhase == .active && vpn.status == .connected { refreshExtension() }
            }
        }
        .navigationViewStyle(.stack)
        .tint(.blue)
    }

    private var joinCard: some View {
        VStack(alignment: .leading, spacing: 8) {
            Label("One-click join", systemImage: "link").font(.headline)
            SecureField("Paste ltmesh://join link", text: $inviteLinkInput)
                .textFieldStyle(.roundedBorder)
                .textInputAutocapitalization(.never)
                .disableAutocorrection(true)
            Button("Import invite and connect") { importInviteLink(inviteLinkInput) }
                .buttonStyle(.bordered)
                .disabled(!canImport || inviteLinkInput.isEmpty)
            if !canImport {
                Text("Disconnect before joining another network.").font(.footnote)
            }
            if !inviteConfig.isEmpty {
                Text("Using imported configuration. Manual settings are inactive.")
                    .font(.footnote).foregroundColor(.secondary)
                Button("Switch to manual settings") { inviteConfig = "" }
                    .disabled(!canImport)
            }
        }
        .meshCard()
    }

    private var settingsCard: some View {
        VStack(alignment: .leading, spacing: 16) {
            DisclosureGroup("Identity") {
                VStack(alignment: .leading, spacing: 8) {
                    Text("Public key").font(.caption).foregroundColor(.secondary)
                    Text(publicKey.isEmpty ? "Initializing…" : publicKey)
                        .font(.system(.footnote, design: .monospaced))
                        .textSelection(.enabled)
                    TextField("Node name", text: $name).disabled(manualFieldsInactive)
                }.padding(.top, 8)
            }
            Divider()
            DisclosureGroup("Network") {
                VStack(spacing: 8) {
                    TextField("Control address (host:port)", text: $control)
                    TextField("Control public key (64 hex)", text: $controlKey)
                    TextField("Network ID", text: $network)
                    TextField("Preferred virtual IP (optional)", text: $preferredIP)
                    TextField("Rendezvous address (host:port)", text: $rendezvous)
                    TextField("Rendezvous public key (64 hex)", text: $rendezvousKey)
                    TextField("Relay address (host:port)", text: $relay)
                    TextField("Relay public key (64 hex)", text: $relayKey)
                }.padding(.top, 8).disabled(manualFieldsInactive)
            }
            Divider()
            DisclosureGroup("Routes") { routes }
            Divider()
            DisclosureGroup("Advanced JSON") {
                VStack(alignment: .leading, spacing: 8) {
                    Text("Non-empty JSON overrides the form. Clear it to use manual fields.")
                        .font(.footnote).foregroundColor(.secondary)
                    TextEditor(text: $advanced)
                        .frame(minHeight: 160)
                        .font(.system(.footnote, design: .monospaced))
                        .privacySensitive()
                        .disabled(!inviteConfig.isEmpty)
                }.padding(.top, 8)
            }
            Divider()
            DisclosureGroup("Logs") {
                VStack(alignment: .leading, spacing: 8) {
                    Button("Refresh extension logs") { refreshLogs() }
                        .disabled(vpn.status != .connected)
                    Text(logs.isEmpty ? "No logs" : logs)
                        .font(.system(.caption, design: .monospaced))
                        .textSelection(.enabled)
                }.padding(.top, 8)
            }
        }
        .textFieldStyle(.roundedBorder)
        .textInputAutocapitalization(.never)
        .disableAutocorrection(true)
        .meshCard()
    }

    private var manualFieldsInactive: Bool {
        !inviteConfig.isEmpty || !advanced.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
    }

    private var routes: some View {
        VStack(alignment: .leading, spacing: 8) {
            Toggle("Force relay (skip direct P2P)", isOn: $forceRelay)
                .disabled(manualFieldsInactive)
            Text("Only peers and authorized LAN routes use the VPN.")
                .font(.footnote).foregroundColor(.secondary)
            ForEach(snapshot?.peers ?? [], id: \.virtualIp) { peer in
                VStack(alignment: .leading, spacing: 8) {
                    Text("\(peer.name) · \(peer.virtualIp)/32").font(.subheadline.bold())
                    Text(peer.connected ? (peer.path ?? "Online") : "Offline")
                    if let routes = peer.lanRoutes, !routes.isEmpty {
                        Text(routes.joined(separator: ", "))
                    }
                }.font(.footnote)
            }
        }.padding(.top, 8)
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
                _ = try core.validateConfig(pending)
                apply(pending)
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
            inviteLinkInput = ""
            if !prepared {
                pendingInviteConfig = text
                message = "Invite imported; initializing identity..."
                return
            }
            guard canImport else {
                message = "Disconnect the current VPN before importing a new invite"
                return
            }
            _ = try core.validateConfig(text)
            apply(text)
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
        if object["invite"] != nil {
            inviteConfig = config
            advanced = ""
        } else if object["control"] as? String == nil || object["peers"] != nil || object["services"] != nil || object["lan_routes"] != nil {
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
        if !inviteConfig.isEmpty {
            _ = try core.validateConfig(inviteConfig)
            return inviteConfig
        }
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
            starting = true
            vpn.connect(configJSON: config) { error in
                DispatchQueue.main.async {
                    starting = false
                    if let error {
                        message = "VPN start failed: \(error.localizedDescription)"
                    } else {
                        message = ""
                    }
                }
            }
        } catch {
            message = error.localizedDescription
        }
    }

    private func refreshExtension() {
        let id = UUID()
        requestID = id
        guard vpn.status == .connected else {
            snapshot = nil
            return
        }
        vpn.sendProviderMessage("status") { data in
            let response = TunnelSnapshot.decode(data)
            DispatchQueue.main.async {
                guard requestID == id, vpn.status == .connected else { return }
                snapshot = response
            }
        }
    }

    private func refreshLogs() {
        vpn.sendProviderMessage("logs") { data in
            var text = "Extension logs unavailable"
            if let data,
               let object = try? JSONSerialization.jsonObject(with: data) as? [String: Any],
               let entries = object["entries"] as? [[String: Any]] {
                text = entries.map { entry in
                    let time = entry["time"] as? String ?? ""
                    let level = entry["level"] as? String ?? ""
                    let line = entry["message"] as? String ?? entry["line"] as? String ?? ""
                    return "\(time) \(level) \(line)"
                }.joined(separator: "\n")
            }
            DispatchQueue.main.async {
                if vpn.status == .connected { logs = text }
            }
        }
    }
}
