//go:build dev

package ui

import (
	"io/fs"
)

// FS returns nil: with the `dev` build tag no UI is embedded, and the server
// serves only the API.
func FS() fs.FS { return nil }
