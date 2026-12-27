//go:build !core || with_knx

package packs

import (
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/knxgateway"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/knxin"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/knxout"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/knxread"
)

func init() { include("knx") }
