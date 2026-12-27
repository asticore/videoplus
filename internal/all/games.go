package all

import (
	"github.com/asticore/videoplus/internal/games"
	"github.com/asticore/videoplus/internal/module"
)

func init() { module.Register(games.Module) }
