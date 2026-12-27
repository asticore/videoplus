package all

import (
	"github.com/asticore/videoplus/internal/module"
	"github.com/asticore/videoplus/internal/music"
)

func init() { module.Register(music.Module) }
