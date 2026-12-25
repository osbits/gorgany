package orm

import (
	"context"
	"database/sql/driver"
	"hash/maphash"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm/schema"
)

// digest returns a text that two column values share when they are the same value, whichever Go
// types hold them: a *int64 foreign key and the int key it points at, say. It returns false for a
// value it cannot judge, such as a struct that is not a driver.Valuer.
func digest(value any) (string, bool) {
	if valuer, ok := value.(driver.Valuer); ok && !isNilValue(value) {
		converted, err := valuer.Value()
		if err != nil {
			return "", false
		}
		value = converted
	}
	if value == nil {
		return "null", true
	}
	if at, ok := value.(time.Time); ok {
		return "t" + at.UTC().Format(time.RFC3339Nano), true
	}

	v := reflect.ValueOf(value)
	switch v.Kind() {
	case reflect.Ptr:
		if v.IsNil() {
			return "null", true
		}
		return digest(v.Elem().Interface())
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return "n" + strconv.FormatInt(v.Int(), 10), true
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return "n" + strconv.FormatUint(v.Uint(), 10), true
	case reflect.Float32, reflect.Float64:
		return "f" + strconv.FormatFloat(v.Float(), 'g', -1, 64), true
	case reflect.Bool:
		return "b" + strconv.FormatBool(v.Bool()), true
	case reflect.String:
		return "s" + v.String(), true
	case reflect.Slice, reflect.Array:
		if v.Type().Elem().Kind() != reflect.Uint8 {
			return "", false
		}
		if v.Kind() == reflect.Slice && v.IsNil() {
			return "null", true
		}
		bytes := make([]byte, v.Len())
		reflect.Copy(reflect.ValueOf(bytes), v)
		return "s" + string(bytes), true
	}
	return "", false
}

// digestAll is digest for a key of several columns.
func digestAll(values []any) (string, bool) {
	var key strings.Builder
	for _, value := range values {
		text, ok := digest(value)
		if !ok {
			return "", false
		}
		key.WriteString(strconv.Itoa(len(text)) + ":" + text)
	}
	return key.String(), true
}

var snapshotSeed = maphash.MakeSeed()

// snapshot is what an entity's columns held when its row was last read or written, one hash for
// each of the schema's DBNames, and 0 for a value that cannot be judged.
//
// The ORM keeps one for the entities it reaches through a relation. A cascading Save writes only
// those that changed since: an entity that was loaded to be looked at used to be written back
// whole, over whatever another session had stored in the meantime.
type snapshot []uint64

func takeSnapshot(ctx context.Context, s *schema.Schema, v reflect.Value) snapshot {
	taken := make(snapshot, len(s.DBNames))
	for i := range s.DBNames {
		taken[i] = hashColumn(ctx, s, v, i)
	}
	return taken
}

func hashColumn(ctx context.Context, s *schema.Schema, v reflect.Value, column int) uint64 {
	value, _ := s.FieldsByDBName[s.DBNames[column]].ValueOf(ctx, v)
	text, ok := digest(value)
	if !ok {
		return 0
	}
	return maphash.String(snapshotSeed, text) | 1
}

// unchanged reports whether v still holds what it held when the snapshot was taken. A column that
// cannot be judged counts as changed.
func (taken snapshot) unchanged(ctx context.Context, s *schema.Schema, v reflect.Value) bool {
	if len(taken) == 0 || len(taken) != len(s.DBNames) {
		return false
	}
	for i := range s.DBNames {
		if taken[i] == 0 || taken[i] != hashColumn(ctx, s, v, i) {
			return false
		}
	}
	return true
}

// renew records what columns of v hold now.
func (taken snapshot) renew(ctx context.Context, s *schema.Schema, v reflect.Value, columns []string) {
	if len(taken) != len(s.DBNames) {
		return
	}
	for i, name := range s.DBNames {
		if slices.Contains(columns, name) {
			taken[i] = hashColumn(ctx, s, v, i)
		}
	}
}
