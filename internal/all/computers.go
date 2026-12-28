package all

import (
	"github.com/asticore/videoplus/internal/computers"
	"github.com/asticore/videoplus/internal/module"
)

func init() { module.Register(computers.Module) }
