package orm

import (
	dbCore "github.com/osbits/gorgany/v2/db/sql/core"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

// Unscoped returns an ORM that treats the rows of a soft-deleting model like any others: it reads
// and updates the deleted ones too, and Delete removes the row. The receiver is unchanged.
//
// A model soft-deletes when it has a gorm.DeletedAt field, as one that embeds gorm.Model does.
// To restore a row, clear the field and save it: orm.Unscoped().Save(entity).
func (o *ORM[T]) Unscoped() *ORM[T] {
	clone := *o
	clone.unscoped = true
	return &clone
}

// softDelete is how a model marks its deleted rows.
type softDelete struct {
	field *schema.Field
	// alive is what the column holds in a row that is not deleted: nil for NULL, or what the
	// field's zeroValue tag says.
	alive any
}

// softDeleteOf returns how the model of s soft-deletes, or nil when it does not, or when this ORM
// is Unscoped.
func (o *ORM[T]) softDeleteOf(s *schema.Schema) *softDelete {
	if o.unscoped || s == nil {
		return nil
	}
	for _, clause := range s.QueryClauses {
		if marked, ok := clause.(gorm.SoftDeleteQueryClause); ok && marked.Field != nil && marked.Field.DBName != "" {
			soft := &softDelete{field: marked.Field}
			if marked.ZeroValue.Valid {
				soft.alive = marked.ZeroValue.String
			}
			return soft
		}
	}
	return nil
}

// aliveOnly returns the condition that leaves out the deleted rows of the model of s, or nothing.
// table qualifies the column and is needed only where another table is joined.
func (o *ORM[T]) aliveOnly(s *schema.Schema, table string) []dbCore.Condition {
	soft := o.softDeleteOf(s)
	if soft == nil {
		return nil
	}
	return []dbCore.Condition{columnEquals(table, soft.field.DBName, soft.alive)}
}

// columnEquals returns column = value, or column IS NULL for a nil value. With a table the column
// is qualified, as identifiers of a RawCondition, since a name that is not a simple identifier,
// such as 2024tags, would be bound as a value anywhere else.
func columnEquals(table, column string, value any) dbCore.Condition {
	switch {
	case table == "" && value == nil:
		return &dbCore.IsNullCondition{Field: column}
	case table == "":
		return &dbCore.BinaryCondition{Left: column, Operator: "=", Right: value}
	case value == nil:
		return &dbCore.RawCondition{SQL: "?.? IS NULL", Args: []any{table, column}}
	}
	return &dbCore.RawCondition{SQL: "?.? = ?", Args: []any{table, column, value}}
}
