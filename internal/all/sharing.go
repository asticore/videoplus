package all

import (
	"github.com/asticore/videoplus/internal/module"
	"github.com/asticore/videoplus/internal/sharing"
)

func init() { module.Register(sharing.Module) }
