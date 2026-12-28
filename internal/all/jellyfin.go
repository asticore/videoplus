package all

import (
	"github.com/asticore/videoplus/internal/jellyfin"
	"github.com/asticore/videoplus/internal/module"
)

func init() { module.Register(jellyfin.Module) }
