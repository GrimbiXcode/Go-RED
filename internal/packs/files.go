//go:build !core || with_files

package packs

import (
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/filetransfer"
)

func init() { include("files") }
