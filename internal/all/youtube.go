package all

import (
	"github.com/asticore/videoplus/internal/module"
	"github.com/asticore/videoplus/internal/youtube"
)

func init() { module.Register(youtube.Module) }
