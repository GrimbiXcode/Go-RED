# Go-RED in Grafana

Templates for plants that use Grafana already. They were tried with Grafana 13,
Prometheus 2.45, PostgreSQL 16 and InfluxDB 1, 2 and 3.

| File | Shows | Data source |
|---|---|---|
| `go-red-server.json` | how the servers and their flows are: ready, errors, slow nodes, waiting messages, certificates | Prometheus |
| `measurements-postgres.json` | measurements, one chart per value and one line per machine | PostgreSQL, also with TimescaleDB |
| `measurements-influxdb.json` | the same | InfluxDB, query language InfluxQL |
| `prometheus-alerts.yml` | alert rules for the servers | Prometheus, `rule_files` |

Import a dashboard in Grafana under *Dashboards → New → Import* and choose the
data source at its top.

## Servers

Prometheus asks every server for `/metrics`. If access to the server is protected,
Prometheus sends the token of the server (`-auth-token`, see `docs/CONFIGURATION.md`):

```yaml
scrape_configs:
  - job_name: go-red          # the alert rules expect this name
    authorization:
      credentials_file: /etc/prometheus/go-red-token
    static_configs:
      - targets: ["press-line-1:8080", "press-line-2:8080"]
rule_files:
  - /etc/prometheus/prometheus-alerts.yml
```

## Measurements

The flow that stores them comes with Go-RED: *Main menu → Library →
Examples/Grafana*. It takes messages whose topic ends in the name of the value,
such as `hall-1/press-1/temperature`, and stores time, machine (`source`), `name`
and `value` in `measurements`.

- **PostgreSQL:** the flow creates the table. With TimescaleDB, make it a
  hypertable afterwards: `SELECT create_hypertable('measurements', 'time', migrate_data => true);`
- **InfluxDB:** choose InfluxQL as the query language of the data source. For
  InfluxDB 2 and 3 the database is the bucket or database, and the token goes into
  a custom header `Authorization` with the value `Token …` (3: `Bearer …`).

Give Grafana a database user of its own that may only read.
