package sqldb

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParse_Parameters(t *testing.T) {
	query := "SELECT ':no', \":no\", a::int FROM t -- :no\nWHERE a = :a AND b = :b_1 /* :no */ OR c = :a"
	for d, want := range map[Dialect]struct {
		sql   string
		names []string
	}{
		Postgres:  {"SELECT ':no', \":no\", a::int FROM t -- :no\nWHERE a = $1 AND b = $2 /* :no */ OR c = $1", []string{"a", "b_1"}},
		SQLServer: {"SELECT ':no', \":no\", a::int FROM t -- :no\nWHERE a = @p1 AND b = @p2 /* :no */ OR c = @p1", []string{"a", "b_1"}},
		MySQL:     {"SELECT ':no', \":no\", a::int FROM t -- :no\nWHERE a = ? AND b = ? /* :no */ OR c = ?", []string{"a", "b_1", "a"}},
		SQLite:    {"SELECT ':no', \":no\", a::int FROM t -- :no\nWHERE a = ? AND b = ? /* :no */ OR c = ?", []string{"a", "b_1", "a"}},
	} {
		st, err := d.Parse(query)
		require.NoError(t, err, d)
		assert.Equal(t, want.sql, st.SQL, d)
		assert.Equal(t, want.names, st.Names, d)
		assert.False(t, st.Counts)
	}
}

// What stands in quotes is different in every database. Text that ends early
// or late would turn data into SQL or hide a parameter.
func TestParse_Quotes(t *testing.T) {
	for _, tt := range []struct {
		d     Dialect
		query string
		names []string
	}{
		{Postgres, `SELECT 'it''s :no', :a`, []string{"a"}},
		{Postgres, `SELECT '\', :a, ':no'`, []string{"a"}},
		{Postgres, `SELECT E'\' :no', :a`, []string{"a"}},
		{Postgres, `SELECT name'x' , :a`, []string{"a"}},
		{Postgres, `SELECT $$ :no ' $$, $x$ $$ :no $x$, :a`, []string{"a"}},
		{Postgres, `SELECT a[:a], b ? 'k', '{}'::jsonb`, []string{"a"}},
		{Postgres, `SELECT /* /* :no */ :no */ :a`, []string{"a"}},
		{MySQL, `SELECT '\' :no', "\" :no", :a # :no`, []string{"a"}},
		{MySQL, "SELECT `:no`, :a, @x := 1", []string{"a"}},
		{MySQL, `SELECT /* /* :no */ :a`, []string{"a"}},
		{SQLServer, `SELECT [:no ]] :no], :a`, []string{"a"}},
		{SQLServer, `SELECT '\', :a`, []string{"a"}},
		{SQLite, "SELECT [:no], `:no`, :größe", []string{"größe"}},
	} {
		st, err := tt.d.Parse(tt.query)
		require.NoError(t, err, tt.query)
		assert.Equal(t, tt.names, st.Names, tt.query)
	}
	for _, tt := range []struct {
		d     Dialect
		query string
		err   string
	}{
		{Postgres, "", "empty"}, {Postgres, " -- a comment", "empty"}, {Postgres, "SELECT 'a", "not closed"}, {Postgres, "SELECT /* /* */", "not closed"},
		{Postgres, "SELECT $a$ x", "not closed"}, {Postgres, "SELECT $1", "write parameters as :name"}, {MySQL, "SELECT ?", "write parameters as :name"}, {SQLServer, "SELECT [a", "not closed"},
	} {
		_, err := tt.d.Parse(tt.query)
		assert.ErrorContains(t, err, tt.err, tt.query)
	}
}

func TestParse_CountsChanges(t *testing.T) {
	for query, want := range map[string]bool{
		"/* x */ update t set a = 1": true, "DELETE FROM t": true, "INSERT INTO t VALUES ('returning')": true, "INSERT INTO t VALUES (1) RETURNING id": false,
		"SELECT 1": false, "WITH x AS (SELECT 1) SELECT * FROM x": false, "MERGE INTO t OUTPUT inserted.id": false, "(SELECT 1)": false,
	} {
		st, err := Postgres.Parse(query)
		require.NoError(t, err)
		assert.Equal(t, want, st.Counts, query)
	}
}

func TestInsert_Statements(t *testing.T) {
	rows := []Row{{"id": "1", "v": "a"}, {"id": "2", "v": "b"}}
	for _, tt := range []struct {
		d        Dialect
		conflict string
		want     string
	}{
		{Postgres, ConflictError, `INSERT INTO "s"."t" ("id", "v") VALUES ($1, $2), ($3, $4)`},
		{Postgres, ConflictIgnore, `INSERT INTO "s"."t" ("id", "v") VALUES ($1, $2), ($3, $4) ON CONFLICT ("id") DO NOTHING`},
		{Postgres, ConflictUpdate, `INSERT INTO "s"."t" ("id", "v") VALUES ($1, $2), ($3, $4) ON CONFLICT ("id") DO UPDATE SET "v" = excluded."v"`},
		{MySQL, ConflictIgnore, "INSERT INTO `s`.`t` (`id`, `v`) VALUES (?, ?), (?, ?) ON DUPLICATE KEY UPDATE `id` = `s`.`t`.`id`"},
		{MySQL, ConflictUpdate, "INSERT INTO `s`.`t` (`id`, `v`) VALUES (?, ?), (?, ?) ON DUPLICATE KEY UPDATE `v` = VALUES(`v`)"},
		{SQLServer, ConflictError, "INSERT INTO [s].[t] ([id], [v]) VALUES (@p1, @p2), (@p3, @p4)"},
		{SQLServer, ConflictIgnore, "MERGE INTO [s].[t] WITH (HOLDLOCK) AS old USING (VALUES (@p1, @p2)) AS new ([id], [v]) ON old.[id] = new.[id] WHEN NOT MATCHED THEN INSERT ([id], [v]) VALUES (new.[id], new.[v]);"},
		{SQLServer, ConflictUpdate, "MERGE INTO [s].[t] WITH (HOLDLOCK) AS old USING (VALUES (@p1, @p2)) AS new ([id], [v]) ON old.[id] = new.[id] WHEN MATCHED THEN UPDATE SET [v] = new.[v] WHEN NOT MATCHED THEN INSERT ([id], [v]) VALUES (new.[id], new.[v]);"},
	} {
		statements, err := Insert{Table: "s.t", Conflict: tt.conflict, Keys: []string{"id"}}.statements(tt.d, rows)
		require.NoError(t, err)
		assert.Equal(t, tt.want, statements[0].sql)
	}
}

func TestInsert_NamesCannotLeaveTheirQuotes(t *testing.T) {
	name := "a\"]` ; DROP TABLE t --"
	for d, want := range map[Dialect]string{Postgres: "\"a\"\"]` ; DROP TABLE t --\"", MySQL: "`a\"]`` ; DROP TABLE t --`", SQLServer: "[a\"]]` ; DROP TABLE t --]"} {
		assert.Equal(t, want, d.quote(name))
	}
}

func TestInsert_Parts(t *testing.T) {
	in := Insert{Table: "t", Conflict: ConflictError}
	many := make([]Row, 2500)
	for i := range many {
		many[i] = Row{"a": i, "b": i, "c": i}
	}
	sizes := func(d Dialect, in Insert, rows []Row) (out []int) {
		statements, err := in.statements(d, rows)
		require.NoError(t, err)
		for _, s := range statements {
			out = append(out, len(s.args))
		}
		return out
	}
	assert.Equal(t, []int{3000, 3000, 1500}, sizes(Postgres, in, many))
	assert.Equal(t, []int{1998, 1998, 1998, 1506}, sizes(SQLServer, in, many))
	assert.Equal(t, []int{2, 1, 2}, sizes(Postgres, in, []Row{{"a": 1}, {"a": 2}, {"b": 1}, {"a": 1, "b": 1}}))

	// PostgreSQL does not update a row twice in a statement.
	update := Insert{Table: "t", Conflict: ConflictUpdate, Keys: []string{"a"}}
	statements, err := update.statements(Postgres, []Row{{"a": "1", "b": "x"}, {"a": "2", "b": "y"}, {"a": "1", "b": "z"}, {"a": nil, "b": "n"}, {"a": nil, "b": "n"}})
	require.NoError(t, err)
	assert.Equal(t, []any{"2", "y", "1", "z", nil, "n", nil, "n"}, statements[0].args)

	_, err = update.statements(Postgres, []Row{{"b": 1}})
	assert.ErrorContains(t, err, "no value for \"a\"")
	_, err = in.statements(Postgres, []Row{{}})
	assert.ErrorContains(t, err, "no values")
	assert.NoError(t, Insert{Conflict: ConflictUpdate}.Check(MySQL))
	assert.NoError(t, Insert{Conflict: ConflictIgnore}.Check(Postgres))
	assert.Error(t, Insert{Conflict: ConflictUpdate}.Check(Postgres))
	assert.Error(t, Insert{Conflict: ConflictIgnore}.Check(SQLServer))
	assert.Error(t, Insert{Conflict: "x"}.Check(MySQL))
}
