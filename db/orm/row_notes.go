package orm

import (
	dbCore "github.com/osbits/gorgany/v2/db/sql/core"
	"gorm.io/gorm/schema"
)

// standing is what is known about the row of an entity that a relation holds.
type standing int

const (
	// ofNoRow is an entity that was not read, or that was given another key since: a copy that is to
	// become a row of its own, or that names another one.
	ofNoRow standing = iota
	// ofAnotherSource is one that was read from another datasource: a replica of this one, where its
	// row is, or a database it is copied from, where it may not be.
	ofAnotherSource
	// ofARow is one whose row was read or written here.
	ofARow
)

func standingOf(db dbCore.ISession, entity EntityWithMeta, s *schema.Schema) standing {
	meta := metaOf(entity)
	switch {
	case !meta.IsLoaded || !meta.snapshot.sameKey(s, structOf(entity)):
		return ofNoRow
	case !meta.seen.sameSource(db):
		return ofAnotherSource
	}
	return ofARow
}

// needsWrite reports whether a cascade writes the row of an entity: not when it is known to hold
// what the row does, because it was read or saved and has not changed since. An entity that was only
// looked at used to be written back whole, over whatever another session had stored in the meantime.
func needsWrite(db dbCore.ISession, entity EntityWithMeta, s *schema.Schema) bool {
	meta := metaOf(entity)
	return standingOf(db, entity, s) != ofARow || len(meta.DirtyColumns) > 0 || len(meta.UpdateGuard) > 0 ||
		!meta.seen.holdsFor(db) || !meta.snapshot.unchanged(s, structOf(entity))
}

// noteRow records that the row of entity holds what entity does now, in columns, or in all of them
// for nil.
func noteRow(db dbCore.ISession, entity EntityWithMeta, s *schema.Schema, columns []string) {
	meta := metaOf(entity)
	switch {
	case columns == nil:
		meta.snapshot = takeSnapshot(s, structOf(entity))
	case meta.seen.holdsFor(db):
		meta.snapshot.renew(s, structOf(entity), columns)
	default:
		meta.snapshot = nil // what the others hold is not known
	}
	meta.seen = noteFor(db)
}

// noteRead is noteRow for the entities a query returned. Without a schema there is nothing to note.
func (o *ORM[T]) noteRead(s *schema.Schema, entities ...T) {
	for _, entity := range entities {
		if isNilValue(entity) || !metaOf(entity).IsLoaded {
			continue
		}
		if s == nil {
			var err error
			if s, err = keySchema(entity); err != nil {
				return
			}
		}
		noteRow(o.db, entity, s, nil)
	}
}
