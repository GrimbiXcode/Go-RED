package sqldb

import (
	"fmt"
	"slices"
	"strings"
)

// Statement is a statement with its parameters in the way of a database.
type Statement struct {
	SQL string
	// Names are the parameters in the order of the arguments.
	Names []string
	// Counts is whether the database tells how many rows it changed, and has
	// no rows to return.
	Counts bool
}

var (
	changes = map[string]bool{"INSERT": true, "UPDATE": true, "DELETE": true, "MERGE": true, "REPLACE": true, "CREATE": true, "ALTER": true, "DROP": true, "TRUNCATE": true}
	returns = map[string]bool{"RETURNING": true, "OUTPUT": true}
)

// Parse replaces the parameters of query, written as :name, by those of the
// database. What stands in strings, quoted names and comments stays as it is.
func (d Dialect) Parse(query string) (Statement, error) {
	var out strings.Builder
	st := Statement{}
	first := true
	returning := false
	for i := 0; i < len(query); {
		end, err := d.skip(query, i)
		if err != nil {
			return st, err
		}
		if end > i {
			out.WriteString(query[i:end])
			i = end
			continue
		}
		c := query[i]
		switch {
		case c == ':' && i+1 < len(query) && (query[i+1] == ':' || query[i+1] == '='): // a cast, an assignment
			out.WriteString(query[i : i+2])
			i += 2
		case c == ':' && i+1 < len(query) && letter(query[i+1]):
			end := word(query, i+1)
			name := query[i+1 : end]
			at := slices.Index(st.Names, name)
			if at < 0 || !d.numbered() {
				st.Names = append(st.Names, name)
				at = len(st.Names) - 1
			}
			out.WriteString(d.placeholder(at + 1))
			i = end
		case c == '?' && !d.numbered(), c == '$' && d == Postgres && i+1 < len(query) && digit(query[i+1]):
			return st, fmt.Errorf("write parameters as :name, not as %q", c)
		case letter(c):
			end := word(query, i)
			w := strings.ToUpper(query[i:end])
			if first {
				st.Counts = changes[w]
			}
			first = false
			returning = returning || returns[w]
			out.WriteString(query[i:end])
			i = end
		default:
			out.WriteByte(c)
			i++
		}
	}
	if first {
		return st, fmt.Errorf("the SQL statement is empty")
	}
	st.SQL, st.Counts = out.String(), st.Counts && !returning
	return st, nil
}

// skip returns the end of the string, quoted name or comment that starts at
// i, i if none does.
func (d Dialect) skip(query string, i int) (int, error) {
	rest := query[i:]
	// The E of a string with escapes belongs to it, but not that of a name.
	escapes := d == MySQL
	quoteAt := 0
	if d == Postgres && len(rest) > 1 && (rest[0] == 'E' || rest[0] == 'e') && rest[1] == '\'' && (i == 0 || !partOfWord(query[i-1])) {
		escapes, quoteAt = true, 1
	}
	switch c := rest[quoteAt]; {
	case c == '\'':
		return quoted(query, i+quoteAt, '\'', escapes)
	case c == '"':
		return quoted(query, i, '"', d == MySQL)
	case c == '`' && (d == MySQL || d == SQLite):
		return quoted(query, i, '`', false)
	case c == '[' && (d == SQLServer || d == SQLite):
		return quoted(strings.ReplaceAll(query, d.doubledBracket(), "\x00\x00"), i, ']', false)
	case strings.HasPrefix(rest, "--"), c == '#' && d == MySQL:
		if n := strings.IndexByte(rest, '\n'); n >= 0 {
			return i + n, nil
		}
		return len(query), nil
	case strings.HasPrefix(rest, "/*"):
		return d.comment(query, i)
	case c == '$' && d == Postgres && (i == 0 || !partOfWord(query[i-1])):
		tag := 1
		for tag < len(rest) && partOfWord(rest[tag]) && rest[tag] != '$' {
			tag++
		}
		if tag >= len(rest) || rest[tag] != '$' || digit(rest[1]) {
			return i, nil
		}
		n := strings.Index(rest[tag+1:], rest[:tag+1])
		if n < 0 {
			return 0, fmt.Errorf("%s is not closed", rest[:tag+1])
		}
		return i + 2*(tag+1) + n, nil
	}
	return i, nil
}

// quoted returns the end of what is quoted from start on. A doubled quote
// ends one and starts the next, but that is not so for the ] of SQL Server.
func quoted(query string, start int, quote byte, escapes bool) (int, error) {
	for i := start + 1; i < len(query); i++ {
		switch {
		case escapes && query[i] == '\\':
			i++
		case query[i] == quote:
			return i + 1, nil
		}
	}
	return 0, fmt.Errorf("the quote %c is not closed", query[start])
}

// comment returns the end of the comment at i. PostgreSQL and SQL Server
// allow comments in comments.
func (d Dialect) comment(query string, i int) (int, error) {
	depth := 0
	for ; i+1 < len(query); i++ {
		switch query[i : i+2] {
		case "/*":
			if depth == 0 || d.numbered() {
				depth++
			}
			i++
		case "*/":
			depth--
			i++
			if depth == 0 {
				return i + 1, nil
			}
		}
	}
	return 0, fmt.Errorf("the comment /* is not closed")
}

// doubledBracket is a ] inside of a name in brackets.
func (d Dialect) doubledBracket() string {
	if d == SQLServer {
		return "]]"
	}
	return "\x00\x00" // SQLite has none
}

func digit(c byte) bool { return c >= '0' && c <= '9' }

func letter(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_' || c >= 0x80
}

func partOfWord(c byte) bool { return letter(c) || digit(c) || c == '$' }

func word(query string, i int) int {
	for i < len(query) && (letter(query[i]) || digit(query[i])) {
		i++
	}
	return i
}
