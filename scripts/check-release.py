#!/usr/bin/env python3
"""Inspect ltmesh release artifacts for required files and forbidden material."""
import os
import re
import sys
import tarfile
import zipfile

HEX64 = re.compile(r"(?<![0-9a-fA-F])[0-9a-fA-F]{64}(?![0-9a-fA-F])")
FORBIDDEN_NAMES = ("wintun.dll", "config.json", "identity.json", "management.token")
FORBIDDEN_SUFFIXES = (".identity", ".log", ".token", ".state", ".test", ".test.exe", ".exe.old")


def check_names(names, label):
    names = sorted(names)
    for name in names:
        base = os.path.basename(name).lower()
        if base in FORBIDDEN_NAMES:
            raise SystemExit(f"{label}: forbidden file {name}")
        if base.endswith(FORBIDDEN_SUFFIXES):
            raise SystemExit(f"{label}: forbidden file {name}")
        if base.endswith(".dll"):
            raise SystemExit(f"{label}: DLL found in package {name}")
        if "identity" in base and base not in ("identity.go",):
            raise SystemExit(f"{label}: identity material found {name}")
    for binary in ("ltmeshd", "ltmesh-server", "ltmesh-relay", "ltmesh-control"):
        if not any(name.endswith("/bin/" + binary) or name.endswith("/bin/" + binary + ".exe") for name in names):
            raise SystemExit(f"{label}: missing bin/{binary}")
    for suffix in ("/config.example.json", "/LICENSE", "/README.md", "/docs/DEPLOYMENT.md", "/VERSION"):
        if not any(name.endswith(suffix) for name in names):
            raise SystemExit(f"{label}: missing {suffix}")
    return names


def check_text(member, data, label):
    try:
        text = data.decode("utf-8")
    except UnicodeDecodeError:
        return
    if member.endswith("/config.example.json") or member.endswith("config.example.json"):
        if HEX64.search(text):
            raise SystemExit(f"{label}: config example contains a real-looking key")
    lower = text.lower()
    for marker in ("privatekey", "private_key\"", "private_key:", "session_key=", "management_token="):
        if marker in lower:
            raise SystemExit(f"{label}: suspicious secret marker {marker!r} in {member}")


def check_tar(path):
    version = open(os.path.join(os.path.dirname(os.path.dirname(os.path.abspath(__file__))), "VERSION")).read().strip()
    root = f"ltmesh-{version}-linux-amd64/"
    with tarfile.open(path, "r:gz") as archive:
        members = [m for m in archive.getmembers() if m.isfile()]
        names = check_names([m.name for m in members], path)
        for suffix in (
            "/share/ltmesh/install.sh", "/share/ltmesh/uninstall.sh", "/share/ltmesh/ltmesh.service",
        ):
            if not any(name.endswith(suffix) for name in names):
                raise SystemExit(f"{path}: missing {suffix}")
        if not all(name.startswith(root) for name in names):
            raise SystemExit(f"{path}: unexpected top-level path")
        for member in members:
            data = archive.extractfile(member).read()
            check_text(member.name, data, path)
    print(f"checked Linux package: {len(members)} files")


def check_zip(path):
    version = open(os.path.join(os.path.dirname(os.path.dirname(os.path.abspath(__file__))), "VERSION")).read().strip()
    root = f"ltmesh-{version}-windows-amd64/"
    with zipfile.ZipFile(path) as archive:
        names = check_names(archive.namelist(), path)
        for suffix in ("/install.ps1", "/uninstall.ps1", "/bin/ltmeshd.exe"):
            if not any(name.endswith(suffix) for name in names):
                raise SystemExit(f"{path}: missing {suffix}")
        if not all(name.startswith(root) for name in names):
            raise SystemExit(f"{path}: unexpected top-level path")
        for name in archive.namelist():
            check_text(name, archive.read(name), path)
    print(f"checked Windows package: {len(archive.namelist())} files")


def main():
    if len(sys.argv) < 2:
        raise SystemExit("usage: check-release.py ARTIFACT...")
    for path in sys.argv[1:]:
        if path.endswith(".tar.gz"):
            check_tar(path)
        elif path.endswith(".zip"):
            check_zip(path)
        else:
            raise SystemExit(f"unknown artifact type: {path}")


if __name__ == "__main__":
    main()
