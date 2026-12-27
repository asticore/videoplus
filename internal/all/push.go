package all

import (
	"github.com/asticore/videoplus/internal/module"
	"github.com/asticore/videoplus/internal/push"
)

func init() { module.Register(push.Module) }
