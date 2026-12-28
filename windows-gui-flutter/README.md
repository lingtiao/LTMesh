# LTMesh Windows Flutter GUI

Native Flutter desktop UI for LTMesh Windows. It talks to the local `ltmeshd`
management API at `127.0.0.1:<port>` and never loads a web page.

## Build and install

```powershell
# build only (also works from any directory; the script changes into the project)
powershell -ExecutionPolicy Bypass -File scripts\build-windows-flutter.ps1

# build + copy to C:\Program Files\ltmesh\gui + update the LTMesh Start Menu shortcut
powershell -ExecutionPolicy Bypass -File scripts\build-windows-flutter.ps1 -Install
```

The script runs `flutter build windows --release` inside this directory
(`flutter build` has no `--project-dir` option) and reports
`build\windows\x64\runner\Release\ltmesh_gui.exe`.

`-Install` copies `ltmesh_gui.exe`, `flutter_windows.dll` and `data\`
(`app.so`, `icudtl.dat`, `flutter_assets`) into `C:\Program Files\ltmesh\gui`,
stopping a running `ltmesh_gui.exe` first, and repoints the Start Menu
**LTMesh** shortcut (`%APPDATA%\Microsoft\Windows\Start Menu\Programs\LTMesh.lnk`)
to the Flutter executable. The legacy C# GUI (`C:\Program Files\ltmesh\LTMeshGui.exe`)
is kept as a fallback and is no longer the shortcut target.

The Windows runner manifest (`windows\runner\runner.exe.manifest`) requests
administrator (UAC) rights: the management token, state directories and Wintun
live in an Administrators-only location, so the GUI must run elevated to read
the token. Launch from the Start Menu and approve the UAC prompt.

If the management service is not running, start the logon task first:

```powershell
Start-ScheduledTask -TaskName 'ltmesh Management'          # main network, 127.0.0.1:7781
Start-ScheduledTask -TaskName 'ltmesh Management (<net>)'  # per-network instance
```

## Features

- Overview with core/control/VIP/peers/services
- Connect, disconnect and restart core
- Network instance list: click an instance card (or the header dropdown) to switch
  the active network, refresh the list, add a network by 10-digit join code, and
  delete a non-main instance (stops and removes its task/config/identity/state
  through `ltmesh-networks.ps1 remove <net>`)
- Adding a network: enter name, 10-digit join code and control server (default
  `https://control.lt12138.top`). The GUI resolves the code, builds a node config
  with the first unused `ltmeshN` TUN name, then runs
  `ltmesh-networks.ps1 add <name> <config> -StartNow` to create an independent
  instance (own identity, TUN, state directory and management port)
- Native log viewer and settings
- No WebView, no browser UI

## Layout of local files

- Main network: `C:\ProgramData\ltmesh\config.json`, `state\management.token`,
  management API `127.0.0.1:7781`
- Extra networks: `C:\ProgramData\ltmesh\networks\<net>\<net>.json` and
  `<net>.port`, state `C:\ProgramData\ltmesh\networks-state\<net>\`

## 开机自启

设置页的「开机自启动 LTMesh GUI」会创建当前用户 Startup 快捷方式，使用 `wscript.exe` 和随程序安装的 `ltmesh-startup.vbs` 启动 GUI。GUI manifest 要求管理员权限，Windows 登录时会弹出 UAC。
