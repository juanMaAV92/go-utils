package postgres

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// ErrNoCondition means that Update, Delete or SoftDelete got an empty condition. For
// all the rows, use Where("true").
var ErrNoCondition = errors.New(`postgres: the condition is empty; for all the rows use Where("true")`)

// Cond is a condition made by Where.
type Cond struct{ fragment }

type fragment struct {
	sql  string
	args []any
}

// Where is the condition of an Update, a Delete or a SoftDelete. Each ? is an argument,
// and ?? is a real question mark, for the operators of jsonb.
//
//	Where("id = ?", id)
//	Where("id = ANY(?)", ids)
func Where(sql string, args ...any) Cond { return Cond{fragment{sql, args}} }

type expr struct{ fragment }

// Expr is a value of Set that the database calculates, such as Expr("version + 1") or
// Expr("balance - ?", amount). It must not have text of a user in sql.
func Expr(sql string, args ...any) any { return expr{fragment{sql, args}} }

// builder makes SQL while numbering its arguments.
type builder struct {
	strings.Builder
	args []any
}

// add writes a fragment, with its arguments after those already there.
func (b *builder) add(f fragment) error {
	sql, err := number(f.sql, len(b.args), f.args)
	if err != nil {
		return err
	}
	b.WriteString(sql)
	if strings.Contains(sql, "--") { // a comment would hide what follows
		b.WriteByte('\n')
	}
	b.args = append(b.args, f.args...)
	return nil
}

// condition writes a fragment between parentheses.
func (b *builder) condition(f fragment) error {
	b.WriteByte('(')
	if err := b.add(f); err != nil {
		return err
	}
	b.WriteByte(')')
	return nil
}

// number replaces each ? with $n, starting after used, and ?? with ?. It leaves texts,
// quoted names and comments alone.
func number(sql string, used int, args []any) (string, error) {
	var b strings.Builder
	n := 0
	for i := 0; i < len(sql); {
		if skip := literal(sql, i); skip != 0 {
			if skip < 0 {
				return "", plainError("a text, a name or a comment has no end in " + shortSQL(sql))
			}
			b.WriteString(sql[i : i+skip])
			i += skip
			continue
		}
		switch {
		case strings.HasPrefix(sql[i:], "??"):
			b.WriteByte('?')
			i++
		case sql[i] == '?':
			n++
			b.WriteString("$" + strconv.Itoa(used+n))
		case sql[i] == '$' && i+1 < len(sql) && sql[i+1] >= '0' && sql[i+1] <= '9' && (i == 0 || !isWord(sql[i-1])):
			return "", plainError("use ? and not $1 for the arguments of " + shortSQL(sql))
		default:
			b.WriteByte(sql[i])
		}
		i++
	}
	if n != len(args) {
		return "", plainError(fmt.Sprintf("there are %d ? for %d arguments in %s", n, len(args), shortSQL(sql)))
	}
	for _, arg := range args {
		if _, ok := arg.(expr); ok {
			return "", plainError("Expr is only for the values of Set, not for an argument of " + shortSQL(sql))
		}
	}
	return b.String(), nil
}

// literal returns the length of the text, quoted name or comment that starts at i, 0 if
// there is none, or -1 if it has no end.
func literal(sql string, i int) int {
	rest := sql[i:]
	until := func(start int, end string) int {
		if n := strings.Index(rest[start:], end); n >= 0 {
			return start + n + len(end)
		}
		return -1
	}
	switch {
	case rest[0] == '"':
		return until(1, `"`)
	case rest[0] == '\'':
		if i == 0 || sql[i-1]|0x20 != 'e' || i > 1 && isWord(sql[i-2]) {
			return until(1, "'") // a '' inside is the same as two texts in a row
		}
		for j := 1; j < len(rest); j++ {
			switch rest[j] {
			case '\\':
				j++
			case '\'':
				if j+1 == len(rest) || rest[j+1] != '\'' {
					return j + 1
				}
				j++
			}
		}
		return -1
	case strings.HasPrefix(rest, "--"):
		if n := until(2, "\n"); n > 0 {
			return n
		}
		return len(rest)
	case strings.HasPrefix(rest, "/*"):
		depth := 1
		for j := 2; j+1 < len(rest); j++ {
			switch rest[j : j+2] {
			case "/*":
				depth++
				j++
			case "*/":
				depth--
				j++
				if depth == 0 {
					return j + 1
				}
			}
		}
		return -1
	case rest[0] == '$' && (i == 0 || !isWord(sql[i-1])):
		j := 1
		for j < len(rest) && isWord(rest[j]) {
			j++
		}
		if j == len(rest) || rest[j] != '$' || j > 1 && rest[1] <= '9' {
			return 0 // such as $1
		}
		return until(j+1, rest[:j+1])
	}
	return 0
}

func isWord(c byte) bool {
	return c == '_' || c >= 0x80 || c >= '0' && c <= '9' || c|0x20 >= 'a' && c|0x20 <= 'z'
}
