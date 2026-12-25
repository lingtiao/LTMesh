#!/usr/bin/env python3
"""Verify TrollStore IPA bundle metadata, codesign entitlement values."""
from __future__ import annotations

import plistlib
import subprocess
import sys
from pathlib import Path

APP_BUNDLE_ID = "top.lt12138.ltmesh"
EXT_BUNDLE_ID = "top.lt12138.ltmesh.tunnel"
TEAM_ID = "LTMESH01"
APP_GROUP = "group.top.lt12138.ltmesh"
APP_IDENTIFIER = f"{TEAM_ID}.{APP_BUNDLE_ID}"
EXT_IDENTIFIER = f"{TEAM_ID}.{EXT_BUNDLE_ID}"


def fail(message: str) -> None:
    print(f"check_entitlements: ERROR: {message}", file=sys.stderr)
    raise SystemExit(1)


def entitlements(path: Path) -> dict:
    result = subprocess.run(
        ["codesign", "-d", "--entitlements", ":-", str(path)],
        check=True,
        capture_output=True,
    )
    # codesign writes the XML entitlements to stdout and status text such as
    # "Executable=..." to stderr. Do not concatenate the streams: trailing
    # status text after </plist> is not valid plist input.
    raw = result.stdout
    if b"<?xml" not in raw:
        raw = result.stderr
    start = raw.find(b"<?xml")
    if start < 0:
        fail(f"no entitlements XML found for {path}")
    end = raw.find(b"</plist>", start)
    if end < 0:
        fail(f"unterminated entitlements XML for {path}")
    return plistlib.loads(raw[start:end + len(b"</plist>")])


def require(condition: bool, message: str) -> None:
    if not condition:
        fail(message)


def check_entitlements(path: Path, identifier: str) -> None:
    ent = entitlements(path)
    require(ent.get("com.apple.application-identifier") == identifier,
            f"{path}: application-identifier={ent.get('com.apple.application-identifier')!r}, want {identifier!r}")
    require(ent.get("com.apple.developer.team-identifier") == TEAM_ID,
            f"{path}: team-identifier={ent.get('com.apple.developer.team-identifier')!r}, want {TEAM_ID!r}")
    extensions = ent.get("com.apple.developer.networking.networkextension")
    require(isinstance(extensions, list) and "packet-tunnel-provider" in extensions,
            f"{path}: networkextension entitlement missing packet-tunnel-provider")
    groups = ent.get("com.apple.security.application-groups")
    require(isinstance(groups, list) and APP_GROUP in groups,
            f"{path}: app group {APP_GROUP!r} missing")
    print(f"check_entitlements: {path.name}: identifier={identifier} team={TEAM_ID} "
          f"networkextension={extensions} app_groups={groups}")


def info(path: Path) -> dict:
    with path.open("rb") as handle:
        return plistlib.load(handle)


def check_bundle(app: Path, ext: Path) -> None:
    app_info = info(app / "Info.plist")
    ext_info = info(ext / "Info.plist")
    require(app_info.get("CFBundleIdentifier") == APP_BUNDLE_ID,
            f"app bundle id={app_info.get('CFBundleIdentifier')!r}")
    require(ext_info.get("CFBundleIdentifier") == EXT_BUNDLE_ID,
            f"extension bundle id={ext_info.get('CFBundleIdentifier')!r}")
    extension = ext_info.get("NSExtension") or {}
    require(extension.get("NSExtensionPointIdentifier") == "com.apple.networkextension.packet-tunnel",
            "extension point is not packet-tunnel")
    principal = extension.get("NSExtensionPrincipalClass", "")
    require(principal.endswith(".PacketTunnelProvider"),
            f"extension principal class={principal!r}")
    print(f"check_entitlements: bundle ids ok app={APP_BUNDLE_ID} ext={EXT_BUNDLE_ID} point=packet-tunnel")


def main() -> None:
    if len(sys.argv) < 4:
        fail("usage: check_entitlements.py <app> <extension> <mode>")
    app = Path(sys.argv[1])
    ext = Path(sys.argv[2])
    mode = sys.argv[3]
    if mode != "trollstore":
        fail(f"unsupported entitlement mode {mode!r}")
    require(app.is_dir(), f"app not found: {app}")
    require(ext.is_dir(), f"extension not found: {ext}")
    check_bundle(app, ext)
    check_entitlements(app, APP_IDENTIFIER)
    check_entitlements(ext, EXT_IDENTIFIER)
    print("check_entitlements: TrollStore synthetic entitlements OK")


if __name__ == "__main__":
    main()
