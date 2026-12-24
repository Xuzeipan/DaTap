package assets

import "embed"

//go:embed tray.png icon.png pets/default/* pets/ggbond/*
var FS embed.FS
