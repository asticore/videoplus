package all

import (
	"github.com/asticore/videoplus/internal/captions"
	"github.com/asticore/videoplus/internal/module"
)

func init() { module.Register(captions.Module) }
