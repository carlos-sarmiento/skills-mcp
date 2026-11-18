// Package web embeds the built admin UI (web/dist, produced by pnpm build).
package web

import "embed"

// Dist holds dist/. Only dist/.keep is committed (copied back from
// public/.keep by every vite build) so the Go build works before the UI is
// built; the Docker build embeds the real UI.
//
//go:embed all:dist
var Dist embed.FS
