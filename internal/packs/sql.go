//go:build !core || with_sql

package packs

import (
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/sqlconnection"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/sqlinsert"
	_ "github.com/GrimbiXcode/Go-RED/internal/nodes/sqlquery"
)

func init() { include("sql") }
