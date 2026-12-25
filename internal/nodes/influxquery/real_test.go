package influxquery

import (
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/influxwrite"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// real is a server that the environment names: GORED_TEST_INFLUX1,
// GORED_TEST_INFLUX2 and GORED_TEST_INFLUX3, each host:port, with the
// organization and database gored. Version 1 has the user gored with the
// password secret, the others the token in GORED_TEST_INFLUX2_TOKEN and
// GORED_TEST_INFLUX3_TOKEN.
func eachReal(t *testing.T, run func(t *testing.T, version string, config map[string]any)) {
	for _, version := range []string{"1", "2", "3"} {
		variable := "GORED_TEST_INFLUX" + version
		t.Run(version, func(t *testing.T) {
			address := os.Getenv(variable)
			if address == "" {
				t.Skip(variable + " is not set")
			}
			run(t, version, map[string]any{"version": version, "url": "http://" + address, "org": "gored", "database": "gored",
				"user": "gored", "password": "secret", "token": os.Getenv(variable + "_TOKEN")})
		})
	}
}

func writer(t *testing.T, measurement string, more map[string]any) *influxwrite.Node {
	config := map[string]any{"database": "db", "measurement": map[string]any{"type": "str", "value": measurement},
		"tags": []any{param("machine", "payload.machine", "")}}
	for k, v := range more {
		config[k] = v
	}
	delete(config["tags"].([]any)[0].(map[string]any), "as")
	n := &influxwrite.Node{}
	require.NoError(t, n.SetConfig(config))
	return n
}

func TestReal_ThereAndBack(t *testing.T) {
	eachReal(t, func(t *testing.T, version string, config map[string]any) {
		ctx, _ := runtime(t, config)
		now := time.Now().Truncate(time.Millisecond)
		measurement := fmt.Sprintf("gored test, %d", now.UnixNano())
		var points []any
		machines := []string{`plain`, `a b,c=d`, `x\,y`, `x\ y`, `x\\,y`, `C:\dir\n`, `é "q" 'r'`, `\start`}
		numbers := []float64{1.5, 1e21, -1e-7, 1.7976931348623157e308, 5, 0, -0.1, 123456789.125}
		for i, machine := range machines {
			points = append(points, map[string]any{"machine": machine, "v 1": numbers[i], "s": "say \"hi\" \\ twice\\", "on": i%2 == 0, "n": float64(i), "time": float64(now.UnixMilli() + int64(i))})
		}
		w := writer(t, measurement, map[string]any{"fields": []any{param("n", "payload.n", "integer")}})
		for range 2 { // storing the same again changes nothing
			_, err := nodetest.Run(ctx, w, registry.Msg{"payload": points})
			require.NoError(t, err)
		}
		q := query(t, "influxql", `SELECT * FROM "`+measurement+`" WHERE time >= $since`, param("since", "since", "time"))
		rec, err := nodetest.Run(ctx, q, registry.Msg{"since": float64(now.UnixMilli())})
		require.NoError(t, err)
		rows := rec.Last()["payload"].([]any)
		require.Len(t, rows, len(machines))
		for i, row := range rows {
			got := row.(map[string]any)
			at, err := time.Parse(time.RFC3339Nano, fmt.Sprint(got["time"]))
			require.NoError(t, err)
			assert.True(t, now.Add(time.Duration(i)*time.Millisecond).Equal(at), "%s", at)
			delete(got, "time")
			assert.Equal(t, map[string]any{"_measurement": measurement, "machine": machines[i], "v 1": numbers[i], "s": "say \"hi\" \\ twice\\", "on": i%2 == 0, "n": float64(i)}, got)
		}

		var n *Node
		switch version {
		case "2":
			n = query(t, "flux", `from(bucket: "gored") |> range(start: params.since) |> filter(fn: (r) => r._measurement == params.measurement and r.machine == params.machine and r._field == "n" and r._value > -5)
				|> limit(n: params.n) |> keep(columns: ["_time", "_value", "machine"])`, param("since", "since", "time"), param("machine", "payload", "auto"), param("n", "n", "integer"))
		case "3":
			n = query(t, "sql", `SELECT time AS "_time", n AS "_value", machine FROM "`+measurement+`" WHERE time >= $since AND machine = $machine LIMIT $n`, param("since", "since", "time"), param("machine", "payload", "auto"), param("n", "n", "integer"))
		default:
			return
		}
		rec, err = nodetest.Run(ctx, n, registry.Msg{"payload": machines[2], "since": now.Format(time.RFC3339Nano), "n": 1.0, "params": map[string]any{"measurement": measurement}})
		require.NoError(t, err)
		rows = rec.Last()["payload"].([]any)
		require.Len(t, rows, 1)
		assert.Equal(t, 2.0, rows[0].(map[string]any)["_value"])
		assert.Equal(t, machines[2], rows[0].(map[string]any)["machine"])
	})
}

func TestReal_BadOnesAlone(t *testing.T) {
	eachReal(t, func(t *testing.T, _ string, config map[string]any) {
		ctx, rt := runtime(t, config)
		measurement := fmt.Sprintf("gored_%d", time.Now().UnixNano())
		w := writer(t, measurement, map[string]any{"batch": 8.0, "waitMs": 100.0})
		_, err := nodetest.Run(ctx, writer(t, measurement, nil), registry.Msg{"payload": 1.0})
		require.NoError(t, err)
		rec := &nodetest.Recorder{}
		stop := nodetest.Start(t, w, rt, rec)
		var mu sync.Mutex
		errs := map[int]error{}
		for i := range 8 {
			var value any = float64(i)
			if i == 3 {
				value = "off"
			}
			one := registry.WithExecution(ctx, registry.Execution{Defer: func() func(error) {
				return func(err error) { mu.Lock(); defer mu.Unlock(); errs[i] = err }
			}})
			require.NoError(t, w.Receive(one, registry.Msg{"payload": value}, rec))
		}
		require.Eventually(t, func() bool { mu.Lock(); defer mu.Unlock(); return len(errs) == 8 }, 30*time.Second, 5*time.Millisecond)
		stop()
		require.NoError(t, w.Close())
		for i, err := range errs {
			assert.Equal(t, i == 3, registry.IsPermanent(err), "%d: %v", i, err)
			assert.Equal(t, i == 3, err != nil, "%d: %v", i, err)
		}
		out, err := nodetest.Run(ctx, query(t, "influxql", "SELECT count(value) FROM "+measurement), registry.Msg{})
		require.NoError(t, err)
		assert.Equal(t, 8.0, out.Last()["payload"].([]any)[0].(map[string]any)["count"], "the first one and seven more")
	})
}

func TestReal_Errors(t *testing.T) {
	eachReal(t, func(t *testing.T, version string, config map[string]any) {
		ctx, _ := runtime(t, config)
		_, err := nodetest.Run(ctx, query(t, "influxql", "SELEC"), registry.Msg{})
		assert.ErrorContains(t, err, "InfluxDB: ")
		_, err = nodetest.Run(ctx, writer(t, "m", nil), registry.Msg{"payload": 1.0})
		require.NoError(t, err)
		_, err = nodetest.Run(ctx, query(t, "influxql", "SELECT * FROM m WHERE a = $missing"), registry.Msg{})
		assert.ErrorContains(t, err, "missing")

		login := map[string]any{}
		for k, v := range config {
			login[k] = v
		}
		login["token"], login["password"] = "wrong", "wrong"
		ctx, _ = runtime(t, login)
		_, err = nodetest.Run(ctx, writer(t, "m", nil), registry.Msg{"payload": 1.0})
		assert.ErrorContains(t, err, "401")
		assert.False(t, registry.IsPermanent(err))
		if version == "3" {
			return // makes the database
		}
		config["database"] = "missing"
		ctx, _ = runtime(t, config)
		_, err = nodetest.Run(ctx, writer(t, "m", nil), registry.Msg{"payload": 1.0})
		assert.ErrorContains(t, err, "not found")
		assert.False(t, registry.IsPermanent(err))
	})
}
