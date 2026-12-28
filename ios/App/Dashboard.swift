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
                .accessibilityLabel("刷新扩展状态")
                .disabled(vpn.status != .connected)
            }
            metric("虚拟 IP", snapshot?.virtualIp?.isEmpty == false ? snapshot?.virtualIp : nil)
            metric("控制面 / 租约", snapshot?.controlSummary)
            metric("对端 / 中继", snapshot?.peerSummary)
            if let members = snapshot?.lease?.members, !members.isEmpty {
                VStack(alignment: .leading, spacing: 4) {
                    Text("网络成员").font(.footnote).foregroundColor(.secondary)
                    ForEach(members, id: \.virtualIp) { member in
                        HStack {
                            Text(member.name.isEmpty ? "—" : member.name)
                            Spacer()
                            Text(member.virtualIp).font(.system(.footnote, design: .monospaced))
                        }
                        .font(.subheadline)
                    }
                }
            }
            if let snapshot, !snapshot.state.isEmpty {
                metric("核心", snapshot.state)
            } else if vpn.status == .connected {
                Text("无法获取扩展状态，请尝试刷新。")
                    .font(.footnote).foregroundColor(.secondary)
            }
            Button {
                if canStop { confirmDisconnect = true } else { connect() }
            } label: {
                Label(canStop ? "断开连接" : "连接", systemImage: "power")
                    .font(.headline).frame(maxWidth: .infinity, minHeight: 40)
            }
            .buttonStyle(.borderedProminent)
            .tint(canStop ? Color.red : Color.blue)
            .disabled((starting && !canStop) || vpn.status == .disconnecting)
            .alert("断开 VPN？", isPresented: $confirmDisconnect) {
                Button("断开", role: .destructive) { if canStop { vpn.disconnect() } }
                Button("取消", role: .cancel) {}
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
