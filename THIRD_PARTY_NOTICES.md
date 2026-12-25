# Third-party notices

ltmesh itself is licensed under MITNC-1.0 (see `LICENSE`). Third-party
components retain their own licenses:

- Go standard library and toolchain — BSD-3-Clause
- github.com/quic-go/quic-go v0.67.0 — MIT
- golang.org/x/sys v0.51.0 — BSD-3-Clause (including its `windows` package)
- golang.org/x/crypto v0.61.0 (indirect) — BSD-3-Clause
- golang.org/x/net v0.65.0 (indirect) — BSD-3-Clause
- golang.org/x/mobile v0.0.0-20261210021432-8278c22f72ca (build-time `tool` dependency for gomobile/gobind) — BSD-3-Clause
- golang.org/x/mod v0.44.0, golang.org/x/sync v0.25.0, golang.org/x/tools v0.54.0 (indirect, build-time) — BSD-3-Clause
- github.com/skip2/go-qrcode v0.0.0-20200617195104-da1b6568686e — MIT (local invitation QR generation; not bundled in clients or IPA)
- XcodeGen 2.49.1 — MIT (macOS build-time project generator; not bundled in the IPA)

P1, P2A, P2B, P3A, P3B, P3C and P3D did not add new Go module dependencies. P1 uses the
existing `golang.org/x/sys/windows` package and the Windows standard library;
P2A uses the existing `quic-go`, `golang.org/x/sys`, and Go standard library;
P2B uses the existing `quic-go`, `golang.org/x/sys`, and the Go standard
library's `crypto/ecdh`, `crypto/hkdf`, `crypto/aes`, `crypto/cipher`,
`crypto/hmac`, `crypto/sha256`, and `crypto/ed25519` packages for the relay's
end-to-end authenticated key exchange and AES-256-GCM record layer; P3A uses
the existing packages plus the Go standard library's `encoding/json` for the
multi-peer configuration file and `sync/atomic` for per-peer counters; P3B uses
the existing `quic-go`, `golang.org/x/sys`, and the Go standard library's
`encoding/json`, `crypto/tls`, `crypto/ed25519`, `os`, `path/filepath`, and
`sync` packages for the control service's JSON configuration/state, atomic
state replacement, mutual TLS authentication, IPAM, and member synchronization.
P3C uses the existing `quic-go`, `golang.org/x/sys`, and Go standard library
packages plus the Go standard library's `encoding/binary`, `log`, and `sync`
packages for service registration/discovery and the shared stateful packet ACL.
P3D uses the existing `quic-go`, `golang.org/x/sys`, and Go standard library
packages plus the Go standard library's `encoding/binary`, `encoding/hex`,
`net`, `os/exec`, and `sync` packages for LAN route registration, longest-prefix
routing, and Linux gateway forwarding/NAT rule management. It invokes the
system `ip` and `iptables` commands through argument arrays; they are external
system tools, not bundled dependencies.
P3E uses the existing `quic-go`, `golang.org/x/sys`, and Go standard library
packages plus the Go standard library's `embed`, `net/http`, `crypto/rand`,
`crypto/subtle`, `encoding/json`, and `os/exec` packages for the loopback
management API/UI, config backup/rollback, log redaction, and release packaging.
P4A does not add Go module dependencies. It uses the existing Go standard
library packages plus `os/exec` for the OpenWrt fw4/nftables gateway backend;
the OpenWrt package is built with the official OpenWrt SDK and invokes
external system tools (`fw4`, `nft`, `uci`, `procd`, `opkg`/`apk`, `ip`),
which are not bundled. No OpenWrt SDK, firewall, or APK tool source is
included in the repository. P4B adds no runtime Go module dependency. P4B.1 adds `golang.org/x/mobile` as a `tool` dependency for the `gomobile`/`gobind` build step and upgrades the indirect `golang.org/x/crypto` and `golang.org/x/net` versions; these Android build tools are not runtime libraries, while the upgraded modules are the existing crypto/net dependencies already carried by the Go core. The Android app uses the Android SDK APIs
(Java) and is built with Gradle and the `gomobile` development tool; neither
the Android SDK, Gradle, `gomobile`, nor generated AAR is bundled in this
repository. The generated Android AAR contains ltmesh's Go code and no
third-party runtime library beyond the existing Go dependencies. No GPL/AGPL
dependency is added. P4C adds no Go module dependency; the iOS client is compiled with Go's `ios`/cgo support, uses the system NetworkExtension framework and Swift/UIKit, and uses XcodeGen 2.49.1 only as a build-time project generator on the macOS runner. No Xcode project, Apple SDK, certificate, provisioning profile, or IPA is bundled in the repository. The App/Extension are ad-hoc signed and distributed as a GitHub Actions artifact, not a product release.
No new runtime module dependencies, third-party UI framework, CGO library, GPL/AGPL
dependency, or Wintun component is included. Packaging scripts invoke only
system tools (`go`, `tar`, `zip`, `python3`, `systemd`, PowerShell/icacls on
Windows, and the official OpenWrt SDK on the build host); iOS builds additionally
run Xcode/xcodebuild/codesign and the pinned XcodeGen project generator on a
macOS runner. None of those tools or their SDKs are bundled.

## Wintun (external, optional, not included)

Windows TUN support can dynamically load a user-supplied `wintun.dll` at
runtime. ltmesh does **not** include, link against, copy, or distribute
Wintun source code, headers, or binaries in this repository or its releases.

- Wintun version referenced for P1/P2A compatibility and testing: 0.14.1
  (official package from <https://www.wintun.net/builds/wintun-0.14.1.zip>,
  SHA-256 `07c256185d6ee3652e09fa55c0b673e2624b565e02c4b9091c79ca7d2f24ef51`).
- Wintun source code: GPL-2.0 (per the official project).
- `wintun.h`: SPDX `GPL-2.0 OR MIT` according to the official header.
- Prebuilt signed `wintun.dll` files in the official ZIP: distributed under
  the separate "Prebuilt Binaries License" included in that ZIP, which is not
  the GPL-2.0 text and has its own use/redistribution terms.
- ltmesh uses only the public Wintun API through dynamic loading and contains
  no Wintun or WireGuard implementation code. Users/deployers supply the DLL
  themselves.
- Before bundling `wintun.dll` with a product, release, or installer, the
  project owner must complete its own license review (including the GPL-2.0
  source terms and the official ZIP's Prebuilt Binaries License) or obtain
  separate authorization. See `docs/WINTUN.md`.
