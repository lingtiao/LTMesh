package manage

import "embed"

// webAssets contains the complete management UI. It is embedded so the
// installed binary needs no asset directory and no frontend build toolchain.
//
//go:embed web/*
var webAssets embed.FS
