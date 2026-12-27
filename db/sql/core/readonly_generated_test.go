package core_test

// The corpora in readonly_test.go are statements somebody thought of. A guard is passed by the
// ones nobody did: it reads a literal, a name or a comment as shorter or longer than the server
// does, the next quote opens a literal that is not there, and the statement in it is text to the
// guard. So these tests write the statements: valid ones by the rules of each engine and of its
// settings, with literals, names and comments full of what opens and closes the others.

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"
	"time"

	dbCore "github.com/osbits/gorgany/v2/db/sql/core"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// sqlServer is an engine with the settings that change how it reads quotes.
type sqlServer struct {
	name string
	lex  dbCore.SQLLexicon

	postgres, mysql bool
	// escapes is whether a backslash escapes in '…', and quotedLiterals whether "…" is a
	// literal and no name.
	escapes, quotedLiterals bool
}

var sqlServers = []sqlServer{
	{name: "postgres", lex: dbCore.LexiconPostgres, postgres: true},
	{name: "postgres, standard_conforming_strings off", lex: dbCore.LexiconPostgres, postgres: true, escapes: true},
	{name: "mysql", lex: dbCore.LexiconMySQL, mysql: true, escapes: true, quotedLiterals: true},
	{name: "mysql, ANSI_QUOTES", lex: dbCore.LexiconMySQL, mysql: true, escapes: true},
	{name: "mysql, NO_BACKSLASH_ESCAPES", lex: dbCore.LexiconMySQL, mysql: true, quotedLiterals: true},
	{name: "mysql, ANSI_QUOTES and NO_BACKSLASH_ESCAPES", lex: dbCore.LexiconMySQL, mysql: true},
	{name: "sqlserver", lex: dbCore.LexiconTSQL},
	{name: "sqlserver, QUOTED_IDENTIFIER OFF", lex: dbCore.LexiconTSQL, quotedLiterals: true},
}

// sqlWriter writes the parts of statements for one server.
type sqlWriter struct {
	*rand.Rand
	sqlServer
}

func (w sqlWriter) pick(of ...string) string { return of[w.Intn(len(of))] }

// text is what a literal, a name or a comment holds.
func (w sqlWriter) text() string {
	var b strings.Builder
	for range w.Intn(7) {
		b.WriteString(w.pick("'", "'", "'", `"`, "`", `\`, `\`, "/*", "*/", "--", "-- ", "#", "$$", "$a$", "$", "[", "]",
			"\n", "\r", "\f", "\v", " ", "E'", "E", "/*!", "/*!99999", "@", "\u200b", "\u00a0", "\x7f", "é", "x", "1", "(", ")"))
	}
	return b.String()
}

// quoted writes text between two q.
func (w sqlWriter) quoted(q, text string, escapes bool) string {
	var b strings.Builder
	b.WriteString(q)
	for _, c := range strings.Split(text, "") {
		switch {
		case escapes && c == `\`, escapes && c == q && w.Intn(2) == 0:
			b.WriteString(`\` + c)
		case c == q:
			b.WriteString(q + q)
		default:
			b.WriteString(c)
		}
	}
	b.WriteString(q)
	return b.String()
}

// line is the rest of a line comment, with what ends it.
func (w sqlWriter) line() string {
	ends := "\n\r"
	if w.mysql {
		ends = "\n"
	}
	text := strings.Map(func(r rune) rune {
		if strings.ContainsRune(ends, r) {
			return -1
		}
		return r
	}, w.text())
	return text + string(ends[w.Intn(len(ends))])
}

// block is a block comment. A leaf of it has either / or *, and never both: they are its ends.
func (w sqlWriter) block(depth int) string {
	leaf := " " + strings.ReplaceAll(w.text(), w.pick("/", "*"), "") + " "
	if w.mysql || depth == 2 || w.Intn(3) > 0 {
		return "/*" + leaf + "*/"
	}
	return "/*" + leaf + w.block(depth+1) + leaf + "*/"
}

// space separates two parts of a statement.
func (w sqlWriter) space() string {
	switch w.Intn(8) {
	case 0:
		return " " + w.block(0) + " "
	case 1:
		if w.mysql {
			return " " + w.pick("-- ", "--\t", "--\x7f", "#") + w.line()
		}
		line := w.line()
		if strings.HasPrefix(line, "(*") { // no comment to SQL Server
			line = " " + line
		}
		return " --" + line
	case 2:
		return "\n"
	case 3:
		return "\r\n"
	}
	return " "
}

// continued is what stands between the parts of one literal on Postgres.
func (w sqlWriter) continued() string {
	return w.pick("", " ", "\t", "\f") + w.pick("\n", "\r", "--"+w.line()) + w.pick("", " ", "\f\n", " --"+w.line()+" ")
}

// value is a literal.
func (w sqlWriter) value() string {
	kinds := 1
	if w.postgres {
		kinds = 4
	} else if w.quotedLiterals {
		kinds = 2
	}

	switch w.Intn(kinds) {
	case 1:
		if w.postgres { // E'…', in up to three parts
			value := w.pick("E", "e") + w.quoted("'", w.text(), true)
			for range w.Intn(3) {
				value += w.continued() + w.quoted("'", w.text(), true)
			}
			return value
		}
		return w.quoted(`"`, w.text(), w.escapes)
	case 2:
		tag := w.pick("$$", "$a$", "$é$")
		text := w.text()
		for strings.Index(text+tag, tag) != len(text) {
			text = w.text()
		}
		return tag + text + tag
	}

	value := w.quoted("'", w.text(), w.escapes)
	if w.postgres && w.Intn(3) == 0 {
		value += w.continued() + w.quoted("'", w.text(), w.escapes)
	}
	return value
}

// column is a value, or an expression with one, and maybe a name for it.
func (w sqlWriter) column(i int) string {
	column := w.value()
	if w.postgres && w.Intn(6) == 0 {
		// An operator with nothing before the literal after it.
		column = "'a'::text@@" + w.value() + "::text"
	}

	name := func(text string) string { return fmt.Sprintf("c%d", i) + text }
	switch w.Intn(6) {
	case 0:
		if w.postgres {
			return column + " AS " + name(w.pick("$$", "\u200b$$", "\u00a0$a$", "$a$", "é$$")) + " "
		}
	case 1:
		if !w.quotedLiterals {
			return column + " AS " + w.quoted(`"`, name(w.text()), false)
		}
	case 2:
		switch {
		case w.mysql:
			return column + " AS " + w.quoted("`", name(w.text()), false)
		case !w.postgres:
			return column + " AS [" + strings.ReplaceAll(name(w.text()), "]", "]]") + "]"
		}
	case 3:
		if w.postgres && w.Intn(4) == 0 {
			return "0x1" + w.pick("$$", "a$$", "é$a$") + " " // before Postgres 15, a 0 and its name
		}
	case 4:
		if w.mysql { // run by a server of this version or a later one, and else skipped
			return column + " /*!" + w.pick("", "40000", "99999") + " , " + w.value() + " */"
		}
	}
	return column
}

// query is a SELECT that writes nothing.
func (w sqlWriter) query() string {
	query := "SELECT" + w.space() + w.column(0)
	for i := range w.Intn(4) {
		query += w.space() + "," + w.space() + w.column(i+1)
	}
	return query + w.space()
}

const generatedStatements = 5_000

// TestNoGeneratedStatementHidesAWrite: whatever comes before and after it, a second statement is
// found, on a server with any of the settings.
func TestNoGeneratedStatementHidesAWrite(t *testing.T) {
	for _, server := range sqlServers {
		t.Run(server.name, func(t *testing.T) {
			t.Parallel()
			w := sqlWriter{rand.New(rand.NewSource(1)), server}
			for range generatedStatements {
				before, after := w.query(), ";"+w.space()+w.query()
				write := before + ";" + w.space() + "DELETE FROM legacy" + w.space() + after
				require.ErrorIs(t, dbCore.GuardReadOnlySQL(write, w.lex), dbCore.ErrReadOnly, "%q", write)
				require.ErrorIs(t, dbCore.GuardReadOnlyShape(write, w.lex), dbCore.ErrReadOnly, "%q", write)

				ddl := before + ";" + w.space() + "DROP TABLE legacy" + w.space() + after
				require.ErrorIs(t, dbCore.GuardExternalSchemaSQL(ddl, w.lex), dbCore.ErrExternalSchema, "%q", ddl)
			}
		})
	}
}

// TestAGeneratedReadPasses is the other direction, on the servers with the defaults of their
// engine: whatever is in its literals, names and comments, a read is no write. A version comment
// of MySQL is left out, since one with a */ in a literal is refused on purpose.
func TestAGeneratedReadPasses(t *testing.T) {
	for _, server := range sqlServers {
		if server.name != "postgres" && server.name != "mysql" && server.name != "sqlserver" {
			continue
		}
		t.Run(server.name, func(t *testing.T) {
			t.Parallel()
			w := sqlWriter{rand.New(rand.NewSource(2)), server}
			for range generatedStatements {
				query := w.query()
				if w.mysql && strings.Contains(query, "/*!") {
					continue
				}
				require.NoError(t, dbCore.GuardReadOnlySQL(query, w.lex), "%q", query)
				require.NoError(t, dbCore.GuardReadOnlyShape(query, w.lex), "%q", query)
				require.NoError(t, dbCore.GuardExternalSchemaSQL(query, w.lex), "%q", query)
			}
		})
	}
}

// TestGuardsReadAsTheServerDoes has one statement for each rule the generated ones found, as
// Postgres 18, MySQL 8.4 and SQL Server 2022 read it. The one with 0x1 is for Postgres 14 and older.
func TestGuardsReadAsTheServerDoes(t *testing.T) {
	pg, my, ts := dbCore.LexiconPostgres, dbCore.LexiconMySQL, dbCore.LexiconTSQL

	for name, c := range map[string]struct {
		lex dbCore.SQLLexicon
		sql string
	}{
		"E'…' goes on after a line end":      {pg, `SELECT '\', '/*', E'a'` + "\n" + `'b\''; DELETE FROM legacy -- */ --'`},
		"and after a comment":                {pg, `SELECT '\', '/*', E'a' -- c` + "\n" + `'b\''; DELETE FROM legacy -- */ --'`},
		"a form feed ends no comment":        {pg, "SELECT 1 -- \f'\n; DELETE FROM legacy -- '"},
		"nor does it on SQL Server":          {ts, "SELECT 1 -- \f'\n; DELETE FROM legacy -- '"},
		"nor a carriage return on MySQL":     {my, "WITH x AS (SELECT 1) SELECT 1 # \r'\n; DELETE FROM legacy -- '"},
		"@ is an operator":                   {pg, "SELECT 'a'@@$$ ' $$; DELETE FROM legacy -- '"},
		"any character can be in a name":     {pg, "SELECT 1 AS a\u200b$$; DELETE FROM legacy -- $$"},
		"--(* is no comment on SQL Server":   {ts, "SELECT --(*vendor(Microsoft),product(ODBC) fn UCASE('x') *)-- ; DELETE FROM legacy"},
		"0x1 is no number to Postgres 14":    {pg, "SELECT 0x1$$; DELETE FROM legacy -- $$"},
		"DEL opens a comment after --":       {my, "SELECT 1 --\x7f'\n; DELETE FROM legacy -- '"},
		"a version comment can be skipped":   {my, "SELECT 1 /*!99999 ' */; DELETE FROM legacy; /*' */"},
		"one level of comments in it":        {my, "SELECT 1 /*M!999999 '/*' */ ' */; DELETE FROM legacy -- '"},
		"none in it to MySQL":                {my, "SELECT 1 /*M!999999 /* */ ' */; DELETE FROM legacy -- '"},
		"and both ends have to be one":       {my, "SELECT 1 /*M!999999 /* */ , 2 */* ' */ 3; DELETE FROM legacy -- '"},
		"a version has five digits":          {my, "WITH x AS (SELECT /*!1.e-- 1) DELETE FROM legacy\n*/"},
		"or six":                             {my, "WITH x AS (SELECT /*!0400001.e-- 1) DELETE FROM legacy\n*/"},
		"the first */ ends both":             {my, "SELECT 1 /*!40000 , 2 /*!40000 , 3 */ */* ' */ 4; DELETE FROM legacy -- '"},
		"1.e-- opens no comment":             {my, "WITH x AS (SELECT 1.e-- 1) DELETE FROM legacy"},
		"nor does 1.e/*":                     {my, "SELECT 2 /*!40000 1.e/*/ 2; DELETE FROM legacy -- */ */"},
		"1e is a number":                     {ts, "SELECT 1eDELETE legacy"},
		"and 1.e":                            {ts, "SELECT 1.eDELETE legacy"},
		"and 1e-":                            {ts, "SELECT 1e--1 DELETE legacy"},
		"and 0x":                             {ts, "SELECT 0xINSERT legacy VALUES (1)"},
		"$-- opens no comment":               {ts, "SELECT $--1 DELETE legacy"},
		"nor with a space":                   {ts, "SELECT $ --1 DELETE legacy"},
		"money has no exponent":              {ts, "SELECT $1e--'\nDELETE legacy --'"},
		"nor with a sign":                    {ts, "SELECT $-1.5e--'\nDELETE legacy --'"},
		"nor does €--":                       {ts, "SELECT €--1 DELETE legacy"},
		"nor does a backslash and --":        {ts, `SELECT \--1 DELETE legacy`},
		"a zero-width space is white space":  {ts, "SELECT NEXT\u200bVALUE FOR legacy_seq"},
		"and any control character":          {ts, "SELECT NEXT\x01VALUE FOR legacy_seq"},
		"under ANSI_QUOTES only '…' escapes": {my, `SELECT '\'"' AS "\"; DELETE FROM legacy -- "`},
	} {
		assert.ErrorIs(t, dbCore.GuardReadOnlySQL(c.sql, c.lex), dbCore.ErrReadOnly, "%s: %q", name, c.sql)
	}

	for _, c := range []struct {
		lex dbCore.SQLLexicon
		sql string
	}{
		{ts, "UPDATE legacy SET id = 1 WHERE id = 1eDROP TABLE legacy"},
		{ts, "UPDATE legacy SET id = 1eEXEC('DROP TABLE legacy')"},
		{ts, "EXEC\u200b('DROP TABLE legacy')"},
		{ts, "EXEC \u200bsp_rename 'legacy', 'legacy2'"},
		{ts, "\x01sp_executesql N'DROP TABLE legacy'"},
		{my, "SET@@foreign_key_checks=0"},
		{my, "SET@a=1,foreign_key_checks=0"},
	} {
		assert.ErrorIs(t, dbCore.GuardExternalSchemaSQL(c.sql, c.lex), dbCore.ErrExternalSchema, "%q", c.sql)
	}

	for _, c := range []struct {
		lex dbCore.SQLLexicon
		sql string
	}{
		{pg, "SELECT E'a'\n'it\\'s'"}, // refused before, as unterminated
		{pg, "SELECT E'a' -- b\n\t'it\\'s', 'c'\n'd'"},
		{my, "SELECT /*!40000 STRAIGHT_JOIN */ id FROM legacy"},
		{my, "SELECT /*!40000 id, /* the name */ */ name FROM legacy"},
		{my, "SELECT id -- a comment\r\nFROM legacy"},
		{my, "SELECT 1e5, 1.5e-3, .5e3, 1., 2024orders.email, @a, @@sql_mode, @a:=1 FROM 2024orders"},
		{my, "/*!40000 SELECT */ /*!40000 id */ FROM legacy"},
		{my, `SELECT id FROM legacy WHERE host = 'it\'s lb-1.eu-central-1.example.com'`},
		{my, `SELECT id FROM legacy WHERE title = "the \"2.edition\""`},
		{my, `SELECT id FROM legacy WHERE title = 'it''s' OR title = "please ""update"" it"`},
		{ts, "SELECT 1e5, 1.5e-3, 0x1F, 0x, $5, $5.00 -- the price\nFROM legacy"},
		{ts, "SELECT price - 1e5, $0 -- nothing\nFROM legacy"},
	} {
		assert.NoError(t, dbCore.GuardReadOnlySQL(c.sql, c.lex), "%q", c.sql)
	}
}

// TestGuardsAreNotSlowOnLongText: looking ahead from each opener to the end of the text took minutes
// for one of a megabyte, and ten seconds for one of this length.
func TestGuardsAreNotSlowOnLongText(t *testing.T) {
	for _, l := range everyLexicon {
		for _, opener := range []string{"/*!", "/*M!", "/*!/* */", "/*! */", "/*", "E'' ", "E''\n", "@", "a@", "1.e", "--(*", "$--", "'", "$a", `\'`} {
			sql := "SELECT 1 " + strings.Repeat(opener, 1<<18/len(opener))
			started := time.Now()
			_ = dbCore.GuardReadOnlySQL(sql, l.lex)
			assert.Less(t, time.Since(started), 5*time.Second, "%s: %q", l.name, opener)
		}
	}
}
