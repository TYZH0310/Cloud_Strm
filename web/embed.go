package web

import (
	"embed"
	"io/fs"
)

// FS contains the compiled, dependency-free admin UI.
//
//go:embed static
var FS embed.FS

func Static() (fs.FS, error) { return fs.Sub(FS, "static") }
