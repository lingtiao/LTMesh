import Foundation

/// Standalone Foundation test; no provisioning profile or live VPN needed.
@main
struct TunnelReportTests {
    static func main() throws {
        let id = UUID()
        let file = FileManager.default.temporaryDirectory.appendingPathComponent(id.uuidString)
        defer { try? FileManager.default.removeItem(at: file) }
        precondition(TunnelReport.read(from: file, matching: id) == nil)
        var report = TunnelReport(id: id)
        report.record("starting")
        let reason = TunnelReport.coreReason("control acquire network example: invite_expired: 1234567890")
        precondition(reason.contains("invite_expired") && !reason.contains("1234567890"))
        precondition(!TunnelReport.coreReason("unknown /private/path").contains("/private/path"))
        report.record(reason, failed: true)
        report.record("stopped")
        try JSONEncoder().encode(report).write(to: file, options: .atomic)
        let saved = TunnelReport.read(from: file, matching: id)
        precondition(saved?.failure == reason && saved?.lines.count == 3)
        precondition(TunnelReport.read(from: file, matching: nil)?.id == id)
        precondition(TunnelReport.read(from: file, matching: UUID()) == nil)
        try Data("incomplete".utf8).write(to: file)
        precondition(TunnelReport.read(from: file, matching: id) == nil)
        let error = NSError(domain: NSCocoaErrorDomain, code: 42,
                            userInfo: [NSLocalizedDescriptionKey: "1234567890"])
        precondition(TunnelReport.systemReason(error) == "\(NSCocoaErrorDomain) / 42")
        print("Tunnel report checks passed")
    }
}
