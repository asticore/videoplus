package all

import (
	"github.com/asticore/videoplus/internal/module"
	"github.com/asticore/videoplus/internal/network"
)

func init() { module.Register(network.Module) }
