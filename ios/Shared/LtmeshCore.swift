import Foundation

enum CoreError: LocalizedError {
    case message(String)

    var errorDescription: String? {
        switch self {
        case .message(let text):
            return text
        }
    }
}

enum SharedStorage {
    static let appGroupID = "group.top.lt12138.ltmesh"
    static let configFileName = "config.json"
    static let identityFileName = "identity.json"
    static let providerConfigKey = "config_json"
    static let statusFileName = "status.json"
    static let logsFileName = "logs.json"

    static func appGroupBase() -> URL? {
        FileManager.default.containerURL(forSecurityApplicationGroupIdentifier: appGroupID)
    }

    static func fallbackBase() throws -> URL {
        let support = try FileManager.default.url(
            for: .applicationSupportDirectory,
            in: .userDomainMask,
            appropriateFor: nil,
            create: true
        )
        let directory = support.appendingPathComponent("ltmesh", isDirectory: true)
        try FileManager.default.createDirectory(
            at: directory,
            withIntermediateDirectories: true,
            attributes: [.posixPermissions: 0o700]
        )
        try? FileManager.default.setAttributes([.posixPermissions: 0o700], ofItemAtPath: directory.path)
        return directory
    }

    static func base() throws -> (url: URL, appGroupAvailable: Bool) {
        if let group = appGroupBase() {
            try? FileManager.default.createDirectory(
                at: group,
                withIntermediateDirectories: true,
                attributes: [.posixPermissions: 0o700]
            )
            return (group, true)
        }
        return (try fallbackBase(), false)
    }

    static func configPath() throws -> (path: String, appGroupAvailable: Bool) {
        let result = try base()
        return (result.url.appendingPathComponent(configFileName).path, result.appGroupAvailable)
    }

    static func identityPath() throws -> (path: String, appGroupAvailable: Bool) {
        let result = try base()
        return (result.url.appendingPathComponent(identityFileName).path, result.appGroupAvailable)
    }

    static func secureFile(_ path: String) {
        try? FileManager.default.setAttributes([.posixPermissions: 0o600], ofItemAtPath: path)
    }
}

/// Small Swift wrapper around the Go c-archive. The Go side owns the single
/// process-local Engine; this wrapper only translates JSON and C strings.
final class LtmeshCore {
    static let shared = LtmeshCore()

    private init() {}

    private func take(_ pointer: UnsafeMutablePointer<CChar>?) -> String {
        guard let pointer else { return "" }
        defer { ltmesh_free_string(pointer) }
        return String(cString: pointer)
    }

    private func decodeEnvelope(_ pointer: UnsafeMutablePointer<CChar>?) throws -> Any? {
        let text = take(pointer)
        guard let data = text.data(using: .utf8),
              let object = try JSONSerialization.jsonObject(with: data) as? [String: Any] else {
            throw CoreError.message("invalid Go core response")
        }
        if let ok = object["ok"] as? Bool, !ok {
            throw CoreError.message(object["error"] as? String ?? "Go core error")
        }
        return object["value"]
    }

    private func decodeRawObject(_ pointer: UnsafeMutablePointer<CChar>?) throws -> [String: Any] {
        let text = take(pointer)
        guard let data = text.data(using: .utf8),
              let object = try JSONSerialization.jsonObject(with: data) as? [String: Any] else {
            throw CoreError.message("invalid Go core JSON")
        }
        if let state = object["state"] as? String, state == "error",
           object["public_key"] == nil, let text = object["error"] as? String {
            throw CoreError.message(text)
        }
        return object
    }

    private func cString<T>(_ value: String, _ body: (UnsafeMutablePointer<CChar>?) throws -> T) rethrows -> T {
        try value.withCString { pointer in
            try body(UnsafeMutablePointer(mutating: pointer))
        }
    }

    func initialize(configPath: String, identityPath: String, name: String) throws -> String {
        do {
            let value = try cString(configPath) { configPointer in
                try cString(identityPath) { identityPointer in
                    try cString(name) { namePointer in
                        try decodeEnvelope(ltmesh_engine_new(configPointer, identityPointer, namePointer))
                    }
                }
            }
            return value as? String ?? ""
        } catch {
            if case CoreError.message(let text) = error, text == "iOS engine already initialized" {
                // SwiftUI can recreate the view while the process-local Go engine
                // is still alive (for example after leaving the app); reuse it.
                return try publicKey()
            }
            throw error
        }
    }

    func freeEngine() throws {
        _ = try decodeEnvelope(ltmesh_engine_free())
    }

    func loadConfig() throws -> String {
        try decodeEnvelope(ltmesh_engine_load_config()) as? String ?? ""
    }

    func publicKey() throws -> String {
        try decodeEnvelope(ltmesh_engine_export_public_key()) as? String ?? ""
    }

    func validateConfig(_ json: String) throws -> String {
        try cString(json) { pointer in
            try decodeEnvelope(ltmesh_engine_validate_config(pointer)) as? String ?? ""
        }
    }

    func saveConfig(_ json: String) throws {
        _ = try cString(json) { pointer in
            try decodeEnvelope(ltmesh_engine_save_config(pointer))
        }
    }

    func controlAcquireConfig(_ json: String) throws -> String {
        try cString(json) { pointer in
            try decodeEnvelope(ltmesh_engine_control_acquire_config(pointer)) as? String ?? ""
        }
    }

    func prepareVPN(_ effectiveJSON: String) throws -> [String: Any] {
        let value: Any? = try cString(effectiveJSON) { pointer in
            try decodeEnvelope(ltmesh_engine_prepare_vpn(pointer))
        }
        guard let text = value as? String,
              let data = text.data(using: .utf8),
              let object = try JSONSerialization.jsonObject(with: data) as? [String: Any] else {
            throw CoreError.message("invalid prepareVPN response")
        }
        return object
    }

    func startWithFD(_ effectiveJSON: String, fd: Int32) throws {
        _ = try cString(effectiveJSON) { pointer in
            try decodeEnvelope(ltmesh_engine_start_with_fd(pointer, fd))
        }
    }

    func restartRequested() throws -> Bool {
        try decodeEnvelope(ltmesh_engine_restart_requested()) as? Bool ?? false
    }

    func restartWithFD(fd: Int32) throws {
        _ = try decodeEnvelope(ltmesh_engine_restart_with_fd(fd))
    }

    func stop() throws {
        _ = try decodeEnvelope(ltmesh_engine_stop())
    }

    func status() throws -> [String: Any] {
        try decodeRawObject(ltmesh_engine_status_json())
    }

    func logs(limit: Int32 = 120) throws -> [[String: Any]] {
        let object = try decodeRawObject(ltmesh_engine_logs_json(limit))
        return object["entries"] as? [[String: Any]] ?? []
    }
}
