// Package qtrading embeds the static web files so the server is one binary.
package qtrading

import "embed"

// Public holds public/ (index.html, admin.html, *.js, *.css).
//
//go:embed public
var Public embed.FS
