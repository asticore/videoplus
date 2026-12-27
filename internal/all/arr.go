package all

import (
	"github.com/asticore/videoplus/internal/arr"
	"github.com/asticore/videoplus/internal/module"
)

func init() { module.Register(arr.Module) }
