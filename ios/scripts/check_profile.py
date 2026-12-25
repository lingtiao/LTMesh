#!/usr/bin/env python3
"""Check an enterprise provisioning profile before signing an IPA."""
from __future__ import annotations

import plistlib
import sys
from pathlib import Path


def main() -> None:
    if len(sys.argv) != 2:
        raise SystemExit("usage: check_profile.py <profile.plist>")
    with Path(sys.argv[1]).open("rb") as handle:
        profile = plistlib.load(handle)
    entitlements = profile.get("Entitlements", {})
    network = entitlements.get("com.apple.developer.networking.networkextension", [])
    groups = entitlements.get("com.apple.security.application-groups", [])
    if "packet-tunnel-provider" not in network:
        raise SystemExit("profile lacks packet-tunnel-provider")
    if "group.top.lt12138.ltmesh" not in groups:
        raise SystemExit("profile lacks group.top.lt12138.ltmesh")
    print("check_profile: packet-tunnel-provider and group.top.lt12138.ltmesh present")


if __name__ == "__main__":
    main()
