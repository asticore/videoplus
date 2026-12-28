package all

import (
	"github.com/asticore/videoplus/internal/module"
	"github.com/asticore/videoplus/internal/signin"
)

func init() { module.Register(signin.Module) }
