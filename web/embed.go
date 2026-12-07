// Package web embeds the built web app. `pnpm build` in this directory fills dist.
package web

import "embed"

// Dist holds the files under dist. Without a build it holds only a placeholder.
//
//go:embed all:dist
var Dist embed.FS
