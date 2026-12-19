package web

import (
	"embed"
	"errors"
	"io/fs"
)

//go:embed static
var assets embed.FS

func Files() (fs.FS, error) {
	if _, err := fs.Stat(assets, "static/dist/index.html"); err != nil {
		return nil, errors.New("missing frontend assets: run make build")
	}
	return fs.Sub(assets, "static/dist")
}
