// Package web embeds Vite's production build. Run npm run build in web before building the server.
package web

import (
	"embed"
	"io/fs"
)

//go:embed dist
var assets embed.FS

func FS() fs.FS {
	files, err := fs.Sub(assets, "dist")
	if err != nil {
		panic(err)
	}
	return files
}
