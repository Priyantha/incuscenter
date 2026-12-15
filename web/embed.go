// Package web embeds the compiled React/TypeScript SPA bundle into the Go binary.
package web

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var embeddedFiles embed.FS

// DistFS returns the embedded frontend dist filesystem.
func DistFS() fs.FS {
	sub, err := fs.Sub(embeddedFiles, "dist")
	if err != nil {
		return nil
	}
	return sub
}
