package all

import (
	"github.com/asticore/videoplus/internal/convert"
	"github.com/asticore/videoplus/internal/module"
)

func init() { module.Register(convert.Module) }
