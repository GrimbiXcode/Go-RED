//go:build !core || with_bacnet

package packs

import (
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/bacnetdevice"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/bacnetdiscover"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/bacnetnetwork"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/bacnetread"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/bacnetsubscribe"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/bacnetwrite"
)

func init() { include("bacnet") }
