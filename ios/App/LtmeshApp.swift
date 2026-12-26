import SwiftUI
import Foundation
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
    static let providerBundleID = "top.lt12138.ltmesh.tunnel"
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
            protocolConfig.serverAddress = "LTMesh"
            protocolConfig.providerConfiguration = [SharedStorage.providerConfigKey: configJSON]
            manager.protocolConfiguration = protocolConfig
            manager.localizedDescription = "LTMesh"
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
        case .connected: return "已连接"
        case .connecting: return "连接中"
        case .disconnecting: return "断开中"
        case .reasserting: return "重新连接中"
        case .disconnected: return "未连接"
        case .invalid: return "无效"
        @unknown default: return "未知"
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
    @State private var profiles: [NetworkProfile] = []
    @State private var selectedProfileID = ""
    @State private var joinCode = ""
    @State private var codeServer = "https://control.lt12138.top"

    private var canImport: Bool {
        !starting && (vpn.status == .disconnected || vpn.status == .invalid)
    }

    var body: some View {
        NavigationView {
            ScrollView {
                VStack(alignment: .leading, spacing: 16) {
                    Dashboard(vpn: vpn, snapshot: snapshot, starting: starting,
                              refresh: refreshExtension, connect: connect)
                    networkCard
                    if !message.isEmpty {
                        Text(message).font(.callout).foregroundColor(.secondary)
                    }
                    if !storageWarning.isEmpty {
                        Text(storageWarning).font(.footnote).foregroundColor(.orange)
                    }
                    joinCard
                    Text("设置").font(.title2.bold())
                    settingsCard
                    Button { saveConfig() } label: { Label("保存配置", systemImage: "square.and.arrow.down") }
                        .buttonStyle(.bordered).disabled(starting)
                }
                .padding(16)
            }
            .background(Color(uiColor: .systemGroupedBackground))
            .navigationTitle("LTMesh")
            .onAppear { prepare() }
            .onOpenURL { url in importInviteLink(url.absoluteString) }
            .onChange(of: vpn.status) { _ in
                message = ""
                logs = ""
                refreshExtension()
                DispatchQueue.main.asyncAfter(deadline: .now() + 1.5) {
                    if vpn.status == .connected { refreshExtension() }
                }
            }
            .onChange(of: scenePhase) { phase in
                if phase == .active { refreshExtension() }
            }
            .onChange(of: selectedProfileID) { _ in
                selectProfile()
            }
            .onReceive(Timer.publish(every: 15, on: .main, in: .common).autoconnect()) { _ in
                if scenePhase == .active && vpn.status == .connected { refreshExtension() }
            }
        }
        .navigationViewStyle(.stack)
        .tint(.blue)
    }

    private var networkCard: some View {
        VStack(alignment: .leading, spacing: 10) {
            Label("网络", systemImage: "square.stack.3d.up").font(.headline)
            if profiles.isEmpty {
                Text("还没有保存的网络。").font(.footnote).foregroundColor(.secondary)
            } else {
                Picker("当前网络", selection: $selectedProfileID) {
                    ForEach(profiles) { profile in
                        Text(profile.name).tag(profile.id)
                    }
                }
                .pickerStyle(.menu)
                .disabled(vpn.status != .disconnected && vpn.status != .invalid)
                if vpn.status == .connected {
                    Text("切换网络前请先断开当前 VPN；同一时间只运行一个网络。")
                        .font(.footnote).foregroundColor(.secondary)
                }
            }
            TextField("服务器地址（数字码查询）", text: $codeServer)
                .textFieldStyle(.roundedBorder)
                .textInputAutocapitalization(.never)
                .disableAutocorrection(true)
            TextField("10 位数字加入码", text: $joinCode)
                .textFieldStyle(.roundedBorder)
                .keyboardType(.numberPad)
                .textInputAutocapitalization(.never)
                .disableAutocorrection(true)
            Button {
                addNetworkByCode()
            } label: {
                Label("添加网络", systemImage: "plus.circle")
            }
            .buttonStyle(.bordered)
            .disabled(vpn.status != .disconnected && vpn.status != .invalid)
            Text("数字码由控制面管理后台生成；添加后可在此切换网络。")
                .font(.footnote).foregroundColor(.secondary)
        }
        .meshCard()
    }

    private var joinCard: some View {
        VStack(alignment: .leading, spacing: 8) {
            Label("一键加入", systemImage: "link").font(.headline)
            SecureField("粘贴 LTMesh 邀请链接", text: $inviteLinkInput)
                .textFieldStyle(.roundedBorder)
                .textInputAutocapitalization(.never)
                .disableAutocorrection(true)
            Button { importInviteLink(inviteLinkInput) } label: { Label("导入邀请并连接", systemImage: "link.badge.plus") }
                .buttonStyle(.bordered)
                .disabled(!canImport || inviteLinkInput.isEmpty)
            if !canImport {
                Text("请先断开当前 VPN，再导入新邀请。").font(.footnote)
            }
            if !inviteConfig.isEmpty {
                Text("正在使用导入的配置，手动设置暂不可用。")
                    .font(.footnote).foregroundColor(.secondary)
                Button { inviteConfig = "" } label: { Label("切换为手动设置", systemImage: "slider.horizontal.3") }
                    .disabled(!canImport)
            }
        }
        .meshCard()
    }

    private var settingsCard: some View {
        VStack(alignment: .leading, spacing: 16) {
            DisclosureGroup("身份") {
                VStack(alignment: .leading, spacing: 8) {
                    Text("公钥").font(.caption).foregroundColor(.secondary)
                    Text(publicKey.isEmpty ? "初始化中…" : publicKey)
                        .font(.system(.footnote, design: .monospaced))
                        .textSelection(.enabled)
                    TextField("节点名称", text: $name).disabled(manualFieldsInactive)
                }.padding(.top, 8)
            }
            Divider()
            DisclosureGroup("网络") {
                VStack(spacing: 8) {
                    TextField("控制面地址（主机:端口）", text: $control)
                    TextField("控制面公钥（64 位十六进制）", text: $controlKey)
                    TextField("网络 ID", text: $network)
                    TextField("首选虚拟 IP（可选）", text: $preferredIP)
                    TextField("打洞服务地址（主机:端口）", text: $rendezvous)
                    TextField("打洞服务公钥（64 位十六进制）", text: $rendezvousKey)
                    TextField("中继地址（主机:端口）", text: $relay)
                    TextField("中继公钥（64 位十六进制）", text: $relayKey)
                }.padding(.top, 8).disabled(manualFieldsInactive)
            }
            Divider()
            DisclosureGroup("路由") { routes }
            Divider()
            DisclosureGroup("高级 JSON") {
                VStack(alignment: .leading, spacing: 8) {
                    Text("非空 JSON 会覆盖表单；清空后使用手动设置。")
                        .font(.footnote).foregroundColor(.secondary)
                    TextEditor(text: $advanced)
                        .frame(minHeight: 160)
                        .font(.system(.footnote, design: .monospaced))
                        .privacySensitive()
                        .disabled(!inviteConfig.isEmpty)
                }.padding(.top, 8)
            }
            Divider()
            DisclosureGroup("日志") {
                VStack(alignment: .leading, spacing: 8) {
                    Button { refreshLogs() } label: { Label("刷新扩展日志", systemImage: "arrow.clockwise") }
                        .disabled(vpn.status != .connected)
                    Text(logs.isEmpty ? "暂无日志" : logs)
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
            Toggle("强制使用中继（跳过直连 P2P）", isOn: $forceRelay)
                .disabled(manualFieldsInactive)
            Text("只有对端和已授权的 LAN 路由使用 VPN。")
                .font(.footnote).foregroundColor(.secondary)
            ForEach(snapshot?.peers ?? [], id: \.virtualIp) { peer in
                VStack(alignment: .leading, spacing: 8) {
                    Text("\(peer.name) · \(peer.virtualIp)/32").font(.subheadline.bold())
                    Text(peer.connected ? pathLabel(peer.path) : "离线")
                    if let routes = peer.lanRoutes, !routes.isEmpty {
                        Text(routes.joined(separator: ", "))
                    }
                }.font(.footnote)
            }
        }.padding(.top, 8)
    }

    private func pathLabel(_ path: String?) -> String {
        switch path {
        case "relay": return "中继"
        case "direct": return "直连"
        default: return path ?? "在线"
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
                storageWarning = "App Group 容器不可用；扩展将通过 providerConfiguration 接收配置并使用自己的身份路径，请检查扩展日志。"
            }
            _ = try core.initialize(configPath: storage.path, identityPath: identity.path, name: name)
            publicKey = try core.publicKey()
            let config = try core.loadConfig()
            let store = NetworkProfileStorage.load()
            profiles = store.profiles
            selectedProfileID = store.selected ?? ""
            if profiles.isEmpty && !config.isEmpty {
                upsertProfile(config)
            } else if let selected = profiles.first(where: { $0.id == selectedProfileID }) {
                apply(selected.config)
                try? core.saveConfig(selected.config)
            } else if let first = profiles.first {
                selectedProfileID = first.id
                apply(first.config)
                try? core.saveConfig(first.config)
                saveProfiles()
            } else if !config.isEmpty {
                apply(config)
            }
            if !pendingInviteConfig.isEmpty {
                let pending = pendingInviteConfig
                pendingInviteConfig = ""
                _ = try core.validateConfig(pending)
                upsertProfile(pending)
                apply(pending)
                message = "邀请已导入，正在连接…"
                connect()
            }
        } catch {
            message = error.localizedDescription
        }
    }

    private func importInviteLink(_ rawLink: String) {
        let link = rawLink.trimmingCharacters(in: .whitespacesAndNewlines)
        if link.isEmpty {
            message = "请先粘贴 LTMesh 邀请链接"
            return
        }
        do {
            let profile = try parseJoinLink(link)
            let text = try configFromProfile(profile)
            inviteLinkInput = ""
            if !prepared {
                pendingInviteConfig = text
                message = "邀请已导入，正在初始化身份…"
                return
            }
            guard canImport else {
                message = "请先断开当前 VPN 再导入新邀请"
                return
            }
            _ = try core.validateConfig(text)
            upsertProfile(text)
            apply(text)
            message = "邀请已导入，正在连接…"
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
            throw CoreError.message("不是有效的 LTMesh 邀请链接")
        }
        var base64 = encoded
            .replacingOccurrences(of: "-", with: "+")
            .replacingOccurrences(of: "_", with: "/")
        let padding = (4 - base64.count % 4) % 4
        if padding > 0 { base64 += String(repeating: "=", count: padding) }
        guard let data = Data(base64Encoded: base64),
              let profile = try JSONSerialization.jsonObject(with: data) as? [String: Any],
              (profile["v"] as? NSNumber)?.intValue == 1 else {
            throw CoreError.message("邀请内容无效")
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
            inviteConfig = ""
            advanced = config
            return
        } else {
            inviteConfig = ""
            advanced = ""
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
            throw CoreError.message("无法编码配置")
        }
        _ = try core.validateConfig(text)
        return text
    }

    private func saveConfig() {
        do {
            let config = try buildConfig()
            try core.saveConfig(config)
            upsertProfile(config)
            message = "配置已保存"
        } catch {
            message = error.localizedDescription
        }
    }

    private func configFromProfile(_ profile: [String: Any]) throws -> String {
        guard (profile["v"] as? NSNumber)?.intValue == 1,
              let control = profile["control"] as? String,
              let controlKey = profile["control_key"] as? String,
              let network = profile["network"] as? String,
              let invite = profile["invite"] as? String,
              !control.isEmpty, !controlKey.isEmpty, !network.isEmpty, !invite.isEmpty else {
            throw CoreError.message("邀请信息不完整")
        }
        let relay = profile["relay"] as? String ?? ""
        let relayKey = profile["relay_key"] as? String ?? ""
        let rendezvous = profile["rendezvous"] as? String ?? ""
        let serverKey = profile["server_key"] as? String ?? ""
        if relay.isEmpty && rendezvous.isEmpty {
            throw CoreError.message("邀请需要包含 relay 或 rendezvous")
        }
        var object: [String: Any] = [
            "name": (profile["name"] as? String).flatMap { $0.isEmpty ? nil : $0 } ?? name,
            "control": control,
            "control_key": controlKey,
            "network": network,
            "invite": invite,
        ]
        if !rendezvous.isEmpty {
            object["rendezvous"] = rendezvous
            object["server_key"] = serverKey
        }
        if !relay.isEmpty {
            object["relay"] = relay
            object["relay_key"] = relayKey
            if (profile["force_relay"] as? NSNumber)?.boolValue == true {
                object["force_relay"] = true
            }
        }
        let data = try JSONSerialization.data(withJSONObject: object, options: [.sortedKeys])
        guard let text = String(data: data, encoding: .utf8) else {
            throw CoreError.message("无法编码邀请信息")
        }
        return text
    }

    private func addNetworkByCode() {
        let code = joinCode.trimmingCharacters(in: .whitespacesAndNewlines)
        guard code.count == 10, code.allSatisfy({ $0.isNumber }) else {
            message = "请输入 10 位数字加入码"
            return
        }
        var server = codeServer.trimmingCharacters(in: .whitespacesAndNewlines)
        if !server.contains("://") { server = "https://" + server }
        guard let url = URL(string: server + "/api/join-codes/" + code) else {
            message = "服务器地址无效"
            return
        }
        message = "正在查询数字码…"
        URLSession.shared.dataTask(with: url) { data, response, error in
            DispatchQueue.main.async {
                if let error {
                    message = "数字码查询失败：\(error.localizedDescription)"
                    return
                }
                guard let http = response as? HTTPURLResponse, http.statusCode == 200,
                      let data,
                      let profile = try? JSONSerialization.jsonObject(with: data) as? [String: Any] else {
                    message = "数字码无效或已过期"
                    return
                }
                do {
                    let text = try configFromProfile(profile)
                    _ = try core.validateConfig(text)
                    upsertProfile(text)
                    apply(text)
                    try? core.saveConfig(text)
                    joinCode = ""
                    message = "网络已添加；请点击连接"
                } catch {
                    message = error.localizedDescription
                }
            }
        }.resume()
    }

    private func upsertProfile(_ config: String) {
        guard let data = config.data(using: .utf8),
              let object = try? JSONSerialization.jsonObject(with: data) as? [String: Any] else {
            return
        }
        let network = object["network"] as? String ?? "default"
        let id = profiles.first(where: { $0.network == network })?.id ?? UUID().uuidString
        let profile = NetworkProfile(id: id, name: network, network: network, config: config)
        if let index = profiles.firstIndex(where: { $0.id == id }) {
            profiles[index] = profile
        } else {
            profiles.append(profile)
        }
        selectedProfileID = id
        saveProfiles()
    }

    private func saveProfiles() {
        var store = NetworkProfileStore()
        store.profiles = profiles
        store.selected = selectedProfileID
        NetworkProfileStorage.save(store)
    }

    private func selectProfile() {
        guard !profiles.isEmpty,
              let profile = profiles.first(where: { $0.id == selectedProfileID }) else {
            return
        }
        guard vpn.status == .disconnected || vpn.status == .invalid else {
            message = "请先断开当前 VPN 再切换网络"
            return
        }
        apply(profile.config)
        try? core.saveConfig(profile.config)
        saveProfiles()
    }

    private func clearInviteAfterConnect() {
        guard !inviteConfig.isEmpty,
              let data = inviteConfig.data(using: .utf8),
              var object = try? JSONSerialization.jsonObject(with: data) as? [String: Any] else {
            return
        }
        object.removeValue(forKey: "invite")
        guard let cleaned = try? JSONSerialization.data(withJSONObject: object, options: [.sortedKeys]),
              let text = String(data: cleaned, encoding: .utf8) else { return }
        try? core.saveConfig(text)
        upsertProfile(text)
        inviteConfig = ""
    }

    private func connect() {
        do {
            let config = try buildConfig()
            try core.saveConfig(config)
            message = "正在配置 VPN…"
            starting = true
            vpn.connect(configJSON: config) { error in
                DispatchQueue.main.async {
                    starting = false
                    if let error {
                        message = "VPN 启动失败：\(error.localizedDescription)"
                    } else {
                        message = ""
                        clearInviteAfterConnect()
                    }
                }
            }
        } catch {
            message = error.localizedDescription
        }
    }

    private func sharedFile(_ name: String) -> URL? {
        guard let base = try? SharedStorage.base() else { return nil }
        return base.url.appendingPathComponent(name)
    }

    private func readSharedStatus() -> TunnelSnapshot? {
        guard let path = sharedFile(SharedStorage.statusFileName),
              let attributes = try? FileManager.default.attributesOfItem(atPath: path.path),
              let modified = attributes[.modificationDate] as? Date,
              Date().timeIntervalSince(modified) < 10,
              let data = try? Data(contentsOf: path) else {
            return nil
        }
        return TunnelSnapshot.decode(data)
    }

    private func parseLogs(_ data: Data?) -> String {
        guard let data,
              let object = try? JSONSerialization.jsonObject(with: data) as? [String: Any],
              let entries = object["entries"] as? [[String: Any]] else {
            return "无法获取扩展日志"
        }
        return entries.map { entry in
            let time = entry["time"] as? String ?? ""
            let level = entry["level"] as? String ?? ""
            let line = entry["message"] as? String ?? entry["line"] as? String ?? ""
            return "\(time) \(level) \(line)"
        }.joined(separator: "\n")
    }

    private func refreshExtension() {
        let id = UUID()
        requestID = id
        guard vpn.status == .connected else {
            snapshot = nil
            return
        }
        if let shared = readSharedStatus() {
            snapshot = shared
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
        if let path = sharedFile(SharedStorage.logsFileName),
           let data = try? Data(contentsOf: path) {
            let text = parseLogs(data)
            if vpn.status == .connected { logs = text }
            return
        }
        vpn.sendProviderMessage("logs") { data in
            let text = parseLogs(data)
            DispatchQueue.main.async {
                if vpn.status == .connected { logs = text }
            }
        }
    }
}
