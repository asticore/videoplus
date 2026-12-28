package all

import (
	"github.com/asticore/videoplus/internal/livetv"
	"github.com/asticore/videoplus/internal/module"
)

func init() { module.Register(livetv.Module) }
