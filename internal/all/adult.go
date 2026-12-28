package all

import (
	"github.com/asticore/videoplus/internal/adult"
	"github.com/asticore/videoplus/internal/module"
)

func init() { module.Register(adult.Module) }
