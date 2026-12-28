package all

import (
	"github.com/asticore/videoplus/internal/module"
	"github.com/asticore/videoplus/internal/watching"
)

func init() { module.Register(watching.Module) }
