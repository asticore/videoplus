package all

import (
	"github.com/asticore/videoplus/internal/module"
	"github.com/asticore/videoplus/internal/video"
)

func init() { module.Register(video.Module) }
