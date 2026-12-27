package all

import (
	"github.com/asticore/videoplus/internal/books"
	"github.com/asticore/videoplus/internal/module"
)

func init() { module.Register(books.Module) }
