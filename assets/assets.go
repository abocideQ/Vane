// Package assets embeds static Vane resources (presets, bundled files).
package assets

import _ "embed"

// TunnelGuardPresetsJSON is the built-in tunnel/mesh/remote process guard list.
// It can be hot-updated by storing a newer copy in the local store.
//
//go:embed presets/tunnel_guard.json
var TunnelGuardPresetsJSON []byte

// IconPNG is the Vane app / system tray icon (256x256 PNG).
//
//go:embed icon.png
var IconPNG []byte
