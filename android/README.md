# ltmesh Android client

This directory is an Android Studio/Gradle project for the ltmesh Android
client. The app is a client only: it runs the existing Go core in-process,
obtains a packet TUN fd from `VpnService.Builder.establish()`, and passes that
fd to Go. It does not run `ltmeshd` as a process and does not use
`/dev/net/tun`, `ip`, or root.

## Layout

- `app/src/main/java/com/ltmesh/android/MainActivity.java` — configuration,
  identity/public-key status, connection state and bounded redacted logs.
- `LtmeshVpnService.java` — foreground `VpnService`, notification, VPN
  permission result/`establish()` failure handling, stop action and cleanup.
- `CoreHolder.java` — process-local holder for the single Go `Engine`.
- `LtmeshStatus.java` — safe UI/service phase and error text.
- `res/drawable/ic_ltmesh.xml`, `res/values/strings.xml` — notification/app
  resources.
- Go bridge: [`../mobile/androidbridge`](../mobile/androidbridge) (`Engine`,
  `NewEngine`; gomobile binds it as the Java class `Androidbridge` in package
  `com.ltmesh.android.androidbridge`).
- Generated `app/libs/androidbridge.aar` is **not committed**. The build script
  creates it from the Go source.

## Build (requires Android tooling)

P4B.1 was built and verified on an isolated Linux host with OpenJDK 17.0.21.1,
Android SDK cmdline-tools 12.0/platform 35/build-tools 35.0.0, NDK
27.0.12077973, Gradle 8.9, gomobile/gobind
`v0.0.0-20261210021432-8278c22f72ca`, and emulator 37.3.10. On a machine with
the toolchain:

```sh
export JAVA_HOME=/path/to/jdk17
export ANDROID_HOME=/path/to/android-sdk
export ANDROID_NDK_HOME="$ANDROID_HOME/ndk/27.0.12077973"
go install golang.org/x/mobile/cmd/gomobile@v0.0.0-20261210021432-8278c22f72ca
go install golang.org/x/mobile/cmd/gobind@v0.0.0-20261210021432-8278c22f72ca
gomobile init
# Gradle 8.9+ is required if android/gradlew is absent.
sh scripts/build-android.sh 2>&1 | tee /tmp/ltmesh-android-build.log
# or: BUILD_LOG=/tmp/ltmesh-android-build.log sh scripts/build-android.sh
```

`go.mod` contains `tool golang.org/x/mobile/cmd/gobind`; this dependency is
required by current gomobile. The script first runs:

```sh
gomobile bind -target=android -androidapi 24 \
  -javapkg=com.ltmesh.android \
  -o android/app/libs/androidbridge.aar ./mobile/androidbridge
```

and then Gradle `assembleDebug`. The output is
`dist/android/ltmesh-0.4.0-android-debug.apk` (debug-signed, not a production
release; not committed). P4B.1 produced a 27,947,478-byte AAR and a
36,065,752-byte APK with SHA-256
`80ecd46685ad159f54f2bbff9f5b2f9b0459c5778ec293ca63948b64645532fd`.
`compileSdk`/`targetSdk` are 35, `minSdk` is 24. The manifest declares
`INTERNET`, `FOREGROUND_SERVICE`, `FOREGROUND_SERVICE_SPECIAL_USE`, and
`POST_NOTIFICATIONS`; the service is declared with
`foregroundServiceType="specialUse"` and
`android:permission="android.permission.BIND_VPN_SERVICE"`.

The generated Java API names use gomobile's lower-first method convention
(`startWithFD`, `stop`, `statusJSON`, `logsJSON`, `prepareVPN`,
`controlAcquireConfig`, `saveConfig`, `exportPublicKey`, etc.); callers use
`Androidbridge.newEngine(...)` and the `com.ltmesh.android.androidbridge`
package. If the generated AAR changes, regenerate it with the command above
rather than hand-editing generated classes.

## Runtime flow

1. The app loads (or creates) an Ed25519 identity in app-private
   `filesDir/identity.json`; the config is `filesDir/config.json`. Neither is on
   external storage, and Android backup is disabled (`allowBackup=false`).
2. The user saves a control config (`control`, `control_key`, `network`,
   `rendezvous`/`server_key`, optional `relay`/`relay_key`) or an advanced
   static JSON config.
3. `Connect` first calls `VpnService.prepare()`. The service is started only
   after the user grants VPN permission.
4. The service calls `controlAcquireConfig` to acquire the lease/members and
   receive an effective static config (for static configs it is a no-op).
   `prepareVPN(effective)` returns the virtual IP, MTU and overlay/LAN routes.
5. The service builds `VpnService.Builder`: `addAddress(virtualIP, 32)`,
   `setMtu(1200)`, and one `addRoute` per peer `/32`/authorized LAN CIDR. It
   never adds `0.0.0.0/0` and does not take over DNS. `establish()` must return
   a non-null fd; null/denied/another VPN is reported as an error. The fd is
   detached (`detachFd()`) and passed to Go's `startWithFD`.
6. The Go core uses the existing mesh/control/p2p/relay/tunnel/config/ACL
   implementation with an Android `tun.Device` backed by that fd. It uses no
   Linux/Windows TUN path and no `ip` command.
7. The foreground notification shows Connecting/Connected + a Stop action. Stop
   cancels the core, closes the fd, releases control/socket resources, and
   stops the service. `onRevoke()` treats system revocation as an immediate
   stop. Rotation/re-creation of the Activity does not stop the service-owned
   connection. The service is `START_NOT_STICKY`; process death is not silently
   auto-reconnected (no auto-reconnect in this milestone).
8. Network changes/lease/control failure surface as an error and stop/clean the
   core; the user must reconnect explicitly.

## Permissions and storage

- VPN permission is granted through the system `VpnService.prepare` dialog;
  the service is only started after `RESULT_OK`.
- No root is required and no shell command is executed. No external-storage
  files are used for identity/config/logs.
- The identity file is created 0600 and never overwritten; only its public key
  is shown/copied. The bridge returns no private key and logs are passed through
  `manage.LogRing` redaction (bounded 2000 entries).
- `POST_NOTIFICATIONS` is requested on Android 13+; denying it does not grant
  VPN permission and may leave the foreground service without a visible
  notification.

## Verification results and remaining limits

- P4B.1 built the AAR and debug APK on the isolated Linux host and verified on
  an Android 14 (API 34) x86_64 emulator: identity/public key, config load/save
  and invalid-config rejection, notification permission grant, VPN permission
  denial (no service/TUN) and acceptance, specialUse foreground notification,
  notification Stop, UI Disconnect, process force-stop, display rotation, and
  `onRevoke` via a temporary second VPN app. `onRevoke` cleared TUN/service/
  notification and recorded `VPN permission revoked`.
- Forced-relay integration with a Linux peer (`10.200.0.11`) passed: control
  lease/member sync, bidirectional ICMP, and Android access to an authorized
  TCP service. The app showed `peer host-peer ... connected path=relay`.
- Not verified: Android 15 (API 35) emulator was unstable with the 1.9 GiB host
  (system services/UI), so API 34 was the acceptance run; no real device/OEM
  test; no Android direct path (relay only), network switch, occupied-VPN
  `establish()` failure, instrumentation tests, or client access to a Linux LAN
  gateway. The APK is debug-signed and not a production release.
- Android is not a LAN gateway (no forwarding/NAT); gateway fields are rejected.
  Android can be a client for a Linux/OpenWrt/desktop gateway and install its
  authorized LAN prefix routes via `VpnService.Builder`.
- No service-owner publishing UI, no fine-grained traffic UI, no auto-update,
  no cloud/account, no auto-reconnect; normal DNS is not proxied.
