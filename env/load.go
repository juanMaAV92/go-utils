package env

import (
	"encoding"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strconv"
	"strings"
	"time"
)

// LoadOption configures Load.
type LoadOption func(*loadOptions)

type loadOptions struct {
	prefix string
}

// WithPrefix prepends prefix and an underscore to every variable name:
// WithPrefix("DB") makes `env:"HOST"` read DB_HOST.
func WithPrefix(prefix string) LoadOption {
	return func(o *loadOptions) { o.prefix = joinPrefix(o.prefix, prefix) }
}

// Load fills a struct from environment variables, using its field tags:
//
//	type Config struct {
//		Port int    `env:"PORT" default:"8080"`
//		Host string `env:"HOST,required"`
//		DB   DB     `envPrefix:"DB"`
//	}
//
// It returns every problem joined in one error, together with the zero value of T.
// Errors name the variable but never its value, which could be a secret.
// A blank variable counts as missing.
//
// Supported types: string, bool, integers, floats, time.Duration, []string
// (comma separated), encoding.TextUnmarshaler and pointers to them, which stay
// nil when the variable is missing.
func Load[T any](opts ...LoadOption) (T, error) {
	var o loadOptions
	for _, opt := range opts {
		opt(&o)
	}
	var out, zero T
	v := reflect.ValueOf(&out).Elem()
	if v.Kind() != reflect.Struct {
		return zero, fmt.Errorf("env: Load needs a struct, got %s", v.Type())
	}
	if err := errors.Join(loadStruct(v, o.prefix)...); err != nil {
		return zero, err
	}
	return out, nil
}

func loadStruct(v reflect.Value, prefix string) []error {
	var errs []error
	for i := range v.NumField() {
		field := v.Type().Field(i)
		tag, tagged := field.Tag.Lookup("env")
		switch {
		case tagged && !field.IsExported():
			errs = append(errs, fmt.Errorf("env: field %s.%s has a tag but is not exported", v.Type(), field.Name))
		case tagged:
			if err := loadField(v.Field(i), field, tag, prefix); err != nil {
				errs = append(errs, err)
			}
		case (field.IsExported() || field.Anonymous) && field.Type.Kind() == reflect.Struct:
			errs = append(errs, loadStruct(v.Field(i), joinPrefix(prefix, field.Tag.Get("envPrefix")))...)
		case hasTags(field.Type, map[reflect.Type]bool{}):
			errs = append(errs, fmt.Errorf("env: Load cannot fill field %s.%s: use an exported struct, not a pointer or a list", v.Type(), field.Name))
		}
	}
	return errs
}

// hasTags reports whether there are env tags inside t, looking through pointers
// and lists. seen stops recursive types.
func hasTags(t reflect.Type, seen map[reflect.Type]bool) bool {
	switch t.Kind() {
	case reflect.Pointer, reflect.Slice, reflect.Array, reflect.Map:
		return hasTags(t.Elem(), seen)
	case reflect.Struct:
	default:
		return false
	}
	if seen[t] {
		return false
	}
	seen[t] = true
	for i := range t.NumField() {
		field := t.Field(i)
		if _, ok := field.Tag.Lookup("env"); ok || hasTags(field.Type, seen) {
			return true
		}
	}
	return false
}

func loadField(v reflect.Value, field reflect.StructField, tag, prefix string) error {
	name, option, hasOption := strings.Cut(tag, ",")
	if name == "" {
		return fmt.Errorf("env: field %s has a tag without a variable name", field.Name)
	}
	if hasOption && option != "required" {
		return fmt.Errorf("env: field %s has an unknown option %q", field.Name, option)
	}
	def, hasDefault := field.Tag.Lookup("default")
	if hasOption && hasDefault {
		return fmt.Errorf("env: field %s is required and also has a default", field.Name)
	}
	key := joinPrefix(prefix, name)
	if !supported(field.Type) {
		return fmt.Errorf("env: %s: unsupported type %s", key, field.Type)
	}

	// The default is always checked, so a wrong one fails even where the variable is set.
	if hasDefault && !setValue(v, def) {
		return fmt.Errorf("env: %s has an invalid default for %s", key, field.Type)
	}
	value := os.Getenv(key)
	if strings.TrimSpace(value) == "" {
		if hasOption {
			return fmt.Errorf("env: missing required variable %s", key)
		}
		return nil
	}
	if !setValue(v, value) {
		return fmt.Errorf("env: %s is not a valid %s", key, field.Type)
	}
	return nil
}

var (
	textUnmarshaler = reflect.TypeFor[encoding.TextUnmarshaler]()
	durationType    = reflect.TypeFor[time.Duration]()
)

func supported(t reflect.Type) bool {
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if reflect.PointerTo(t).Implements(textUnmarshaler) {
		return true
	}
	switch t.Kind() {
	case reflect.String, reflect.Bool, reflect.Float32, reflect.Float64,
		reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return true
	case reflect.Slice:
		return t.Elem().Kind() == reflect.String
	default:
		return false
	}
}

// setValue parses raw into v. It reports only success: strconv errors quote the value.
func setValue(v reflect.Value, raw string) bool {
	if v.Kind() == reflect.Pointer {
		v.Set(reflect.New(v.Type().Elem()))
		v = v.Elem()
	}
	if u, ok := v.Addr().Interface().(encoding.TextUnmarshaler); ok {
		return u.UnmarshalText([]byte(strings.TrimSpace(raw))) == nil
	}
	if v.Kind() == reflect.String {
		v.SetString(raw)
		return true
	}
	raw = strings.TrimSpace(raw)
	switch v.Kind() {
	case reflect.Bool:
		b, err := strconv.ParseBool(raw)
		v.SetBool(b)
		return err == nil
	case reflect.Float32, reflect.Float64:
		f, err := strconv.ParseFloat(raw, v.Type().Bits())
		v.SetFloat(f)
		return err == nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		n, err := strconv.ParseUint(raw, 10, v.Type().Bits())
		v.SetUint(n)
		return err == nil
	case reflect.Slice:
		items := splitTrim(raw, ",")
		s := reflect.MakeSlice(v.Type(), len(items), len(items))
		for i, item := range items {
			s.Index(i).SetString(item)
		}
		v.Set(s)
		return true
	default: // integers; supported() has already rejected everything else
		if v.Type() == durationType {
			d, err := time.ParseDuration(raw)
			v.SetInt(int64(d))
			return err == nil
		}
		n, err := strconv.ParseInt(raw, 10, v.Type().Bits())
		v.SetInt(n)
		return err == nil
	}
}

func joinPrefix(prefix, name string) string {
	if prefix == "" || name == "" {
		return prefix + name
	}
	return prefix + "_" + name
}
