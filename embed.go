// Package notify exposes the built frontend as an embedded filesystem so that
// `go build` works without Node.js: the compiled web/dist directory is checked
// into git and embedded here (Go embed paths cannot point above their package).
package notify

import "embed"

// WebFS contains web/dist/** (index.html, assets/...).
//
//go:embed all:web/dist
var WebFS embed.FS
