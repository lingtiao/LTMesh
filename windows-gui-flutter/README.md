# LTMesh Windows Flutter GUI

Native Flutter desktop UI for LTMesh Windows. It talks to the local `ltmeshd`
management API at `127.0.0.1:<port>` and never loads a web page.

## Build

```powershell
flutter pub get
flutter build windows --release
```

The executable is `build\windows\x64\runner\Release\ltmesh_gui.exe`.
The Windows runner manifest requests administrator rights because the local
management token and Wintun live in an Administrators-only state directory.

## Features

- Overview with core/control/VIP/peers/services
- Connect, disconnect and restart core
- Network instance list and numeric-code network add
- Native log viewer and settings
- No WebView, no browser UI
