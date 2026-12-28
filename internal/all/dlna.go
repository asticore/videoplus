package all

import (
	"github.com/asticore/videoplus/internal/dlna"
	"github.com/asticore/videoplus/internal/module"
)

func init() { module.Register(dlna.Module) }
