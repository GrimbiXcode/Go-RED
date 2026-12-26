//go:build !core || with_modbus

package packs

import (
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/modbusdevice"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/modbusread"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/modbuswrite"
)

func init() { include("modbus") }
