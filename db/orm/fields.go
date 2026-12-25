package orm

import (
	"context"
	"reflect"

	"gorm.io/gorm/schema"
)

// insertedColumns returns the column list and values of an INSERT of v: every column the schema maps,
// those of embedded structs included, that gorm's permissions let a create write.
//
// A field gorm will not create is left out: gorm:"->" (read-only, such as a rowversion or a computed
// column the server refuses to be written), "<-:false", "<-:update" and "-:all". A zero primary key
// is left to the server when the schema calls it auto-increment: an autoIncrement tag, or the single
// integer key gorm makes one by default, whatever other tag it has.
//
// The columns and values are the schema's. They used to be collected by walking the struct and
// looking each field up by its Go name: a field's serializer was not asked, so a []string tagged
// serializer:json reached the driver as it was; an embedded pointer panicked; and of two embedded
// structs with a field of the same name, each prefixed, one was written.
func insertedColumns(ctx context.Context, s *schema.Schema, v reflect.Value) (columns []string, values []interface{}) {
	for _, field := range s.Fields {
		if !isMappedField(s, field) || !field.Creatable {
			continue
		}
		value, zero := field.ValueOf(ctx, v)
		if field.PrimaryKey && field.AutoIncrement && zero {
			continue
		}
		columns = append(columns, field.DBName)
		values = append(values, value)
	}
	return columns, values
}

// updatedColumns returns the SET list for an UPDATE of v: every column the schema maps that gorm's
// permissions let an update write, narrowed by meta.DirtyColumns, and never a primary key column.
//
// A field gorm will not update is left out: gorm:"->", "<-:false", "<-:create" and "-:all". A
// create-only column, such as who created a row, is written once and never again. Every key column
// is left out, since it identifies the row: the WHERE carries it (see pkPredicate). A DirtyColumns
// set that names one is refused before this is reached (see refuseKeyChange).
func updatedColumns(ctx context.Context, s *schema.Schema, v reflect.Value, meta *EntityMeta) map[string]interface{} {
	columns := make(map[string]interface{})
	for _, field := range s.Fields {
		if !isMappedField(s, field) || !field.Updatable || field.PrimaryKey || !meta.isDirtyColumn(field.DBName) {
			continue
		}
		columns[field.DBName], _ = field.ValueOf(ctx, v)
	}
	return columns
}

func isNilValue(v interface{}) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return rv.IsNil()
	default:
		return false
	}
}
