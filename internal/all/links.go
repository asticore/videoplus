package all

import (
	"github.com/asticore/videoplus/internal/links"
	"github.com/asticore/videoplus/internal/module"
)

func init() { module.Register(links.Module) }
