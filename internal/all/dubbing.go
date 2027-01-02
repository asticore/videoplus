package all

import (
	"github.com/asticore/videoplus/internal/dubbing"
	"github.com/asticore/videoplus/internal/module"
)

func init() { module.Register(dubbing.Module) }
