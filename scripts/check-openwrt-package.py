#!/usr/bin/env python3
"""Validate an OpenWrt ltmesh package produced by the official SDK.

Usage:
  check-openwrt.py --expected-arch x86_64 PACKAGE.ipk
  check-openwrt.py --expected-arch x86_64 --apk-tool /path/to/sdk/apk PACKAGE.apk

The .ipk check is pure Python (OpenWrt gzip-tar ipk). The .apk check uses the
SDK host apk-tools binary for ADB extraction/inspection, because APK is not a
tar/gzip archive.
"""
import argparse
import gzip
import hashlib
import os
import re
import subprocess
import sys
import tarfile
import tempfile

REQUIRED = {
    "usr/sbin/ltmeshd",
    "etc/init.d/ltmesh",
    "usr/lib/ltmesh/ltmesh-run",
    "usr/lib/ltmesh/ltmesh-fw4-setup",
    "etc/ltmesh/config.example.json",
    "usr/libexec/ltmesh-luci",
    "usr/share/luci/menu.d/luci-app-ltmesh.json",
    "usr/share/rpcd/acl.d/luci-app-ltmesh.json",
    "www/luci-static/resources/view/ltmesh.js",
}
FORBIDDEN_PREFIXES = (
    "etc/ltmesh/identity.json",
    "etc/ltmesh/config.json",
    "etc/ltmesh/management.token",
    "etc/ltmesh/settings.json",
    "etc/ltmesh/fw4-forward.nft",
    "etc/ltmesh/fw4-srcnat.nft",
    "etc/ltmesh/ip_forward.original",
)
REQUIRED_DEPS = ("kmod-tun", "ip-full", "firewall4", "nftables-json", "uci", "luci-base", "rpcd", "curl")


def norm(name):
    while name.startswith("./"):
        name = name[2:]
    return name.lstrip("/")


def check_paths(paths, files):
    missing = sorted(REQUIRED - paths)
    if missing:
        raise SystemExit("missing required package files: " + ", ".join(missing))
    for path in paths:
        base = os.path.basename(path)
        if path in FORBIDDEN_PREFIXES or base == "wintun.dll" or base.endswith(".log"):
            raise SystemExit("forbidden package file: " + path)
        if path.endswith(".pem") or path.endswith(".key"):
            raise SystemExit("forbidden key material in package: " + path)
    example = files.get("etc/ltmesh/config.example.json")
    if example is not None and re.search(rb"\b[0-9a-fA-F]{64}\b", example):
        raise SystemExit("config.example.json contains a real 64-hex key")


def check_ipk(package, expected_arch):
    import io
    try:
        outer = tarfile.open(package, "r:gz")
    except tarfile.TarError as exc:
        raise SystemExit("ipk is not an OpenWrt gzip-tar package: %s" % exc)
    members = {norm(m.name): m for m in outer.getmembers()}
    names = set(members)
    for required in ("debian-binary", "control.tar.gz", "data.tar.gz"):
        if required not in names:
            raise SystemExit("ipk missing " + required)
    def inner(name):
        return tarfile.open(fileobj=io.BytesIO(outer.extractfile(members[name]).read()), mode="r:gz")
    control = inner("control.tar.gz")
    control_files = {norm(m.name): control.extractfile(m).read() for m in control.getmembers() if m.isfile()}
    control_text = control_files.get("control", b"").decode(errors="replace")
    fields = {}
    for line in control_text.splitlines():
        if ":" in line:
            key, value = line.split(":", 1)
            fields[key.strip()] = value.strip()
    if fields.get("Package") != "ltmesh":
        raise SystemExit("unexpected Package: %r" % fields.get("Package"))
    if fields.get("Architecture") != expected_arch:
        raise SystemExit("unexpected Architecture: %r" % fields.get("Architecture"))
    if not fields.get("Version", "").startswith("0.4.0"):
        raise SystemExit("unexpected Version: %r" % fields.get("Version"))
    deps = fields.get("Depends", "").split(",")
    deps = {d.strip().split()[0] for d in deps if d.strip()}
    missing = [d for d in REQUIRED_DEPS if d not in deps]
    if missing:
        raise SystemExit("control Depends missing: " + ", ".join(missing))
    if "postinst" not in control_files or "prerm" not in control_files:
        raise SystemExit("ipk missing postinst/prerm scripts")
    if "prerm-pkg" not in control_files:
        raise SystemExit("ipk missing uninstall cleanup hook prerm-pkg")
    if "/etc/ltmesh/config.example.json" not in control_files.get("conffiles", b"").decode(errors="replace"):
        raise SystemExit("ipk conffiles missing example config")
    data = inner("data.tar.gz")
    files = {}
    paths = set()
    for member in data.getmembers():
        path = norm(member.name).rstrip("/")
        if member.isdir():
            continue
        if not path:
            continue
        paths.add(path)
        files[path] = data.extractfile(member).read()
    check_paths(paths, files)
    print("ok ipk: %s files=%d sha256=%s" % (os.path.basename(package), len(files), hashlib.sha256(open(package, "rb").read()).hexdigest()))


def check_apk(package, expected_arch, apk_tool):
    if not apk_tool or not os.path.exists(apk_tool):
        raise SystemExit("--apk-tool is required for .apk validation")
    dump = subprocess.run([apk_tool, "adbdump", package], check=True, capture_output=True, text=True).stdout
    for needle in ("name: ltmesh", "version: 0.4.0-r1", "arch: " + expected_arch):
        if needle not in dump:
            raise SystemExit("apk metadata missing %r" % needle)
    for dep in REQUIRED_DEPS:
        if ("- " + dep) not in dump:
            raise SystemExit("apk depends missing " + dep)
    if "pre-deinstall:" not in dump or "pre-deinstall-pkg" in dump or "ltmesh-fw4-setup remove" not in dump:
        # The SDK appends custom prerm-pkg text to pre-deinstall; verify the
        # hook text is present in that script.
        if "ltmesh-fw4-setup remove" not in dump:
            raise SystemExit("apk missing uninstall cleanup hook")
    if "post-install:" not in dump:
        raise SystemExit("apk missing post-install script")
    with tempfile.TemporaryDirectory() as tmp:
        subprocess.run([apk_tool, "extract", "--allow-untrusted", "--destination", tmp, "--no-chown", package], check=True, capture_output=True)
        paths = set()
        files = {}
        for base, _dirs, names in os.walk(tmp):
            for name in names:
                full = os.path.join(base, name)
                rel = os.path.relpath(full, tmp).replace(os.sep, "/")
                paths.add(rel)
                files[rel] = open(full, "rb").read()
    check_paths(paths, files)
    print("ok apk: %s files=%d sha256=%s" % (os.path.basename(package), len(files), hashlib.sha256(open(package, "rb").read()).hexdigest()))


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("package")
    parser.add_argument("--expected-arch", default="x86_64")
    parser.add_argument("--apk-tool")
    args = parser.parse_args()
    if args.package.endswith(".ipk"):
        check_ipk(args.package, args.expected_arch)
    elif args.package.endswith(".apk"):
        check_apk(args.package, args.expected_arch, args.apk_tool)
    else:
        raise SystemExit("expected .ipk or .apk")


if __name__ == "__main__":
    main()
