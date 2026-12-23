package sqlconnection

import (
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/tlsconfig"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/sqldb"
)

func init() {
	err := registry.GetGlobalRegistry().RegisterFactory("sql-connection", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          "sql-connection",
		Type:        "sql-connection",
		Name:        "SQL database",
		Description: "A PostgreSQL, MySQL, MariaDB or SQL Server database",
		Category:    "config",
		Icon:        "database",
		Tags:        []string{"config", "sql", "database", "postgres", "postgresql", "timescaledb", "mysql", "mariadb", "mssql", "sql server"},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"kind": {Type: "string", Default: string(sqldb.Postgres), Label: "Kind", Order: 1, Widget: registry.WidgetSelect, Options: []registry.Option{
					{Value: string(sqldb.Postgres), Label: "PostgreSQL, TimescaleDB"}, {Value: string(sqldb.MySQL), Label: "MySQL, MariaDB"}, {Value: string(sqldb.SQLServer), Label: "Microsoft SQL Server"}}},
				"host": {Type: "string", Default: "", Label: "Host", Order: 2, Widget: registry.WidgetText, Placeholder: "db.example.com"},
				"port": {Type: "number", Default: float64(0), Min: base.FloatPtr(0), Max: base.FloatPtr(65535), Label: "Port", Order: 3, Widget: registry.WidgetNumber,
					Description: "0: the usual one (5432, 3306 or 1433)"},
				"database": {Type: "string", Default: "", Label: "Database", Order: 4, Widget: registry.WidgetText, Placeholder: "plant"},
				"user":     {Type: "string", Default: "", Label: "User", Order: 5, Widget: registry.WidgetText},
				"password": {Type: "string", Default: "", Label: "Password", Order: 6, Widget: registry.WidgetCredential},
				"tls":      tlsconfig.Property(7),
				"connections": {Type: "number", Default: float64(5), Min: base.FloatPtr(1), Max: base.FloatPtr(100), Label: "Connections", Order: 8, Widget: registry.WidgetNumber,
					Description: "At most, for all nodes together"},
			},
			Required: []string{"kind", "host", "database"},
		},
		Help: "**A database for `sql query` and `sql insert`.** Connections are made when they are needed and closed after five minutes without use. For SQLite use the *SQLite Database* node.\n\n" +
			"Give flows a database user of their own that may do only what they need: reading, or inserting into some tables.\n\n" +
			"**Encryption**: with a TLS configuration the connection is always encrypted and the certificate of the server is checked. Without one it is not encrypted.\n\n" + base.NetworkHelp,
	})
	if err != nil {
		panic(err)
	}
}
