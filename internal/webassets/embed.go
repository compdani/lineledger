// Package webassets holds the Vue build compiled into the production binary.
//
// The committed dist/ tree is a placeholder so the Go toolchain can build and
// test without a prior Vite run. The production image replaces that tree with
// the real web/dist output before compiling, so serve does not need --webDir.
package webassets

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var dist embed.FS

// FS returns the embedded SPA root, with index.html at the top level.
func FS() (fs.FS, error) {
	return fs.Sub(dist, "dist")
}
