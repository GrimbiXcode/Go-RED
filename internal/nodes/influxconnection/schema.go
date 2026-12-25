package influxconnection

import (
	"github.com/GrimbiXcode/Go-RED/internal/influx"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func only(versions ...influx.Version) *registry.Condition {
	values := make([]string, len(versions))
	for i, v := range versions {
		values[i] = string(v)
	}
	return &registry.Condition{Property: "version", Values: values}
}

func init() {
	err := registry.GetGlobalRegistry().RegisterFactory("influxdb-connection", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          "influxdb-connection",
		Type:        "influxdb-connection",
		Name:        "InfluxDB",
		Description: "A database of InfluxDB 1, 2 or 3",
		Category:    "config",
		Icon:        "database",
		Tags:        []string{"config", "influxdb", "influx", "database", "time series", "historian"},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"version": {Type: "string", Default: string(influx.V2), Label: "Version", Order: 1, Widget: registry.WidgetSelect, Options: []registry.Option{
					{Value: string(influx.V1), Label: "InfluxDB 1"}, {Value: string(influx.V2), Label: "InfluxDB 2, Cloud"}, {Value: string(influx.V3), Label: "InfluxDB 3 Core, Enterprise"}}},
				"url":       {Type: "string", Default: "", Label: "Address", Order: 2, Widget: registry.WidgetText, Placeholder: "https://influx.example.com:8086"},
				"org":       {Type: "string", Default: "", Label: "Organization", Order: 3, Widget: registry.WidgetText, VisibleWhen: only(influx.V2)},
				"database":  {Type: "string", Default: "", Label: "Database or bucket", Order: 4, Widget: registry.WidgetText, Placeholder: "plant"},
				"retention": {Type: "string", Default: "", Label: "Retention policy", Order: 5, Widget: registry.WidgetText, VisibleWhen: only(influx.V1), Description: "Empty: the default of the database"},
				"user":      {Type: "string", Default: "", Label: "User", Order: 6, Widget: registry.WidgetText, VisibleWhen: only(influx.V1)},
				"password":  {Type: "string", Default: "", Label: "Password", Order: 7, Widget: registry.WidgetCredential, VisibleWhen: only(influx.V1)},
				"token":     {Type: "string", Default: "", Label: "Token", Order: 8, Widget: registry.WidgetCredential, VisibleWhen: only(influx.V2, influx.V3)},
				"tls":       {Type: "string", Default: "", Label: "TLS configuration", Order: 9, Widget: registry.WidgetNodeSelect, NodeTypes: []string{"tls-config"}, Description: "Only for https://, and only for certificates of your own"},
				"proxy":     {Type: "string", Default: "", Label: "Proxy", Order: 10, Widget: registry.WidgetNodeSelect, NodeTypes: []string{"http proxy"}},
			},
			Required: []string{"version", "url", "database"},
		},
		Help: "**A database for `influxdb write` and `influxdb query`.**\n\n" +
			"Give flows a token or user of their own that may do only what they need: writing to this bucket, or reading from it.\n\n" +
			"- **InfluxDB 1**: the database must exist, the user is only needed if the server asks for a login.\n" +
			"- **InfluxDB 2** and InfluxDB Cloud: the bucket must exist.\n" +
			"- **InfluxDB 3** Core and Enterprise: the database is made with the first point. *Cloud Dedicated* and *Serverless* can be written to as version 2, queries were not tried.\n\n" +
			"**Encryption**: with `https://` the connection is encrypted and the certificate is checked. A TLS configuration is only needed for certificates of your own.\n\n" + base.NetworkHelp,
	})
	if err != nil {
		panic(err)
	}
}
