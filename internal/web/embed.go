package web

import "embed"

// FS holds the embedded static viewer assets.
//
//go:embed index.html
var FS embed.FS
