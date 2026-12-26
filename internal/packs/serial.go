//go:build !core || with_serial

package packs

import (
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/serialin"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/serialout"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/serialport"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/serialrequest"
)

func init() { include("serial") }
