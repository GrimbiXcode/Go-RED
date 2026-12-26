//go:build !core || with_influx

package packs

import (
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/influxconnection"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/influxquery"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/influxwrite"
)

func init() { include("influx") }
