//go:build !dev

// Package ui provides the production build of the CozyChat web UI, embedded
// into the cozychat binary. The build is produced by `vp build` in this
// directory.
//
// With the `dev` build tag the UI is not embedded and FS returns nil, so the
// server serves only the API and the UI is served by the Vite dev server.
package ui

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var dist embed.FS

// FS returns the filesystem of the production UI build, or nil if the UI is not
// embedded.
func FS() fs.FS {
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		panic(err)
	}
	return sub
}
