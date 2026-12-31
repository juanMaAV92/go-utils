package postgres

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"regexp"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Errors of a query, for errors.Is. Those about a constraint come inside an *Error.
var (
	ErrNotFound            = errors.New("postgres: not found")
	ErrTooManyRows         = errors.New("postgres: more than one row")
	ErrDuplicateRecord     = errors.New("duplicate record")
	ErrConstraintViolation = errors.New("constraint violation") // check, not null or exclusion
	ErrInvalidReference    = errors.New("invalid reference")
)

// Error is a failure reported by Postgres. Its text never has the values of the query:
// they are only in its cause, a *pgconn.PgError, so do not log or answer with that.
type Error struct {
	Code       string // SQLSTATE
	Constraint string
	Table      string
	Column     string

	kind  error
	cause *pgconn.PgError
}

func (e *Error) Error() string {
	text := "postgres: "
	switch {
	case e.kind != nil:
		text += e.kind.Error()
	case strings.HasPrefix(e.cause.Message, "COPY from stdin failed"): // it repeats an error of pgx
		return text + "a value of the rows does not fit in its column (" + e.Code + ")"
	case quotesValues(e.Code):
		text += "the query failed with code " + e.Code
		if m := inParameter.FindStringSubmatch(e.cause.Where); m != nil {
			text += " in the argument " + m[1]
		}
		return text
	default:
		return text + e.cause.Message + " (" + e.Code + ")"
	}
	if name := cmp.Or(e.Constraint, e.Column); name != "" {
		text += " (" + name + ")"
	}
	return text
}

// Unwrap gives the matching error of this package, if there is one, and the cause.
func (e *Error) Unwrap() []error {
	if e.kind == nil {
		return []error{e.cause}
	}
	return []error{e.kind, e.cause}
}

// quotesValues tells whether the message of a code may have a value. Only classes that
// speak of the statement or of the server are known not to.
func quotesValues(code string) bool {
	if len(code) < 2 {
		return true
	}
	switch code[:2] {
	case "08", "0A", "23", "25", "26", "28", "3D", "40", "42", "53", "54", "55", "57", "58":
		return false
	}
	return true
}

var kinds = map[string]error{
	"23505": ErrDuplicateRecord,
	"23514": ErrConstraintViolation,
	"23502": ErrConstraintViolation,
	"23P01": ErrConstraintViolation,
	"23503": ErrInvalidReference,
}

const queryCanceled = "57014"

// translate turns an error of pgx into one of this package without values.
func translate(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	pgErr, answered := errors.AsType[*pgconn.PgError](err)
	if ctx.Err() != nil && (!answered || pgErr.Code == queryCanceled) {
		return fmt.Errorf("postgres: %w", ctx.Err())
	}
	switch {
	case answered:
		return &Error{
			Code: pgErr.Code, Constraint: pgErr.ConstraintName, Table: pgErr.TableName, Column: pgErr.ColumnName,
			kind: kinds[pgErr.Code], cause: pgErr,
		}
	case errors.Is(err, pgx.ErrNoRows):
		return ErrNotFound
	case errors.Is(err, pgx.ErrTooManyRows):
		return ErrTooManyRows
	case errors.Is(err, ErrBusy), errors.Is(err, ErrTxEnded):
		return err
	}
	if own, ok := errors.AsType[plainError](err); ok {
		return own
	}
	return &hiddenError{text: "postgres: " + describe(err), cause: err}
}

// hiddenError has an error of pgx as its cause but not in its text, because pgx quotes
// the values that it cannot convert.
type hiddenError struct {
	text  string
	cause error
}

func (e *hiddenError) Error() string { return e.text }
func (e *hiddenError) Unwrap() error { return e.cause }

var (
	inParameter = regexp.MustCompile(`parameter (\$\d+)`)
	badArgument = regexp.MustCompile(`^failed to encode args\[(\d+)\]`)
	safeText    = regexp.MustCompile(`^(expected \d+ arguments, got \d+$|mismatched param and argument count$|cannot find field |struct doesn't have corresponding row field )`)
)

func describe(err error) string {
	text := err.Error()
	if m := badArgument.FindStringSubmatch(text); m != nil {
		i, _ := strconv.Atoi(m[1])
		return fmt.Sprintf("the argument $%d does not fit its type in the query", i+1)
	}
	if strings.HasSuffix(text, "conn busy") {
		return "a transaction was used from several goroutines at once, or while reading the rows of another query"
	}
	if safeText.MatchString(text) {
		return text
	}
	if scan, ok := errors.AsType[pgx.ScanArgError](err); ok {
		if strings.Contains(scan.Err.Error(), "cannot scan NULL into") {
			return fmt.Sprintf("the column %s is NULL and its field cannot be", scan.FieldName)
		}
		return fmt.Sprintf("the column %s does not fit in its field", scan.FieldName)
	}
	_, connecting := errors.AsType[*pgconn.ConnectError](err)
	_, network := errors.AsType[net.Error](err)
	if connecting || network || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) {
		return text
	}
	return fmt.Sprintf("the query failed with a %T", err)
}

func (db *DB) logFailure(ctx context.Context, sql string, err error) {
	if db.log == nil || errors.Is(err, ErrNotFound) {
		return
	}
	args := []any{"error", err.Error(), "sql", shortSQL(sql)}
	pgErr, _ := errors.AsType[*Error](err)
	if pgErr != nil {
		args = append(args, "code", pgErr.Code)
	}
	if errors.Is(err, context.Canceled) || pgErr != nil && pgErr.kind != nil {
		db.log.Warning(ctx, "postgres.query", "query failed", args...)
		return
	}
	db.log.Error(ctx, "postgres.query", "query failed", args...)
}

const maxSQL = 2048

// shortSQL puts a statement in one line and cuts it.
func shortSQL(sql string) string {
	more := ""
	if len(sql) > 4*maxSQL { // a large batch has megabytes
		sql, more = strings.ToValidUTF8(sql[:4*maxSQL], ""), "…"
	}
	sql = strings.Join(strings.Fields(sql), " ")
	if len(sql) > maxSQL {
		return strings.ToValidUTF8(sql[:maxSQL], "") + "…"
	}
	return sql + more
}
