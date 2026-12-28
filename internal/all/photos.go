package all

import (
	"github.com/asticore/videoplus/internal/module"
	"github.com/asticore/videoplus/internal/photos"
)

func init() { module.Register(photos.Module) }
