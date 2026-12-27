//go:build !core || with_logix

package packs

import (
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/logixplc"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/logixread"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/logixwrite"
)

func init() { include("logix") }
