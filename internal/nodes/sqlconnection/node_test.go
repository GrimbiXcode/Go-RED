package sqlconnection

import (
	"context"
	"net"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/nodetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func TestSetConfig(t *testing.T) {
	with := func(key string, value any) map[string]any {
		c := map[string]any{"kind": "mysql", "host": "db", "database": "x"}
		c[key] = value
		return c
	}
	n := &Node{}
	require.NoError(t, n.SetConfig(with("port", 0.0)))
	assert.Equal(t, "db:3306", n.Target())
	for key, value := range map[string]any{"kind": "oracle", "host": "", "port": 70000.0, "database": " ", "connections": 0.0} {
		assert.Error(t, (&Node{}).SetConfig(with(key, value)), key)
	}
	for _, host := range []string{"/var/run/postgresql", `db\SQLEXPRESS`} {
		assert.Error(t, (&Node{}).SetConfig(with("host", host)), host)
	}
}

func open(t *testing.T, config map[string]any, rt *registry.NodeRuntime) *Node {
	t.Helper()
	n := &Node{}
	require.NoError(t, n.SetConfig(config))
	require.NoError(t, n.Open(rt))
	t.Cleanup(func() { _ = n.Close() })
	return n
}

// The driver for PostgreSQL reads many variables of the server's process.
// None of them may change where flows connect to, or as whom.
func TestPostgres_IgnoresTheEnvironment(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()
	other, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer other.Close()
	t.Setenv("PGHOST", "127.0.0.1")
	t.Setenv("PGPORT", strconv.Itoa(other.Addr().(*net.TCPAddr).Port))
	t.Setenv("PGUSER", "admin")
	t.Setenv("PGPASSWORD", "of the server")
	t.Setenv("PGOPTIONS", "-c role=admin")
	n := open(t, map[string]any{"host": "127.0.0.1", "port": float64(ln.Addr().(*net.TCPAddr).Port), "database": "x"}, registry.NewNodeRuntime(registry.RuntimeOptions{}))
	first := make(chan string, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		data := make([]byte, 1024)
		count, _ := conn.Read(data)
		first <- string(data[:count])
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err = n.Conn(ctx, "")
	require.Error(t, err)
	hello := <-first
	assert.Contains(t, hello, "application_name\x00go-red")
	assert.NotContains(t, hello, "admin")
}

func TestTargetsAreReleasedByName(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()
	reached := make(chan struct{}, 10)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			reached <- struct{}{}
			_ = conn.Close()
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port
	for _, kind := range []string{"postgres", "mysql", "sqlserver"} {
		n := open(t, map[string]any{"kind": kind, "host": "localhost", "port": float64(port), "database": "x", "user": "u", "password": "p"}, registry.NewNodeRuntime(registry.RuntimeOptions{}))
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		nodetest.Release(t, hostguard.Policy{Network: []string{"localhost:" + strconv.Itoa(port)}})
		_, err := n.Conn(ctx, "")
		assert.Error(t, err, kind)
		assert.NotErrorIs(t, err, hostguard.ErrTargetNotReleased, kind)
		select {
		case <-reached:
		case <-time.After(2 * time.Second):
			t.Fatal(kind, "not reached")
		}
		for len(reached) > 0 {
			<-reached
		}
		nodetest.Release(t, hostguard.Policy{Network: []string{"other.example:1"}})
		_, err = n.Conn(ctx, "")
		assert.ErrorIs(t, err, hostguard.ErrTargetNotReleased, kind)
		assert.Empty(t, reached, kind)
		cancel()
	}
}

// The types of the databases CI has; see eachDatabase in sqlinsert.
func TestTypes(t *testing.T) {
	for _, tt := range []struct {
		kind, variable, query string
		want                  map[string]any
	}{
		{"postgres", "GORED_TEST_POSTGRES", `SELECT 1::int2 a, 9007199254740993::int8 b, 1.1::float4 c, 12.34::numeric d, now()::timestamptz IS NOT NULL e, '2026-01-31 12:00+01'::timestamptz f,
			'2026-01-31 12:00:00.5'::timestamp g, '2026-01-31'::date h, '{"a":[1]}'::jsonb i, '{1,2}'::int[] j, '\x01'::bytea k, '00112233-4455-6677-8899-aabbccddeeff'::uuid m, null::text o, '10:00'::time p, 'nan'::float8 s, 'nan'::numeric u, 'infinity'::timestamptz v`,
			map[string]any{"a": 1.0, "b": int64(9007199254740993), "c": 1.1, "d": 12.34, "e": true, "f": "2026-01-31T11:00:00Z", "g": "2026-01-31T12:00:00.5", "h": "2026-01-31", "i": map[string]any{"a": []any{1.0}},
				"j": "{1,2}", "k": []byte{1}, "m": "00112233-4455-6677-8899-aabbccddeeff", "o": nil, "p": "10:00:00", "s": nil, "u": nil, "v": "infinity"}},
		{"mysql", "GORED_TEST_MYSQL", `SELECT 1 a, 9007199254740993 b, CAST(12.34 AS DECIMAL(10,2)) d, TIMESTAMP('2026-01-31 12:00:00.5') g, DATE('2026-01-31') h, CAST('ä' AS CHAR) i, x'01' k, NULL o, 1.5e0 q,
			CAST(18446744073709551615 AS UNSIGNED) > 1 r, @@session.time_zone z`,
			map[string]any{"a": 1.0, "b": int64(9007199254740993), "d": 12.34, "g": "2026-01-31T12:00:00.5", "h": "2026-01-31", "i": "ä", "k": []byte{1}, "o": nil, "q": 1.5, "r": 1.0, "z": "+00:00"}},
		{"sqlserver", "GORED_TEST_SQLSERVER", `SELECT 1 a, CAST(9007199254740993 AS BIGINT) b, CAST(1.1 AS REAL) c, CAST(12.34 AS DECIMAL(10,2)) d, CAST(12.5 AS MONEY) e, CAST('2026-01-31T12:00:00+01:00' AS DATETIMEOFFSET) f,
			CAST('2026-01-31T12:00:00.5' AS DATETIME2) g, CAST('2026-01-31' AS DATE) h, N'ä' i, 0x01 k, CAST('00112233-4455-6677-8899-aabbccddeeff' AS UNIQUEIDENTIFIER) m, NULL o, CAST('10:00' AS TIME) p, CAST(1.5 AS FLOAT) q, CAST(1 AS BIT) r`,
			map[string]any{"a": 1.0, "b": int64(9007199254740993), "c": 1.1, "d": 12.34, "e": 12.5, "f": "2026-01-31T11:00:00Z", "g": "2026-01-31T12:00:00.5", "h": "2026-01-31", "i": "ä", "k": []byte{1},
				"m": "00112233-4455-6677-8899-AABBCCDDEEFF", "o": nil, "p": "10:00:00", "q": 1.5, "r": true}},
	} {
		address := os.Getenv(tt.variable)
		if address == "" {
			continue
		}
		host, port, err := net.SplitHostPort(address)
		require.NoError(t, err)
		number, err := strconv.Atoi(port)
		require.NoError(t, err)
		n := open(t, map[string]any{"kind": tt.kind, "host": host, "port": float64(number), "database": "gored", "user": "gored", "password": "secret"}, registry.NewNodeRuntime(registry.RuntimeOptions{}))
		conn, err := n.Conn(context.Background(), "")
		require.NoError(t, err)
		rows, err := conn.QueryContext(context.Background(), tt.query)
		require.NoError(t, err)
		got, err := n.Dialect().Rows(rows, 0)
		require.NoError(t, err)
		require.NoError(t, rows.Close())
		require.NoError(t, conn.Close())
		assert.Equal(t, []any{tt.want}, got)
	}
}
