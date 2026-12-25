import SwiftUI
import NetworkExtension

extension View {
    func meshCard() -> some View {
        self.frame(maxWidth: .infinity, alignment: .leading)
            .padding(16)
            .background(Color(uiColor: .secondarySystemGroupedBackground),
                        in: RoundedRectangle(cornerRadius: 16, style: .continuous))
    }
}

struct Dashboard: View {
    @ObservedObject var vpn: VPNController
    @State private var confirmDisconnect = false
    let snapshot: TunnelSnapshot?
    let starting: Bool
    let refresh: () -> Void
    let connect: () -> Void

    private var canStop: Bool {
        vpn.status == .connected || vpn.status == .connecting || vpn.status == .reasserting
    }

    private var statusColor: Color {
        switch vpn.status {
        case .connected: return .green
        case .connecting, .reasserting, .disconnecting: return .orange
        default: return .secondary
        }
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 16) {
            HStack(spacing: 8) {
                Image(systemName: "shield.fill").foregroundColor(statusColor)
                Text("VPN · \(vpn.statusText)").font(.headline)
                Spacer(minLength: 8)
                Button(action: refresh) {
                    Image(systemName: "arrow.clockwise").frame(width: 48, height: 48)
                }
                .accessibilityLabel("Refresh extension status")
                .disabled(vpn.status != .connected)
            }
            metric("Virtual IP", snapshot?.virtualIp?.isEmpty == false ? snapshot?.virtualIp : nil)
            metric("Control / lease", snapshot?.controlSummary)
            metric("Peers / relay", snapshot?.peerSummary)
            if let snapshot, !snapshot.state.isEmpty {
                metric("Core", snapshot.state)
            } else if vpn.status == .connected {
                Text("Extension status unavailable. Try refreshing.")
                    .font(.footnote).foregroundColor(.secondary)
            }
            Button {
                if canStop { confirmDisconnect = true } else { connect() }
            } label: {
                Label(canStop ? "Disconnect" : "Connect", systemImage: "power")
                    .font(.headline).frame(maxWidth: .infinity, minHeight: 40)
            }
            .buttonStyle(.borderedProminent)
            .tint(canStop ? Color.red : Color.blue)
            .disabled(starting || vpn.status == .disconnecting)
            .alert("Disconnect VPN?", isPresented: $confirmDisconnect) {
                Button("Disconnect", role: .destructive) { if canStop { vpn.disconnect() } }
                Button("Cancel", role: .cancel) {}
            }
        }
        .meshCard()
    }

    private func metric(_ label: String, _ value: String?) -> some View {
        HStack(alignment: .firstTextBaseline, spacing: 8) {
            Text(label).foregroundColor(.secondary)
            Spacer(minLength: 8)
            Text(value ?? "—").multilineTextAlignment(.trailing).textSelection(.enabled)
        }
        .font(.subheadline)
    }
}
