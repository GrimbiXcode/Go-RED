package base

import (
	"context"

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
)

// FilesHelp is the paragraph about paths in the help of nodes that use files.
const FilesHelp = "The server decides which directories flows may use (setting `flows.files`); a relative path starts at the first of them."

// WarnFile shows a status on the node if its file name is fixed and the
// server does not let flows use that file, so nobody has to wait for the
// first message to find out. Call it from Start.
func WarnFile(ctx context.Context, name typedvalue.Value) {
	if name.Type != typedvalue.TypeString || name.Value == "" {
		return
	}
	if rt, ok := Runtime(ctx); ok {
		if _, err := hostguard.File(name.Value); err != nil {
			rt.Status(registry.Status{Fill: "red", Shape: "ring", Text: "path not released on the server"})
		}
	}
}
