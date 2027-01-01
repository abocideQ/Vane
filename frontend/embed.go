// Package frontend embeds the compiled React UI for vane-daemon and the
// Wails desktop shell.
package frontend

import (
	"embed"
	"io/fs"
)

// dist contains the Vite production build (frontend/dist).
//
//go:embed all:dist
var dist embed.FS

// DistFS returns the built frontend rooted at the dist directory.
func DistFS() fs.FS {
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		return dist
	}
	return sub
}
