//go:build !core || with_kafka

package packs

import (
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/kafka"
)

func init() { include("kafka") }
