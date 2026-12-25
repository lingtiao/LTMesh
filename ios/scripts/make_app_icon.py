#!/usr/bin/env python3
"""Regenerate the iOS AppIcon PNG sizes from the 1024px master icon."""
from pathlib import Path
from PIL import Image

APPICON = Path(__file__).resolve().parent.parent / "App" / "Assets.xcassets" / "AppIcon.appiconset"
MASTER = APPICON / "AppIcon-1024.png"
SIZES = {
    "AppIcon-20@2x.png": 40,
    "AppIcon-20@3x.png": 60,
    "AppIcon-29@2x.png": 58,
    "AppIcon-29@3x.png": 87,
    "AppIcon-40@2x.png": 80,
    "AppIcon-40@3x.png": 120,
    "AppIcon-60@2x.png": 120,
    "AppIcon-60@3x.png": 180,
}
image = Image.open(MASTER).convert("RGB")
for name, size in SIZES.items():
    image.resize((size, size), Image.Resampling.LANCZOS).save(APPICON / name)
print(f"wrote {len(SIZES)} icon sizes from {MASTER.name}")
