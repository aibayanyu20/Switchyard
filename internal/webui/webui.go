// Package webui embeds the built Vue app (copied from web/dist by `make web`).
package webui

import "embed"

//go:embed all:dist
var FS embed.FS
