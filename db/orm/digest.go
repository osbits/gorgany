package orm

import (
	"database/sql/driver"
	"hash/maphash"
	"math"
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
	if pointer := reflect.ValueOf(value); pointer.Kind() == reflect.Pointer && pointer.IsNil() {
		return "null", true
	}
	if valuer, ok := value.(driver.Valuer); ok { // a nil slice or map can have a value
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
	case reflect.Pointer:
		if v.IsNil() {
			return "null", true // of a type that a Valuer returned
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
// A cascading Save writes only the entities that changed since: one that was loaded to be looked at
// used to be written back whole, over whatever another session had stored in the meantime.
//
// It compares an entity with itself, so it hashes the Go values as they are. Their Value methods are
// not called, which may encrypt, or be slow, for every row that is read.
type snapshot []uint64

func takeSnapshot(s *schema.Schema, v reflect.Value) snapshot {
	taken := make(snapshot, len(s.DBNames))
	for i := range s.DBNames {
		taken[i] = hashColumn(s, v, i)
	}
	return taken
}

func hashColumn(s *schema.Schema, v reflect.Value, column int) uint64 {
	var h maphash.Hash
	h.SetSeed(snapshotSeed)
	if field, ok := fieldAt(v, s.FieldsByDBName[s.DBNames[column]]); ok && !hashValue(&h, field, 0) {
		return 0
	}
	return h.Sum64() | 1
}

// maxHashDepth ends the walk through a value that refers to itself.
const maxHashDepth = 32

var timeType = reflect.TypeOf(time.Time{})

// hashValue adds v to h. It reports false for a value that cannot be judged.
func hashValue(h *maphash.Hash, v reflect.Value, depth int) bool {
	if depth > maxHashDepth {
		return false
	}
	number := func(n uint64) { maphash.WriteComparable(h, n) }
	kind := v.Kind()
	number(uint64(kind))
	switch kind {
	case reflect.Bool:
		maphash.WriteComparable(h, v.Bool())
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		number(uint64(v.Int()))
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		number(v.Uint())
	case reflect.Float32, reflect.Float64:
		number(math.Float64bits(v.Float()))
	case reflect.Complex64, reflect.Complex128:
		number(math.Float64bits(real(v.Complex())))
		number(math.Float64bits(imag(v.Complex())))
	case reflect.String:
		number(uint64(v.Len()))
		h.WriteString(v.String())
	case reflect.Pointer, reflect.Interface:
		if v.IsNil() {
			number(0)
			return true
		}
		number(1)
		if kind == reflect.Interface {
			h.WriteString(v.Elem().Type().String())
		}
		return hashValue(h, v.Elem(), depth+1)
	case reflect.Slice, reflect.Array:
		if kind == reflect.Slice && v.IsNil() {
			number(0)
			return true
		}
		number(uint64(v.Len()) + 1)
		if kind == reflect.Slice && v.Type().Elem().Kind() == reflect.Uint8 {
			h.Write(v.Bytes())
			return true
		}
		for i := range v.Len() {
			if !hashValue(h, v.Index(i), depth+1) {
				return false
			}
		}
	case reflect.Struct:
		if v.Type() == timeType && v.CanInterface() {
			at := v.Interface().(time.Time)
			number(uint64(at.Unix()))
			number(uint64(at.Nanosecond()))
			return true
		}
		for i := range v.NumField() {
			if !hashValue(h, v.Field(i), depth+1) {
				return false
			}
		}
	case reflect.Map:
		if v.IsNil() {
			number(0)
			return true
		}
		number(uint64(v.Len()) + 1)
		var sum uint64 // in any order
		for entries := v.MapRange(); entries.Next(); {
			var entry maphash.Hash
			entry.SetSeed(snapshotSeed)
			if !hashValue(&entry, entries.Key(), depth+1) || !hashValue(&entry, entries.Value(), depth+1) {
				return false
			}
			sum += entry.Sum64()
		}
		number(sum)
	default:
		return false
	}
	return true
}

// unchanged reports whether v still holds what it held when the snapshot was taken. A column that
// cannot be judged counts as changed.
func (taken snapshot) unchanged(s *schema.Schema, v reflect.Value) bool {
	if len(taken) == 0 || len(taken) != len(s.DBNames) {
		return false
	}
	for i := range s.DBNames {
		if taken[i] == 0 || taken[i] != hashColumn(s, v, i) {
			return false
		}
	}
	return true
}

// sameKey reports whether v has the primary key it had when the snapshot was taken, as far as that
// is known.
func (taken snapshot) sameKey(s *schema.Schema, v reflect.Value) bool {
	if len(taken) != len(s.DBNames) {
		return true
	}
	for i, name := range s.DBNames {
		if s.FieldsByDBName[name].PrimaryKey && taken[i] != 0 && taken[i] != hashColumn(s, v, i) {
			return false
		}
	}
	return true
}

// renewed returns taken with what columns of v hold now.
func (taken snapshot) renewed(s *schema.Schema, v reflect.Value, columns []string) snapshot {
	if len(taken) != len(s.DBNames) {
		return taken
	}
	taken = slices.Clone(taken)
	for i, name := range s.DBNames {
		if slices.Contains(columns, name) {
			taken[i] = hashColumn(s, v, i)
		}
	}
	return taken
}

// changed returns the columns of v that hold something else than when the snapshot was taken.
func (taken snapshot) changed(s *schema.Schema, v reflect.Value) []string {
	var columns []string
	for i, name := range s.DBNames {
		if len(taken) != len(s.DBNames) || taken[i] != hashColumn(s, v, i) {
			columns = append(columns, name)
		}
	}
	return columns
}
