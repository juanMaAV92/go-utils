package postgres

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

// Table writes the rows of a table. Make each one once, as a package variable: it is
// safe for concurrent use. To read, use One and Many.
type Table[T any] struct {
	name       pgx.Identifier
	quoted     string
	columns    []column
	byName     map[string]*column
	softDelete *column
	returning  string
	inserts    sync.Map // which columns are left out → SQL
}

type column struct {
	name, quoted string
	index        []int // of the field, through embedded structs
	omitZero     bool
	autoUpdate   bool
	readOnly     bool
}

// NewTable describes a table, such as "users" or "app.users", from the `db` tags of T.
// Each exported field needs one, with the name of the column and maybe an option:
//
//	db:"id,omitzero"           if the field is zero, Insert leaves the column to its DEFAULT
//	db:"updated_at,autoupdate" like omitzero, and Update sets it to now()
//	db:"deleted_at,softdelete" SoftDelete sets it to now(), and Update skips those rows
//	db:"total,readonly"        never written, such as a generated column
//	db:"-"                     not a column
//
// The fields of an embedded struct count as those of T. It panics if T or name are
// wrong, which is something to find out when the program starts.
func NewTable[T any](name string) *Table[T] {
	t := &Table[T]{name: strings.Split(name, "."), byName: map[string]*column{}}
	if slices.Contains(t.name, "") {
		panic(fmt.Sprintf("postgres: the table name %q is not valid", name))
	}
	t.quoted = t.name.Sanitize()
	typ := reflect.TypeFor[T]()
	if typ.Kind() != reflect.Struct {
		panic(fmt.Sprintf("postgres: table %s: %s is not a struct", name, typ))
	}
	fail := func(f reflect.StructField, problem string) {
		panic(fmt.Sprintf("postgres: table %s: field %s of %s: %s", name, f.Name, typ, problem))
	}
	softDelete := ""
	var add func(typ reflect.Type, path []int)
	add = func(typ reflect.Type, path []int) {
		for f := range typ.Fields() {
			tag, tagged := f.Tag.Lookup("db")
			index := append(slices.Clone(path), f.Index...)
			switch {
			case f.Anonymous && f.Type.Kind() == reflect.Struct:
				if tagged {
					fail(f, "an embedded struct takes no db tag")
				}
				add(f.Type, index)
				continue
			case f.Anonymous && !tagged:
				fail(f, "embed a struct, not a pointer or another type")
			case !f.IsExported() || tag == "-":
				continue
			case !tagged:
				fail(f, `it has no db tag; use db:"-" if it is not a column`)
			}
			column, options, _ := strings.Cut(tag, ",")
			c := t.newColumn(column, index)
			switch options {
			case "":
			case "omitzero":
				c.omitZero = true
			case "autoupdate":
				c.omitZero, c.autoUpdate = true, true
			case "readonly":
				c.readOnly = true
			case "softdelete":
				if softDelete != "" {
					fail(f, "there is already a softdelete column, "+softDelete)
				}
				if f.Type == reflect.TypeFor[time.Time]() {
					fail(f, "a softdelete column must be nullable, such as *time.Time")
				}
				softDelete = column
			default:
				fail(f, fmt.Sprintf("unknown option %q", options))
			}
			if column == "" {
				fail(f, "its db tag has no column name")
			}
			if t.byName[column] != nil {
				fail(f, "the column "+column+" is repeated")
			}
			t.byName[column] = &c
			t.columns = append(t.columns, c)
		}
	}
	add(typ, nil)
	if len(t.columns) == 0 {
		panic(fmt.Sprintf("postgres: table %s: %s has no columns", name, typ))
	}
	t.softDelete = t.byName[softDelete]
	names := make([]string, len(t.columns))
	for i, c := range t.columns {
		names[i] = c.quoted
	}
	t.returning = " RETURNING " + strings.Join(names, ", ")
	return t
}

func (t *Table[T]) newColumn(name string, index []int) column {
	return column{name: name, quoted: pgx.Identifier{name}.Sanitize(), index: index}
}

// omits tells whether Insert leaves the column of a field out.
func (c *column) omits(field reflect.Value) bool {
	if c.readOnly {
		return true
	}
	if !c.omitZero {
		return false
	}
	if z, ok := field.Interface().(interface{ IsZero() bool }); ok && (field.Kind() != reflect.Pointer || !field.IsNil()) {
		return z.IsZero()
	}
	return field.IsZero()
}
