package env

import (
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"time"
)

type loadConfig struct {
	Port    int           `env:"PORT" default:"8080"`
	Host    string        `env:"HOST,required"`
	Timeout time.Duration `env:"TIMEOUT" default:"30s"`
	Origins []string      `env:"ORIGINS"`
	Ignored string
}

func TestLoad_DefaultsAndValues(t *testing.T) {
	t.Setenv("HOST", "a")
	t.Setenv("ORIGINS", "x, y,")
	got, err := Load[loadConfig]()
	if err != nil {
		t.Fatal(err)
	}
	want := loadConfig{Port: 8080, Host: "a", Timeout: 30 * time.Second, Origins: []string{"x", "y"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestLoad_ReportsAllErrors(t *testing.T) {
	t.Setenv("PORT", "abc")
	t.Setenv("TIMEOUT", "xyz")
	got, err := Load[loadConfig]()
	if err == nil {
		t.Fatal("expected an error")
	}
	for _, key := range []string{"HOST", "PORT", "TIMEOUT"} {
		if !strings.Contains(err.Error(), key) {
			t.Errorf("error does not mention %s: %v", key, err)
		}
	}
	if !reflect.DeepEqual(got, loadConfig{}) {
		t.Errorf("want the zero value on error, got %+v", got)
	}
}

func TestLoad_ErrorNeverContainsValue(t *testing.T) {
	const secret = "s3cr3t-value"
	type all struct {
		Int      int           `env:"V_INT"`
		Uint     uint8         `env:"V_UINT"`
		Float    float64       `env:"V_FLOAT"`
		Bool     bool          `env:"V_BOOL"`
		Duration time.Duration `env:"V_DURATION"`
		Level    slog.Level    `env:"V_LEVEL"`
	}
	keys := []string{"V_INT", "V_UINT", "V_FLOAT", "V_BOOL", "V_DURATION", "V_LEVEL"}
	for _, k := range keys {
		t.Setenv(k, secret)
	}
	_, err := Load[all]()
	if err == nil {
		t.Fatal("expected an error")
	}
	for _, k := range keys {
		if !strings.Contains(err.Error(), k) {
			t.Errorf("error does not mention %s", k)
		}
	}
	if strings.Contains(err.Error(), secret) {
		t.Errorf("error leaks the value: %v", err)
	}
}

func TestLoad_Prefix(t *testing.T) {
	type db struct {
		Host string `env:"HOST,required"`
	}
	type cfg struct {
		Host string `env:"HOST,required"`
		DB   db     `envPrefix:"DB"`
		Same db
	}
	t.Setenv("ORDERS_HOST", "api")
	t.Setenv("ORDERS_DB_HOST", "pg")
	got, err := Load[cfg](WithPrefix("ORDERS"))
	if err != nil {
		t.Fatal(err)
	}
	if got.Host != "api" || got.DB.Host != "pg" || got.Same.Host != "api" {
		t.Errorf("got %+v", got)
	}
}

func TestLoad_BlankIsMissing(t *testing.T) {
	t.Setenv("HOST", "  ")
	t.Setenv("PORT", " ")
	_, err := Load[loadConfig]()
	if err == nil || !strings.Contains(err.Error(), "HOST") {
		t.Errorf("want missing HOST, got %v", err)
	}
	if err != nil && strings.Contains(err.Error(), "PORT") {
		t.Errorf("a blank PORT must take its default: %v", err)
	}
}

func TestLoad_PointerNilWhenMissing(t *testing.T) {
	type cfg struct {
		Set   *int           `env:"SET"`
		Unset *time.Duration `env:"UNSET"`
	}
	t.Setenv("SET", "0")
	got, err := Load[cfg]()
	if err != nil {
		t.Fatal(err)
	}
	if got.Set == nil || *got.Set != 0 || got.Unset != nil {
		t.Errorf("got %+v", got)
	}
}

func TestLoad_TextUnmarshaler(t *testing.T) {
	type cfg struct {
		Level slog.Level  `env:"LEVEL" default:"WARN"`
		Ptr   *slog.Level `env:"PTR"`
	}
	t.Setenv("PTR", "ERROR")
	got, err := Load[cfg]()
	if err != nil {
		t.Fatal(err)
	}
	if got.Level != slog.LevelWarn || got.Ptr == nil || *got.Ptr != slog.LevelError {
		t.Errorf("got %+v", got)
	}
}

func TestLoad_ScalarKinds(t *testing.T) {
	type cfg struct {
		I int64   `env:"I"`
		U uint16  `env:"U"`
		F float32 `env:"F"`
		B bool    `env:"B"`
	}
	t.Setenv("I", "-9")
	t.Setenv("U", "9")
	t.Setenv("F", "1.5")
	t.Setenv("B", "true")
	got, err := Load[cfg]()
	if err != nil || got != (cfg{-9, 9, 1.5, true}) {
		t.Errorf("got %+v, %v", got, err)
	}
}

func TestLoad_RejectsBadStruct(t *testing.T) {
	type unsupported struct {
		V map[string]string `env:"V"`
	}
	type unexported struct {
		v string `env:"V"`
	}
	type requiredWithDefault struct {
		V string `env:"V,required" default:"x"`
	}
	type badDefault struct {
		V int `env:"V" default:"x"`
	}
	type badOption struct {
		V string `env:"V,requird"`
	}
	type emptyName struct {
		V string `env:",required"`
	}
	_ = unexported{}.v
	load := map[string]func() error{
		"unsupported type":      func() error { _, err := Load[unsupported](); return err },
		"unexported field":      func() error { _, err := Load[unexported](); return err },
		"required with default": func() error { _, err := Load[requiredWithDefault](); return err },
		"invalid default":       func() error { _, err := Load[badDefault](); return err },
		"unknown option":        func() error { _, err := Load[badOption](); return err },
		"empty name":            func() error { _, err := Load[emptyName](); return err },
		"not a struct":          func() error { _, err := Load[int](); return err },
	}
	for name, fn := range load {
		t.Run(name, func(t *testing.T) {
			t.Setenv("V", "")
			if fn() == nil {
				t.Error("expected an error")
			}
		})
	}
}

type hiddenConfig struct {
	Key string `env:"KEY,required"`
}

func TestLoad_EmbeddedUnexportedStruct(t *testing.T) {
	type config struct{ hiddenConfig }
	if _, err := Load[config](); err == nil || !strings.Contains(err.Error(), "KEY") {
		t.Errorf("got %v, want an error that names KEY", err)
	}
	t.Setenv("KEY", "a")
	if got, err := Load[config](); err != nil || got.Key != "a" {
		t.Errorf("got %+v, %v", got, err)
	}
}

// Tags that Load cannot reach must not be skipped in silence.
func TestLoad_RejectsUnreachableTags(t *testing.T) {
	type tree struct {
		Next *tree
		Key  string `env:"KEY"`
	}
	check := func(field string, err error) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), field) {
			t.Errorf("got %v, want an error that names %s", err, field)
		}
	}
	_, err := Load[struct{ DB *hiddenConfig }]()
	check("DB", err)
	_, err = Load[struct{ db hiddenConfig }]()
	check("db", err)
	_, err = Load[struct{ List []hiddenConfig }]()
	check("List", err)
	_, err = Load[struct{ *hiddenConfig }]()
	check("hiddenConfig", err)
	_, err = Load[tree]()
	check("Next", err)

	type plain struct {
		Next *plain
		Log  *slog.Logger
	}
	if _, err := Load[plain](); err != nil {
		t.Errorf("a pointer without tags inside is fine, got %v", err)
	}
}
