package postgres

import (
	"strings"
	"testing"
)

func TestWhere_Placeholders(t *testing.T) {
	for _, tt := range []struct {
		sql  string
		args int
		want string
	}{
		{"a = ? AND b = ?", 2, "a = $3 AND b = $4"},
		{"a = 'why?' AND b = ?", 1, "a = 'why?' AND b = $3"},
		{"a = 'it''s?' AND b = ?", 1, "a = 'it''s?' AND b = $3"},
		{`a = E'it\'s?' AND b = ?`, 1, `a = E'it\'s?' AND b = $3`},
		{`a = E'a''b\'c ?' AND b = ?`, 1, `a = E'a''b\'c ?' AND b = $3`},
		{`a = 'back\' AND b = ?`, 1, `a = 'back\' AND b = $3`},
		{`"col?" = ?`, 1, `"col?" = $3`},
		{"a = $$why?$$ AND b = ?", 1, "a = $$why?$$ AND b = $3"},
		{"a = $x$ $$ ? $x$ AND b = ?", 1, "a = $x$ $$ ? $x$ AND b = $3"},
		{"a = ? -- really?\n AND b = ?", 2, "a = $3 -- really?\n AND b = $4"},
		{"a = ? /* ? /* ? */ ? */ AND b = ?", 2, "a = $3 /* ? /* ? */ ? */ AND b = $4"},
		{"tags ?? ? AND tags ??| ?", 2, "tags ? $3 AND tags ?| $4"},
		{"name = 'ñ' AND b = ?", 1, "name = 'ñ' AND b = $3"},
		{"a - 1 = ? / 2", 1, "a - 1 = $3 / 2"},
		{"a = ?", 0, ""}, {"a = 1", 1, ""}, {"a = $1", 1, ""}, {"a = $1", 0, ""}, {"a = $1 AND b = ?", 1, ""}, {"a = 'open ?", 1, ""}, {"a = ? /* open", 1, ""},
	} {
		got, err := number(tt.sql, 2, make([]any, tt.args))
		if got != tt.want || (err == nil) != (tt.want != "") {
			t.Errorf("%s: got %q, %v", tt.sql, got, err)
		}
	}
}

func TestWhere_ErrorHidesValues(t *testing.T) {
	_, err := number("a = ? AND b = ?", 0, []any{"hunter2"})
	if err == nil || strings.Contains(err.Error(), "hunter2") || !strings.Contains(err.Error(), "2") {
		t.Errorf("got %v", err)
	}
	if _, err := number("a = ?", 0, []any{Expr("now()")}); err == nil || !strings.Contains(err.Error(), "Expr") {
		t.Errorf("got %v", err)
	}
}
