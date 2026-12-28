import Foundation
import NetworkExtension
import Darwin

final class PacketTunnelProvider: NEPacketTunnelProvider {
    private let core = LtmeshCore.shared
    private let ioQueue = DispatchQueue(label: "com.ltmesh.ios.packet-bridge")
    private let statusQueue = DispatchQueue(label: "com.ltmesh.ios.status")
    private let stateLock = NSLock()
    private var statusTimer: DispatchSourceTimer?

    private var running = false
    private var readSource: DispatchSourceRead?
    private var swiftFD: Int32 = -1
    private var packetsToCoreDrops: UInt64 = 0
    private var packetsToTunnelDrops: UInt64 = 0
    private var report = TunnelReport(id: UUID())
    private var startingID: UUID?

    private func isStarting(_ id: UUID) -> Bool {
        stateLock.lock()
        defer { stateLock.unlock() }
        return startingID == id
    }

    private func record(_ event: String, failed: Bool = false) {
        stateLock.lock()
        defer { stateLock.unlock() }
        report.record(event, failed: failed)
        NSLog("ltmesh: %@", event)
        guard let base = SharedStorage.appGroupBase() else { return }
        let url = base.appendingPathComponent(TunnelReport.fileName)
        do {
            try JSONEncoder().encode(report).write(to: url, options: .atomic)
            SharedStorage.secureFile(url.path)
        } catch {
            NSLog("ltmesh: cannot write tunnel startup report")
        }
    }

    private func failStart(_ stage: String, _ error: Error, _ completion: (Error?) -> Void) {
        let reason: String
        if case CoreError.message(let text) = error {
            reason = TunnelReport.coreReason(text)
        } else {
            reason = TunnelReport.systemReason(error)
        }
        let message = "\(stage)失败：\(reason)"
        record(message, failed: true)
        cleanupAfterFailure()
        completion(NSError(domain: TunnelReport.errorDomain, code: 1,
                           userInfo: [NSLocalizedDescriptionKey: message]))
    }

    override func startTunnel(options: [String: NSObject]?, completionHandler: @escaping (Error?) -> Void) {
        let attempt = options?[TunnelReport.attemptKey] as? String
        let id = attempt.flatMap { UUID(uuidString: $0) } ?? UUID()
        stateLock.lock()
        startingID = id
        report = TunnelReport(id: id)
        stateLock.unlock()
        record("扩展已启动，正在读取配置")
        let provider = protocolConfiguration as? NETunnelProviderProtocol
        let providerConfig = provider?.providerConfiguration?[SharedStorage.providerConfigKey] as? String

        let storage: (path: String, appGroupAvailable: Bool)
        let identity: (path: String, appGroupAvailable: Bool)
        do {
            storage = try SharedStorage.configPath()
            identity = try SharedStorage.identityPath()
        } catch {
            failStart("打开存储", error, completionHandler)
            return
        }
        if !storage.appGroupAvailable || !identity.appGroupAvailable {
            NSLog("ltmesh: App Group unavailable; using providerConfiguration config and extension-local identity path")
        }

        var configJSON = providerConfig ?? ""
        if configJSON.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
            do {
                configJSON = try core.loadConfig()
            } catch {
                // The engine is not initialized yet; read the App Group file
                // directly only to discover the config JSON.
                if let data = FileManager.default.contents(atPath: storage.path),
                   let text = String(data: data, encoding: .utf8) {
                    configJSON = text
                }
            }
        }
        guard !configJSON.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty else {
            failStart("读取配置", CoreError.message("no configuration"), completionHandler)
            return
        }

        let nodeName = (try? JSONSerialization.jsonObject(with: Data(configJSON.utf8)) as? [String: Any])?["name"] as? String ?? "ios-client"
        record("正在初始化身份和核心")
        do {
            _ = try core.initialize(configPath: storage.path, identityPath: identity.path, name: nodeName)
        } catch {
            failStart("初始化身份和核心", error, completionHandler)
            return
        }

        let config = configJSON
        DispatchQueue.global(qos: .userInitiated).async {
            guard self.isStarting(id) else { return completionHandler(CancellationError()) }
            let effective: String
            self.record("正在解析配置并获取控制面租约（静态模式跳过租约）")
            do {
                effective = try self.core.controlAcquireConfig(config)
            } catch {
                guard self.isStarting(id) else { return completionHandler(CancellationError()) }
                self.failStart("获取有效配置", error, completionHandler)
                return
            }
            guard self.isStarting(id) else { return completionHandler(CancellationError()) }
            self.record("正在准备虚拟地址和路由")
            do {
                let vpn = try self.core.prepareVPN(effective)
                let settings = try self.makeSettings(vpn)
                DispatchQueue.main.async {
                    guard self.isStarting(id) else { return completionHandler(CancellationError()) }
                    self.record("正在应用 iOS 网络设置")
                    self.setTunnelNetworkSettings(settings) { error in
                        guard self.isStarting(id) else { return completionHandler(CancellationError()) }
                        if let error {
                            self.failStart("应用 iOS 网络设置", error, completionHandler)
                            return
                        }
                        do {
                            self.record("正在启动分组通道")
                            try self.startPacketBridge(effective: effective)
                            self.record("分组通道已启动")
                            completionHandler(nil)
                        } catch {
                            self.failStart("启动分组通道", error, completionHandler)
                        }
                    }
                }
            } catch {
                guard self.isStarting(id) else { return completionHandler(CancellationError()) }
                self.failStart("准备虚拟地址和路由", error, completionHandler)
            }
        }
    }

    func makeSettings(_ vpn: [String: Any]) throws -> NEPacketTunnelNetworkSettings {
        guard let virtualIP = vpn["virtual_ip"] as? String,
              let routes = vpn["routes"] as? [String],
              let mtuValue = vpn["mtu"] as? NSNumber else {
            throw CoreError.message("invalid prepareVPN result")
        }
        let mtu = mtuValue.intValue
        if virtualIP.isEmpty || virtualIP == "0.0.0.0" {
            throw CoreError.message("invalid local virtual IP")
        }
        let settings = NEPacketTunnelNetworkSettings(tunnelRemoteAddress: "10.0.0.1")
        let ipv4 = NEIPv4Settings(addresses: [virtualIP], subnetMasks: ["255.255.255.255"])
        var included: [NEIPv4Route] = []
        for cidr in routes {
            if cidr == "0.0.0.0/0" || cidr == "0.0.0.0/0.0.0.0" {
                throw CoreError.message("default route is not allowed")
            }
            guard let route = makeIPv4Route(cidr) else {
                throw CoreError.message("invalid IPv4 route \(cidr)")
            }
            included.append(route)
        }
        ipv4.includedRoutes = included
        settings.ipv4Settings = ipv4
        settings.mtu = NSNumber(value: mtu)
        // ltmesh is an overlay/LAN client and does not take over DNS.
        settings.dnsSettings = nil
        return settings
    }

    private func makeIPv4Route(_ cidr: String) -> NEIPv4Route? {
        let parts = cidr.split(separator: "/")
        guard parts.count == 2 else { return nil }
        let octets = String(parts[0]).split(separator: ".").compactMap { UInt8(String($0)) }
        guard octets.count == 4, let prefix = Int(parts[1]), prefix > 0, prefix <= 32 else {
            return nil
        }
        let address = octets.map(String.init).joined(separator: ".")
        return NEIPv4Route(destinationAddress: address, subnetMask: mask(for: prefix))
    }

    private func mask(for prefix: Int) -> String {
        let value = prefix == 32 ? UInt32.max : (UInt32.max << UInt32(32 - prefix))
        return [
            String((value >> 24) & 0xff),
            String((value >> 16) & 0xff),
            String((value >> 8) & 0xff),
            String(value & 0xff),
        ].joined(separator: ".")
    }

    private func startPacketBridge(effective: String) throws {
        var fds = [Int32](repeating: -1, count: 2)
        guard socketpair(AF_UNIX, SOCK_DGRAM, 0, &fds) == 0 else {
            throw CoreError.message("socketpair failed: \(String(cString: strerror(errno)))")
        }
        for fd in fds {
            _ = fcntl(fd, F_SETFL, fcntl(fd, F_GETFL, 0) | O_NONBLOCK)
            var one: Int32 = 1
            _ = setsockopt(fd, SOL_SOCKET, SO_NOSIGPIPE, &one, socklen_t(MemoryLayout<Int32>.size))
            var bufferSize: Int32 = 1 << 20
            _ = setsockopt(fd, SOL_SOCKET, SO_RCVBUF, &bufferSize, socklen_t(MemoryLayout<Int32>.size))
            _ = setsockopt(fd, SOL_SOCKET, SO_SNDBUF, &bufferSize, socklen_t(MemoryLayout<Int32>.size))
        }
        self.swiftFD = fds[0]
        do {
            try core.startWithFD(effective, fd: fds[1])
        } catch {
            // The Go entry point consumes fds[1] even on failure.
            close(fds[0])
            self.swiftFD = -1
            throw error
        }
        stateLock.lock()
        running = true
        stateLock.unlock()
        startPacketFlowRead()
        startCoreReadSource()
        startStatusPublisher()
    }

    private func startStatusPublisher() {
        stopStatusPublisher()
        let timer = DispatchSource.makeTimerSource(queue: statusQueue)
        timer.schedule(deadline: .now(), repeating: 2)
        timer.setEventHandler { [weak self] in self?.publishState() }
        statusTimer = timer
        timer.resume()
    }

    private func stopStatusPublisher() {
        statusTimer?.cancel()
        statusTimer = nil
    }

    private func publishState() {
        guard let base = try? SharedStorage.base() else { return }
        stateLock.lock()
        let attempt = report.id.uuidString
        stateLock.unlock()
        if let status = try? core.status(),
           let data = try? JSONSerialization.data(withJSONObject: status) {
            writeShared(base.url.appendingPathComponent(SharedStorage.statusFileName), data)
        }
        if let entries = try? core.logs(limit: 120),
           let data = try? JSONSerialization.data(withJSONObject: ["entries": entries, TunnelReport.attemptKey: attempt]) {
            writeShared(base.url.appendingPathComponent(SharedStorage.logsFileName), data)
        }
        if isRunning, (try? core.restartRequested()) == true {
            restartPacketBridge()
        }
    }

    private func restartPacketBridge() {
        guard isRunning else { return }
        var fds = [Int32](repeating: -1, count: 2)
        guard socketpair(AF_UNIX, SOCK_DGRAM, 0, &fds) == 0 else {
            NSLog("ltmesh: restart socketpair failed: %@", String(cString: strerror(errno)))
            return
        }
        for fd in fds {
            _ = fcntl(fd, F_SETFL, fcntl(fd, F_GETFL, 0) | O_NONBLOCK)
            var one: Int32 = 1
            _ = setsockopt(fd, SOL_SOCKET, SO_NOSIGPIPE, &one, socklen_t(MemoryLayout<Int32>.size))
            var bufferSize: Int32 = 1 << 20
            _ = setsockopt(fd, SOL_SOCKET, SO_RCVBUF, &bufferSize, socklen_t(MemoryLayout<Int32>.size))
            _ = setsockopt(fd, SOL_SOCKET, SO_SNDBUF, &bufferSize, socklen_t(MemoryLayout<Int32>.size))
        }
        let oldFD = swiftFD
        readSource?.cancel()
        readSource = nil
        do {
            try core.restartWithFD(fd: fds[1])
        } catch {
            close(fds[0]); close(fds[1])
            NSLog("ltmesh: core restart failed: %@", error.localizedDescription)
            readSource = nil
            if oldFD >= 0 { startCoreReadSource() }
            return
        }
        swiftFD = fds[0]
        if oldFD >= 0 { close(oldFD) }
        startCoreReadSource()
        NSLog("ltmesh: core restarted with refreshed peer membership")
    }

    private func writeShared(_ url: URL, _ data: Data) {
        do {
            try data.write(to: url, options: .atomic)
            SharedStorage.secureFile(url.path)
        } catch {
            NSLog("ltmesh: status file write failed: \(error.localizedDescription)")
        }
    }

    private func startPacketFlowRead() {
        guard isRunning else { return }
        packetFlow.readPackets { [weak self] packets, _ in
            guard let self, self.isRunning else { return }
            for packet in packets {
                self.sendToCore(packet)
            }
            self.startPacketFlowRead()
        }
    }

    private func sendToCore(_ packet: Data) {
        let fd = swiftFD
        guard fd >= 0, !packet.isEmpty else { return }
        let result = packet.withUnsafeBytes { raw -> Int in
            guard let base = raw.baseAddress else { return -1 }
            return Darwin.send(fd, base, packet.count, 0)
        }
        if result < 0 && errno != EAGAIN && errno != EWOULDBLOCK {
            stateLock.lock()
            packetsToCoreDrops += 1
            let drops = packetsToCoreDrops
            stateLock.unlock()
            NSLog("ltmesh: packet->core send failed drops=%llu: %@", drops, String(cString: strerror(errno)))
        }
    }

    private func startCoreReadSource() {
        guard isRunning else { return }
        let fd = swiftFD
        guard fd >= 0 else { return }
        let source = DispatchSource.makeReadSource(fileDescriptor: fd, queue: ioQueue)
        source.setEventHandler { [weak self] in
            self?.readFromCore()
        }
        source.setCancelHandler { }
        readSource?.cancel()
        readSource = source
        source.resume()
    }

    private func readFromCore() {
        guard isRunning else { return }
        let fd = swiftFD
        guard fd >= 0 else { return }
        var buffer = [UInt8](repeating: 0, count: 65535)
        let n = buffer.withUnsafeMutableBytes { raw -> Int in
            guard let base = raw.baseAddress else { return -1 }
            return Darwin.read(fd, base, raw.count)
        }
        if n > 0 {
            let data = Data(buffer[0..<n])
            let version = buffer[0] >> 4
            let protocolNumber: Int32 = version == 6 ? AF_INET6 : AF_INET
            packetFlow.writePackets([data], withProtocols: [NSNumber(value: protocolNumber)])
        } else if n < 0 && errno != EAGAIN && errno != EWOULDBLOCK && errno != EINTR {
            stateLock.lock()
            packetsToTunnelDrops += 1
            let drops = packetsToTunnelDrops
            stateLock.unlock()
            NSLog("ltmesh: core->packet read failed drops=%llu: %@", drops, String(cString: strerror(errno)))
        }
    }

    private var isRunning: Bool {
        stateLock.lock()
        defer { stateLock.unlock() }
        return running
    }

    private func stopPacketBridge() {
        stopStatusPublisher()
        stateLock.lock()
        running = false
        stateLock.unlock()
        readSource?.cancel()
        readSource = nil
        _ = try? core.stop()
        let fd = swiftFD
        swiftFD = -1
        if fd >= 0 {
            close(fd)
        }
    }

    private func cleanupAfterFailure() {
        stateLock.lock()
        running = false
        stateLock.unlock()
        readSource?.cancel()
        readSource = nil
        let fd = swiftFD
        swiftFD = -1
        if fd >= 0 {
            close(fd)
        }
        _ = try? core.stop()
    }

    override func stopTunnel(with reason: NEProviderStopReason, completionHandler: @escaping () -> Void) {
        stateLock.lock()
        startingID = nil
        stateLock.unlock()
        record("隧道停止，iOS 原因码：\(reason.rawValue)")
        stopPacketBridge()
        completionHandler()
    }

    override func handleAppMessage(_ messageData: Data, completionHandler: ((Data?) -> Void)?) {
        let request = String(data: messageData, encoding: .utf8) ?? "status"
        do {
            var object: [String: Any]
            if request == "logs" {
                object = ["entries": try core.logs(limit: 120)]
            } else {
                object = try core.status()
                stateLock.lock()
                object["packets_to_core_drops"] = packetsToCoreDrops
                object["packets_to_tunnel_drops"] = packetsToTunnelDrops
                stateLock.unlock()
            }
            let data = try JSONSerialization.data(withJSONObject: object)
            completionHandler?(data)
        } catch {
            let fallback: [String: Any] = ["state": "error", "error": error.localizedDescription]
            completionHandler?(try? JSONSerialization.data(withJSONObject: fallback))
        }
    }

}
