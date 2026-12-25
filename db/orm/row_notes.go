package orm

import (
	"maps"
	"reflect"

	dbCore "github.com/osbits/gorgany/v2/db/sql/core"
	"gorm.io/gorm/schema"
)

// standing is what is known about the row of an entity that a relation holds.
type standing int

const (
	// ofNoRow is an entity that was not read, or that was given another key since: a copy that is to
	// become a row of its own, or that names another one.
	ofNoRow standing = iota
	// ofAnUncertainRow is one whose row may not be here: it was read from another datasource, a
	// replica of this one or a database it is copied from, or in a transaction that was rolled back.
	ofAnUncertainRow
	// ofARow is one whose row was read, written or found here.
	ofARow
)

func standingOf(db dbCore.ISession, entity EntityWithMeta, s *schema.Schema) standing {
	meta := metaOf(entity)
	switch {
	case !meta.IsLoaded || !meta.snapshot.sameKey(s, structOf(entity)):
		return ofNoRow
	case !meta.seen.holdsFor(db):
		return ofAnUncertainRow
	}
	return ofARow
}

// hasNews reports whether an entity whose row is there holds something the row does not: it was
// changed since it was read or saved, or it was saved where that may not have lasted. An entity that
// was only looked at used to be written back whole, over whatever another session had stored in the
// meantime.
func hasNews(db dbCore.ISession, entity EntityWithMeta, s *schema.Schema) bool {
	meta := metaOf(entity)
	switch {
	case len(meta.DirtyColumns) > 0 || len(meta.UpdateGuard) > 0:
		return true
	case meta.behind:
		return len(meta.snapshot.changed(s, structOf(entity))) > 0
	}
	return meta.seen.wrote && !meta.seen.holdsFor(db) || !meta.snapshot.unchanged(s, structOf(entity))
}

// needsWrite reports whether a cascade writes the row of an entity, or may have to.
func needsWrite(db dbCore.ISession, entity EntityWithMeta, s *schema.Schema) bool {
	return standingOf(db, entity, s) != ofARow || hasNews(db, entity, s)
}

// noteRead records that the row of entity, which db just read, holds what entity does.
func noteRead(db dbCore.ISession, entity EntityWithMeta, s *schema.Schema) {
	meta := metaOf(entity)
	before := meta.seen
	meta.snapshot, meta.behind, meta.linked, meta.seen = takeSnapshot(s, structOf(entity)), false, false, noteFor(db)
	// Reading what a transaction wrote does not make it last.
	meta.seen.wrote = before.wrote && ofUnknownEnd(db) && identical(before.transaction, transactionOf(db))
}

// noteRead is the function of that name for the entities a query returned. Without a schema there is
// nothing to note.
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
		noteRead(o.db, entity, s)
	}
}

// noteWritten records that the row of entity holds what entity does now, in columns, or in all of
// them for nil.
func (o *ORM[T]) noteWritten(entity EntityWithMeta, s *schema.Schema, columns []string) {
	o.keepNotes(entity)
	meta := metaOf(entity)
	meta.IsLoaded, meta.IsDirty = true, false
	switch v := structOf(entity); {
	case columns == nil:
		meta.snapshot, meta.behind, meta.linked = takeSnapshot(s, v), false, false
	case meta.behind && ofUnknownEnd(o.db):
		// The columns stay changed, and are written again by the next Save.
	case meta.behind || meta.seen.holdsFor(o.db):
		meta.snapshot = meta.snapshot.renewed(s, v, columns)
	case meta.seen.wrote:
		meta.snapshot = nil // what the other columns hold is not known
	default:
		meta.snapshot, meta.behind = meta.snapshot.renewed(s, v, columns), true
	}
	meta.seen = noteFor(o.db)
	meta.seen.wrote = true
}

// noteLinked records that the row entity names is there. What it holds is not known, so the columns
// of entity are never written to it, save for those that are changed from now on.
func (o *ORM[T]) noteLinked(entity EntityWithMeta, s *schema.Schema) {
	o.keepNotes(entity)
	if metaOf(entity).IsLoaded {
		o.ofAnotherRow(entity)
	}
	o.markLoaded(entity, s)
	meta := metaOf(entity)
	meta.snapshot, meta.behind, meta.linked, meta.seen = takeSnapshot(s, structOf(entity)), true, true, noteFor(o.db)
}

// markLoaded sets on the meta of entity what says that it has a row.
func (o *ORM[T]) markLoaded(entity EntityWithMeta, s *schema.Schema) {
	meta := metaOf(entity)
	meta.TableName = s.Table
	if len(s.PrimaryFieldDBNames) > 0 {
		meta.PrimaryKey = s.PrimaryFieldDBNames[0]
	}
	meta.IsLoaded = true
	meta.IsDirty = false
	meta.DataSource = o.db.DataSource()
}

// ofAnotherRow gives entity a meta of its own for the row it is to be. A copy of a struct shares the
// meta of the original, which goes on describing that.
func (o *ORM[T]) ofAnotherRow(entity EntityWithMeta) *EntityMeta {
	o.keepNotes(entity)
	meta := metaOf(entity).clone()
	meta.IsLoaded, meta.behind, meta.linked = false, false, false
	meta.snapshot, meta.seen = nil, noted{}
	entity.SetMeta(meta)
	return metaOf(entity) // which is a copy where the entity holds it by value
}

// ownMeta returns the meta of an entity whose row is about to be written, and gives it one of its own
// if it has another key than it was read with.
func (o *ORM[T]) ownMeta(entity EntityWithMeta, s *schema.Schema) *EntityMeta {
	meta := metaOf(entity)
	if meta.IsLoaded && !meta.snapshot.sameKey(s, structOf(entity)) {
		meta = o.ofAnotherRow(entity)
		meta.IsLoaded = true
	}
	return meta
}

// keepNotes has a rollback put back what is noted about entity now. It comes before every change of
// these notes that follows from a write.
func (o *ORM[T]) keepNotes(entity EntityWithMeta) {
	meta := metaOf(entity)
	loaded, dirty, behind, linked, seen := meta.IsLoaded, meta.IsDirty, meta.behind, meta.linked, meta.seen
	snapshot, parents := meta.snapshot, meta.parents // neither is changed in place
	o.onRollback(func() {
		meta := metaOf(entity)
		meta.IsLoaded, meta.IsDirty, meta.behind, meta.linked, meta.seen = loaded, dirty, behind, linked, seen
		meta.snapshot, meta.parents = snapshot, parents
	})
}

// setField sets a column of the struct v to a value the caller did not choose, and has a rollback take
// it back, unless it was changed again until then.
//
// gorm writes through a pointer that is there. It may be shared, with the key it was taken from say,
// so the field gets a new one.
func (o *ORM[T]) setField(field *schema.Field, v reflect.Value, value any) error {
	var before reflect.Value
	at, ok := fieldAt(v, field)
	if ok {
		before = copyOf(at)
		if at.Kind() == reflect.Pointer && at.CanSet() {
			at.SetZero()
		}
	}
	if err := field.Set(o.context(), v, value); err != nil {
		if ok && at.CanSet() {
			at.Set(before)
		}
		return err
	}
	if at, ok = fieldAt(v, field); openTransactionOf(o.db) == nil || !ok || !at.CanSet() {
		return nil
	}
	after := copyOf(at)
	pointee := reflect.Value{}
	if at.Kind() == reflect.Pointer && !at.IsNil() {
		pointee = copyOf(at.Elem())
	}
	o.onRollback(func() {
		switch {
		case !reflect.DeepEqual(at.Interface(), after.Interface()):
		case pointee.IsValid() && !reflect.DeepEqual(at.Elem().Interface(), pointee.Interface()):
		case before.IsValid():
			at.Set(before)
		default:
			at.SetZero()
		}
	})
	return nil
}

func copyOf(v reflect.Value) reflect.Value {
	copied := reflect.New(v.Type()).Elem()
	copied.Set(v)
	return copied
}

// noteParent is rememberParent for a parent whose key a Save gave to owner.
func (o *ORM[T]) noteParent(owner EntityWithMeta, rel *schema.Relationship) {
	o.keepNotes(owner)
	rememberParent(o.context(), owner, rel)
}

// rememberParentIn returns parents with one more, and leaves the map as it is.
func rememberParentIn(parents map[string]heldParent, name string, held heldParent) map[string]heldParent {
	parents = maps.Clone(parents)
	if parents == nil {
		parents = map[string]heldParent{}
	}
	parents[name] = held
	return parents
}
