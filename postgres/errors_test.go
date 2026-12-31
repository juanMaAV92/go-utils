package postgres

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/juanMaAV92/go-utils/logger"
	"github.com/juanMaAV92/go-utils/web"
)

const accounts = `CREATE TABLE accounts (
	id int PRIMARY KEY, email text NOT NULL CONSTRAINT accounts_email_key UNIQUE,
	age int CONSTRAINT accounts_age_check CHECK (age > 0),
	parent int CONSTRAINT accounts_parent_fkey REFERENCES accounts,
	span int4range, CONSTRAINT accounts_span_excl EXCLUDE USING gist (span WITH &&));
INSERT INTO accounts VALUES (1, 'hunter2', 20, NULL, '[1,5)')`

func TestErrors_Table(t *testing.T) {
	for _, tt := range []struct {
		name, values, constraint, code string
		want                           error
	}{
		{"unique", "(2, 'hunter2', 1, NULL, NULL)", "accounts_email_key", "23505", ErrDuplicateRecord},
		{"check", "(2, 'hunter2x', -1, NULL, NULL)", "accounts_age_check", "23514", ErrConstraintViolation},
		{"not null", "(2, NULL, 1, NULL, NULL)", "", "23502", ErrConstraintViolation},
		{"exclusion", "(2, 'hunter2x', 1, NULL, '[2,3)')", "accounts_span_excl", "23P01", ErrConstraintViolation},
		{"reference", "(2, 'hunter2x', 1, 99, NULL)", "accounts_parent_fkey", "23503", ErrInvalidReference},
	} {
		t.Run(tt.name, func(t *testing.T) {
			db, log := open(t, accounts)
			_, err := Exec(t.Context(), db, "INSERT INTO accounts VALUES "+tt.values)
			got, ok := errors.AsType[*Error](err)
			if !errors.Is(err, tt.want) || !ok || got.Constraint != tt.constraint || got.Code != tt.code || got.Table != "accounts" {
				t.Fatalf("got %#v", err)
			}
			if !strings.Contains(err.Error(), tt.constraint) || strings.Contains(err.Error(), "hunter2") {
				t.Errorf("text: %v", err)
			}
			if len(log.Entries()) != 1 || len(log.Entries(logger.WarningLevel)) != 1 {
				t.Errorf("log: %s", log.Text())
			}
		})
	}
}

func TestErrors_NotNullNamesTheColumn(t *testing.T) {
	db, _ := open(t, accounts)
	_, err := Exec(t.Context(), db, "INSERT INTO accounts (id) VALUES (2)")
	if got, ok := errors.AsType[*Error](err); !ok || got.Column != "email" || !strings.Contains(err.Error(), "email") {
		t.Errorf("got %v", err)
	}
}

func TestErrors_Unexpected(t *testing.T) {
	db, log := open(t, "")
	_, err := Exec(t.Context(), db, "SELECT * FROM nowhere")
	if err == nil || !strings.Contains(err.Error(), "nowhere") {
		t.Errorf("a wrong query must be easy to fix: %v", err)
	}
	if len(log.Entries(logger.ErrorLevel)) != 1 || !strings.Contains(log.Text(), "SELECT * FROM nowhere") {
		t.Errorf("log: %s", log.Text())
	}
}

func TestErrors_HideValues(t *testing.T) {
	db, log := open(t, accounts+`;
CREATE FUNCTION complain(v text) RETURNS void LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'bad %', v; END $$`)
	ctx := t.Context()
	type wrong struct {
		Email int `db:"email"`
	}
	for name, run := range map[string]func() error{
		"invalid text": func() error { _, err := Exec(ctx, db, "SELECT $1::text::uuid", "hunter2"); return err },
		"argument":     func() error { _, err := Exec(ctx, db, "SELECT $1::int4", "hunter2"); return err },
		"arguments":    func() error { _, err := Exec(ctx, db, "SELECT $1::int4[]", []string{"hunter2"}); return err },
		"duplicate": func() error {
			_, err := Exec(ctx, db, "INSERT INTO accounts (id, email) VALUES (5, $1)", "hunter2")
			return err
		},
		"failing row": func() error {
			_, err := Exec(ctx, db, "INSERT INTO accounts (id, email, age) VALUES (6, $1, -1)", "hunter2-b")
			return err
		},
		"raise":  func() error { _, err := Exec(ctx, db, "SELECT complain($1)", "hunter2"); return err },
		"column": func() error { _, err := One[wrong](ctx, db, "SELECT email FROM accounts"); return err },
		"json": func() error {
			_, err := One[map[string]int](ctx, db, `SELECT $1::jsonb`, `{"a":"hunter2"}`)
			return err
		},
	} {
		if err := run(); err == nil || strings.Contains(err.Error(), "hunter2") {
			t.Errorf("%s: got %v", name, err)
		} else {
			t.Log(name, "→", err)
		}
	}
	if strings.Contains(log.Text(), "hunter2") {
		t.Errorf("log: %s", log.Text())
	}
	_, err := Exec(ctx, db, "SELECT $1::text::uuid", "hunter2")
	if pgErr, ok := errors.AsType[*pgconn.PgError](err); !ok || !strings.Contains(pgErr.Message, "hunter2") {
		t.Errorf("the cause is lost: %v", err)
	}
	for _, v := range []any{"hunter2", struct{ A string }{"hunter2"}} { // Postgres rejects one, and pgx the other
		if _, err := Exec(ctx, db, "SELECT $1::int4, $2::int4", 1, v); !strings.Contains(err.Error(), "$2") || strings.Contains(err.Error(), "hunter2") {
			t.Errorf("it does not say which argument: %v", err)
		}
	}
	if _, err := Exec(ctx, db, "SELECT $1::int4", 1, 2); !strings.Contains(err.Error(), "mismatched param and argument count") {
		t.Errorf("got %v", err)
	}
}

func TestErrBusy(t *testing.T) {
	db, log := open(t, "", onePlace)
	conn, err := db.pool.Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	_, err = Exec(t.Context(), db, "SELECT 1")
	if !errors.Is(err, ErrBusy) || web.ToErrorResponse(err).HttpCode != http.StatusServiceUnavailable {
		t.Errorf("got %v", err)
	}
	if text := log.Text(); text != "" { // in a spike there are thousands, and the caller has the error
		t.Errorf("got %s", text)
	}
}

func TestErrBusy_NotIfTheCallerLeft(t *testing.T) {
	db, log := open(t, "", func(c *Config) { c.MaxPoolSize = 1 })
	conn, err := db.pool.Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	ctx, cancel := context.WithCancel(t.Context())
	failed := make(chan error, 1)
	go func() { _, err := Exec(ctx, db, "SELECT 1"); failed <- err }()
	cancel()
	if err := <-failed; !errors.Is(err, context.Canceled) || errors.Is(err, ErrBusy) {
		t.Errorf("got %v", err)
	}
	if len(log.Entries(logger.WarningLevel)) != 1 || len(log.Entries()) != 1 {
		t.Errorf("log: %s", log.Text())
	}
}

func TestErrors_HideValuesInNames(t *testing.T) {
	db, log := open(t, `CREATE TABLE t (id int);
CREATE FUNCTION deny(v text) RETURNS void LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'email % taken', v USING ERRCODE = '42501'; END $$;
CREATE FUNCTION add_column(v text) RETURNS void LANGUAGE plpgsql AS $$ BEGIN EXECUTE format('INSERT INTO t (%I) VALUES (1)', v); END $$`)
	for sql, value := range map[string]string{
		"SELECT to_tsquery($1)": "hunter2 & (", "SELECT $1::text::regclass": "hunter2", "SELECT $1::text::regtype": "hunter2",
		"SELECT $1::text::regrole": "hunter2", "SELECT current_setting($1)": "hunter2.x", "SELECT deny($1)": "hunter2",
		"SELECT add_column($1)": "hunter2", "SELECT nextval($1::text)": "hunter2",
	} {
		_, err := Exec(t.Context(), db, sql, value)
		if err == nil || strings.Contains(err.Error(), "hunter2") {
			t.Errorf("%s: got %v", sql, err)
		}
	}
	if strings.Contains(log.Text(), "hunter2") {
		t.Errorf("log: %s", log.Text())
	}
	for sql, want := range map[string]string{
		`SELECT Nickname FROM t`: "nickname", `SELECT 1 FRM t x`: "syntax error", `SELECT id + 'a'::text FROM t`: "operator does not exist",
	} {
		if _, err := Exec(t.Context(), db, sql); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s must be easy to fix: %v", sql, err)
		}
	}
}

func TestErrors_OtherLanguage(t *testing.T) {
	for message, shown := range map[string]bool{
		`relation "users" does not exist`: true, `relation "hunter2" does not exist`: false,
		`no existe la relación «hunter2»`: false, `Relation „hunter2“ existiert nicht`: false,
	} {
		err := translate(t.Context(), "SELECT * FROM Users", &pgconn.PgError{Code: "42P01", Message: message})
		if got := strings.Contains(err.Error(), message); got != shown {
			t.Errorf("got %v", err)
		}
	}
	copyFailed := &pgconn.PgError{Code: "57014", Message: "falló COPY desde stdin: hunter2", Routine: "CopyGetData"}
	if err := translate(t.Context(), "COPY t", copyFailed); strings.Contains(err.Error(), "hunter2") {
		t.Errorf("got %v", err)
	}
}

func TestError_WrittenByHand(t *testing.T) {
	err := error(&Error{Code: "23505", Constraint: "users_email_key"})
	if !errors.Is(err, ErrDuplicateRecord) || err.Error() != "postgres: duplicate record (users_email_key)" {
		t.Errorf("a test double must work: %v", err)
	}
	if got := (&Error{Code: "42P01"}).Error(); !strings.Contains(got, "42P01") {
		t.Errorf("got %s", got)
	}
}

func TestErrors_SayWhatHappened(t *testing.T) {
	db, _ := open(t, "")
	if _, err := One[int](t.Context(), db, "SELECT 1, 2"); err == nil || !strings.Contains(err.Error(), "2") || !strings.Contains(err.Error(), "column") {
		t.Errorf("two columns for one value: %v", err)
	}
	_ = db.Close(t.Context())
	if _, err := Exec(t.Context(), db, "SELECT 1"); err == nil || !strings.Contains(err.Error(), "closed") {
		t.Errorf("after Close: %v", err)
	}
}

func TestErrors_ConnectionLostInTx(t *testing.T) {
	db, _ := open(t, "")
	err := db.Tx(t.Context(), func(ctx context.Context) error {
		short, cancel := context.WithCancel(ctx)
		cancel()
		_, _ = Exec(short, db, "SELECT 1")
		conn := ctx.Value(txKey{db}).(*txState).tx.Conn()
		_ = conn.Close(ctx)
		_, err := Exec(ctx, db, "SELECT 1")
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "connection") {
		t.Errorf("got %v", err)
	}
}
