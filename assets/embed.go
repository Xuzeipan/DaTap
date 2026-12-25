package assets

import "embed"

//go:embed tray.png tray-white.png icon.png pets/default/* pets/ggbond/*
var FS embed.FS
