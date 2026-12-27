//go:build !core || with_s7

package packs

import (
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/s7plc"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/s7read"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/s7write"
)

func init() { include("s7") }
