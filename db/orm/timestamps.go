package orm

import (
	"context"
	"fmt"
	"reflect"
	"time"

	"gorm.io/gorm/schema"
)

// clock is the time the ORM stamps on a row. It is a variable so a test can hold it still.
var clock = time.Now

// stampCreateTimes sets the entity's zero auto-time fields to now before its INSERT is built:
// those gorm marks autoCreateTime or autoUpdateTime, by tag or by the names CreatedAt and
// UpdatedAt.
//
// The ORM builds its own INSERT, so gorm's create callback, which is what fills these fields
// in an application that uses gorm directly, never runs. Until v2.7.0 nothing took its place:
// a model that declared its timestamps the gorm way stored the Go zero time in both columns,
// 0001-01-01, with no error and no warning.
//
// The rules are gorm's. A value the caller set, or a BeforeCreate hook set, is kept, which is
// why this runs after the hooks. A field gorm will not create (gorm:"->", "<-:update") is left
// alone, since the INSERT leaves its column out and the server fills it. An integer field
// takes unix seconds, or milliseconds or nanoseconds when the tag asks (autoCreateTime:milli),
// through gorm's own setter. A tag that says autoCreateTime:false opts a field out.
//
// v is the entity's struct value. The fields are set on the entity itself, so it holds what
// the row holds; an entity that cannot be written to, because it was passed by value, is left
// as it is.
func stampCreateTimes(ctx context.Context, s *schema.Schema, v reflect.Value) error {
	if s == nil || !v.CanAddr() {
		return nil
	}

	var now time.Time
	for _, field := range s.Fields {
		if field.AutoCreateTime == 0 && field.AutoUpdateTime == 0 {
			continue
		}
		if !field.Creatable || !isMappedField(s, field) {
			continue
		}
		if _, zero := field.ValueOf(ctx, v); !zero {
			continue
		}
		if now.IsZero() {
			now = clock()
		}
		if err := field.Set(ctx, v, now); err != nil {
			return fmt.Errorf("orm: cannot set the create time of %s.%s: %w", s.Table, field.DBName, err)
		}
	}
	return nil
}

// stampUpdateTimes sets the entity's autoUpdateTime fields to now and puts their columns in
// the UPDATE's SET list.
//
// It is gorm's rule for an update from a struct: the time moves on every update, whatever the
// field held, and it moves when EntityMeta.DirtyColumns narrows the statement to other columns
// too, because a row whose other columns changed has been updated. An autoCreateTime field is
// never touched here. A field gorm will not update (gorm:"->", "<-:create"), and a key column,
// is left alone.
//
// The caller runs it only when the statement has something else to write. An update that
// writes nothing is not sent, and it does not move the time either.
func stampUpdateTimes(ctx context.Context, s *schema.Schema, v reflect.Value, updateFields map[string]interface{}) error {
	if s == nil || !v.CanAddr() {
		return nil
	}

	var now time.Time
	for _, field := range s.Fields {
		if field.AutoUpdateTime == 0 {
			continue
		}
		if !field.Updatable || field.PrimaryKey || !isMappedField(s, field) {
			continue
		}
		if now.IsZero() {
			now = clock()
		}
		if err := field.Set(ctx, v, now); err != nil {
			return fmt.Errorf("orm: cannot set the update time of %s.%s: %w", s.Table, field.DBName, err)
		}
		value, _ := field.ValueOf(ctx, v)
		updateFields[field.DBName] = value
	}
	return nil
}

// isMappedField reports whether field is the one the schema maps to its column. A field gorm
// ignores has no column, and of two fields with the same column, such as one in an embedded
// struct and the one that overrides it, only the schema's choice is written.
func isMappedField(s *schema.Schema, field *schema.Field) bool {
	return field.DBName != "" && s.FieldsByDBName[field.DBName] == field
}
