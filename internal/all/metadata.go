package all

import (
	"github.com/asticore/videoplus/internal/metadata"
	"github.com/asticore/videoplus/internal/module"
)

func init() { module.Register(metadata.Module) }
