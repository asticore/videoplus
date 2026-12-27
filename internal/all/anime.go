package all

import (
	"github.com/asticore/videoplus/internal/anime"
	"github.com/asticore/videoplus/internal/module"
)

func init() { module.Register(anime.Module) }
