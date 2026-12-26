//go:build !core || with_opcua

package packs

import (
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/opcuabrowse"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/opcuaendpoint"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/opcuamethod"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/opcuaread"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/opcuasubscribe"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/opcuawrite"
)

func init() { include("opcua") }
