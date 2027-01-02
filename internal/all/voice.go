package all

import (
	"github.com/asticore/videoplus/internal/module"
	"github.com/asticore/videoplus/internal/voice"
)

func init() { module.Register(voice.Module) }
