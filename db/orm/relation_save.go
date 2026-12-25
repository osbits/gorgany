package orm

import (
	"context"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"sort"
	"sync"

	dbCore "github.com/osbits/gorgany/v2/db/sql/core"
	"gorm.io/gorm/schema"
)

// cascade is what one Save and the Saves it leads to share. An entity they reach twice, as a child
// that points back at its parent makes them do, is written once.
type cascade struct {
	schemas *sync.Map
	checked map[visitedEntity]bool
	visits  map[visitedEntity]*visit
	// later holds the links to an entity that had no row yet when they were needed. They are stored
	// once every entity the Save began with has one, and may lead to more of both.
	later []func() error
}

// visit is how far a cascade has come with one entity.
type visit struct {
	begun   bool     // it is being saved, or was
	exists  bool     // its row is there, so another row can refer to it
	created bool     // the cascade inserted it
	copied  bool     // it was read from another datasource, and is inserted here
	written bool     // its statement was sent, so what is set on it now is not stored by it
	partial bool     // only its changed columns are written
	linked  []string // foreign key columns the cascade set and has not stored
	// moved are the foreign key columns that do not hold what was read, for an entity of another
	// datasource that is given to another owner.
	moved []*schema.Field
}

// visitedEntity identifies an entity. The type is part of it because a struct and its first field
// share an address.
type visitedEntity struct {
	entityType reflect.Type
	address    uintptr
}

func identityOf(entity any) visitedEntity {
	v := reflect.ValueOf(entity)
	if v.Kind() != reflect.Pointer {
		return visitedEntity{}
	}
	return visitedEntity{v.Type(), v.Pointer()}
}

// visit returns what the cascade knows about entity.
func (c *cascade) visit(entity any) *visit {
	key := identityOf(entity)
	if key.entityType == nil {
		return &visit{} // passed by value: nothing can point back at it
	}
	if c.visits[key] == nil {
		c.visits[key] = &visit{}
	}
	return c.visits[key]
}

// hasBegun reports whether entity is being saved, or was.
func (c *cascade) hasBegun(entity any) bool {
	seen := c.visits[identityOf(entity)]
	return seen != nil && seen.begun
}

func (c *cascade) schemaOf(entity any) (*schema.Schema, error) {
	return parseSchema(entity, c.schemas)
}

// cascading runs save with the state it shares with the Saves it leads to, and then stores the
// links that had to wait for it.
func (o *ORM[T]) cascading(save func(o *ORM[T]) error) error {
	if o.saving != nil {
		return save(o)
	}
	root := *o
	root.saving = &cascade{schemas: &sync.Map{}, checked: map[visitedEntity]bool{}, visits: map[visitedEntity]*visit{}}
	if err := save(&root); err != nil {
		return err
	}
	for i := 0; i < len(root.saving.later); i++ {
		if err := root.saving.later[i](); err != nil {
			return fmt.Errorf("failed to auto-save relations: %w", err)
		}
	}
	return nil
}

// forRelated returns an ORM for the entities o reaches through a relation, whatever their type.
func (o *ORM[T]) forRelated() *ORM[EntityWithMeta] {
	return &ORM[EntityWithMeta]{db: o.db, ctx: o.ctx, unscoped: o.unscoped, saving: o.saving}
}

// SaveRelations saves what entity holds in its relations and the links between them, as Save does
// around the entity's own row.
//
// What an entity belongs to is saved first, and its key goes into the entity's foreign key. Has-one
// and has-many entities take the entity's key and are saved. A many-to-many join table gains the
// rows of what the relation gained since it was loaded and loses those of what it lost; for a
// relation that was not loaded, the slice the caller set is the whole relation, and a nil one is
// left alone. A related entity that was read or saved, and has not changed since, is not written. One
// that was given another key since it was read is a new one. One that has a key and was never read,
// &Role{ID: 10}, is linked if role 10 is there, and only what is changed on it afterwards is written.
//
// It refuses, before writing anything, what checkCascade refuses. It is not a transaction: call it,
// and Save, inside Transaction where a failure half way must leave nothing behind.
func (o *ORM[T]) SaveRelations(entity T) error {
	if isNilValue(entity) {
		return nil
	}
	return o.cascading(func(o *ORM[T]) error {
		s, err := o.saving.schemaOf(entity)
		if err != nil {
			return err
		}
		if err := o.checkCascade(entity, s, structOf(entity)); err != nil {
			return err
		}
		return o.saveRelationsOf(entity, s)
	})
}

// saveRelationsOf saves the relations of an entity whose own row is not written, so a foreign key
// it takes is stored by a statement of its own.
func (o *ORM[T]) saveRelationsOf(entity EntityWithMeta, s *schema.Schema) error {
	seen := o.saving.visit(entity)
	_, keyless := pkPredicate(o.context(), s, structOf(entity))
	seen.begun, seen.exists = true, o.ownMeta(entity, s).IsLoaded || keyless == nil
	if err := o.saveParents(entity, s); err != nil {
		return err
	}
	seen.written = true
	if err := o.storeLinks(entity, s); err != nil {
		return err
	}
	return o.saveChildren(entity, s)
}

// saveParents saves what entity belongs to and takes its keys. It runs before the entity's own row
// is written, since that row stores them: it used to run afterwards, so the key was set on the
// entity and never stored.
func (o *ORM[T]) saveParents(entity EntityWithMeta, s *schema.Schema) error {
	v := structOf(entity)
	for _, rel := range sortedRelations(s) {
		if rel.Type != schema.BelongsTo {
			continue
		}
		for _, held := range heldBy(o.context(), v, rel) {
			parent, ok := held.Interface().(EntityWithMeta)
			if !ok {
				continue
			}
			exists, err := o.saveRelated(parent, true)
			if err != nil {
				return err
			}
			if repointed(o.context(), entity, rel) {
				continue
			}
			take := func() error {
				if err := o.link(entity, s, rel, held.Elem()); err != nil {
					return err
				}
				o.noteParent(entity, rel)
				return nil
			}
			if exists {
				if err := take(); err != nil {
					return err
				}
				continue
			}
			// The parent is being saved further up and waits for this entity.
			o.saving.later = append(o.saving.later, func() error {
				if !o.saving.visit(parent).exists {
					return noRowError(rel)
				}
				if err := take(); err != nil {
					return err
				}
				return o.storeLinks(entity, s)
			})
		}
	}
	return nil
}

// saveChildren saves the has-one, has-many and many-to-many relations of entity, whose row is there
// by now.
func (o *ORM[T]) saveChildren(entity EntityWithMeta, s *schema.Schema) error {
	v := structOf(entity)
	for _, rel := range sortedRelations(s) {
		switch rel.Type {
		case schema.HasOne, schema.HasMany:
			for _, held := range heldBy(o.context(), v, rel) {
				child, ok := held.Interface().(EntityWithMeta)
				if !ok {
					continue
				}
				childSchema, err := o.saving.schemaOf(child)
				if err != nil {
					return err
				}
				seen, foreign := o.saving.visit(child), !metaOf(child).seen.sameSource(o.db)
				if o.goesWithANewOwner(child, childSchema, rel, entity) {
					o.ofAnotherRow(child)
					seen.copied = foreign
					foreign = false
				}
				if err := o.link(child, childSchema, rel, v); err != nil {
					return err
				}
				if foreign && !seen.begun && standingOf(o.db, child, childSchema) != ofNoRow {
					seen.moved = changedKey(rel, child, childSchema)
				}
				if _, err := o.saveRelated(child, false); err != nil {
					return err
				}
			}
		case schema.Many2Many:
			if err := o.saveJoined(entity, v, rel, false); err != nil {
				return err
			}
		}
	}
	return nil
}

func noRowError(rel *schema.Relationship) error {
	return fmt.Errorf("orm: cannot save relation %q: it refers to an entity that is not stored; save that first", rel.Name)
}

// goesWithANewOwner reports whether child, of an owner that was just inserted, is to be inserted too
// although it was read. Its key names the owner, as that of a line of an order does. Or both are
// copied from another database, and here a row with the key of child may be another one.
func (o *ORM[T]) goesWithANewOwner(child EntityWithMeta, s *schema.Schema, rel *schema.Relationship, owner EntityWithMeta) bool {
	seen := o.saving.visit(owner)
	if !seen.created || o.saving.visit(child).begun || standingOf(o.db, child, s) == ofNoRow {
		return false
	}
	if movedKey(o.context(), rel, structOf(child), structOf(owner)) != nil {
		return true
	}
	return !metaOf(child).seen.sameSource(o.db) &&
		(seen.copied || len(unlinked(o.context(), rel, structOf(child), structOf(owner))) == 0)
}

// changedKey returns the foreign key columns of child for rel that hold something else than was read.
func changedKey(rel *schema.Relationship, child EntityWithMeta, s *schema.Schema) []*schema.Field {
	changed := metaOf(child).snapshot.changed(s, structOf(child))
	var fields []*schema.Field
	for _, ref := range rel.References {
		if ref.ForeignKey != nil && slices.Contains(changed, ref.ForeignKey.DBName) {
			fields = append(fields, ref.ForeignKey)
		}
	}
	return fields
}

// movedKey returns the column of child's primary key that a link to parent would change, or nil.
func movedKey(ctx context.Context, rel *schema.Relationship, child, parent reflect.Value) *schema.Field {
	for _, key := range unlinked(ctx, rel, child, parent) {
		if key.field.PrimaryKey {
			return key.field
		}
	}
	return nil
}

// saveRelated saves an entity that a relation holds and reports whether its row is there, which it
// is not while the entity is being saved further up.
//
// With reuse, an entity that has a key and was not loaded is looked up first. A row that is there is
// linked and left as it is, so &Role{ID: 10} refers to role 10. An entity whose row may not be here
// is looked up in any case.
func (o *ORM[T]) saveRelated(related EntityWithMeta, reuse bool) (exists bool, err error) {
	s, err := o.saving.schemaOf(related)
	if err != nil {
		return false, err
	}
	r := o.forRelated()
	seen := o.saving.visit(related)
	if seen.begun {
		if seen.written && seen.exists {
			return true, r.storeLinks(related, s)
		}
		return seen.exists, nil
	}

	known := standingOf(o.db, related, s)
	if known != ofNoRow {
		if err := readWithKey(o.context(), related, s); err != nil {
			return false, err
		}
	}
	stored := known == ofARow || known == ofAnUncertainRow && len(s.PrimaryFields) == 0
	if !stored && (known == ofAnUncertainRow || reuse) {
		if stored, err = r.isStored(related, s); err != nil {
			return false, err
		}
	}
	if stored && len(seen.moved) > 0 {
		same, err := r.holdsWhatWasRead(related, s, seen.moved)
		if err != nil {
			return false, err
		}
		if !same {
			return false, fmt.Errorf("orm: cannot give an entity of %s to another owner: it was read from another "+
				"datasource, and the row with its key here belongs to a different one", tableNameOf(related))
		}
	}
	switch {
	case !stored:
		return true, r.createEntity(related, false)
	case known == ofNoRow:
		r.noteLinked(related, s)
		seen.begun, seen.exists, seen.written = true, true, true
		return true, nil
	case hasNews(o.db, related, s):
		meta := metaOf(related)
		seen.partial = meta.behind || known == ofAnUncertainRow && !meta.seen.wrote
		return true, r.updateEntity(related, false, false)
	case metaOf(related).linked:
		seen.begun, seen.exists, seen.written = true, true, true
		return true, r.storeLinks(related, s)
	}
	return true, r.saveRelationsOf(related, s)
}

// readWithKey refuses to relate to an entity that a query returned without its key: the zero it holds
// instead would be stored. One part of a composite key may be zero.
func readWithKey(ctx context.Context, entity EntityWithMeta, s *schema.Schema) error {
	for _, field := range s.PrimaryFields {
		if !isZeroKey(ctx, field, structOf(entity)) {
			return nil
		}
	}
	return keylessError(ctx, entity, s) // nil for a table without a key
}

func keylessError(ctx context.Context, entity EntityWithMeta, s *schema.Schema) error {
	if len(s.PrimaryFields) == 0 {
		return nil
	}
	if _, err := pkPredicate(ctx, s, structOf(entity)); err != nil {
		return fmt.Errorf("orm: cannot relate to an entity that was read without its key: %w", err)
	}
	return nil
}

func isZeroKey(ctx context.Context, field *schema.Field, v reflect.Value) bool {
	values, null := keyValues(ctx, v, []*schema.Field{field})
	return null || values[0] == nil || reflect.ValueOf(values[0]).IsZero()
}

// rowKey returns the conditions for the row that entity's key names, or nil if it has none. One part of
// a composite key may be zero, unless the server chooses it.
func rowKey(ctx context.Context, entity EntityWithMeta, s *schema.Schema) []dbCore.Condition {
	if readWithKey(ctx, entity, s) != nil {
		return nil
	}
	var key []dbCore.Condition
	for _, field := range s.PrimaryFields {
		values, null := keyValues(ctx, structOf(entity), []*schema.Field{field})
		if null || (field.AutoIncrement || field.HasDefaultValue) && isZeroKey(ctx, field, structOf(entity)) {
			return nil
		}
		key = append(key, &dbCore.BinaryCondition{Left: field.DBName, Operator: "=", Right: values[0]})
	}
	return key
}

// isStored reports whether the row entity's key names is there.
func (o *ORM[T]) isStored(entity EntityWithMeta, s *schema.Schema) (bool, error) {
	key := rowKey(o.context(), entity, s)
	if key == nil {
		return false, nil
	}
	table := tableNameOf(entity)
	sql, args, err := whereAll(o.newBuilder().Select("COUNT(*)").From(table), key).ToSQL()
	if err != nil {
		return false, fmt.Errorf("failed to render existence check for %s: %w", table, err)
	}
	count, err := o.db.Executor().CountRaw(o.context(), sql, args...)
	if err != nil {
		return false, fmt.Errorf("failed to check existing related entity in %s: %w", table, err)
	}
	return count > 0, nil
}

// holdsWhatWasRead reports whether fields of the row that entity's key names hold here what they did
// where entity was read.
func (o *ORM[T]) holdsWhatWasRead(entity EntityWithMeta, s *schema.Schema, fields []*schema.Field) (bool, error) {
	table := tableNameOf(entity)
	query := o.newBuilder().Select(fieldColumns(fields)...).From(table)
	sql, args, err := whereAll(query, rowKey(o.context(), entity, s)).Limit(1).ToSQL()
	if err != nil {
		return false, fmt.Errorf("failed to render the query for the owner of a row of %s: %w", table, err)
	}
	row := map[string]any{}
	if result := o.db.Executor().FindRaw(o.context(), &row, sql, args...); result.Error != nil {
		return false, fmt.Errorf("failed to read the owner of a row of %s: %w", table, result.Error)
	}
	here := reflect.New(s.ModelType).Elem()
	for _, field := range fields {
		value, ok := columnValue(row, field.DBName)
		if !ok {
			return false, nil
		}
		if err := field.Set(o.context(), here, value); err != nil {
			return false, fmt.Errorf("failed to read %s of %s: %w", field.DBName, table, err)
		}
	}
	changed := metaOf(entity).snapshot.changed(s, here)
	return !slices.ContainsFunc(fields, func(field *schema.Field) bool { return slices.Contains(changed, field.DBName) }), nil
}

// foreignKey is one foreign key column and the value a link gives it.
type foreignKey struct {
	field *schema.Field
	value any
}

// unlinked returns the foreign key columns of child that do not refer to parent yet, for a relation
// between the two seen from either side: every column of a composite key, and the type column of a
// polymorphic one.
func unlinked(ctx context.Context, rel *schema.Relationship, child, parent reflect.Value) []foreignKey {
	var keys []foreignKey
	for _, ref := range rel.References {
		if ref.ForeignKey == nil {
			continue
		}
		var value any = ref.PrimaryValue
		if ref.PrimaryKey != nil {
			values, _ := keyValues(ctx, parent, []*schema.Field{ref.PrimaryKey})
			value = values[0]
		}
		held, _ := keyValues(ctx, child, []*schema.Field{ref.ForeignKey})
		want, known := digest(value)
		if have, ok := digest(held[0]); !ok || !known || have != want {
			keys = append(keys, foreignKey{ref.ForeignKey, value})
		}
	}
	return keys
}

// link makes child, whose schema is s, refer to parent, and notes the columns it changed.
//
// A row that is there cannot take another parent through a column of its own key: the UPDATE would
// address the row the new key names.
func (o *ORM[T]) link(child EntityWithMeta, s *schema.Schema, rel *schema.Relationship, parent reflect.Value) error {
	v := structOf(child)
	seen := o.saving.visit(child)
	for _, key := range unlinked(o.context(), rel, v, parent) {
		if !v.CanAddr() {
			return fmt.Errorf("orm: cannot link relation %q: the %s was passed by value", rel.Name, s.Name)
		}
		if key.field.PrimaryKey && (seen.exists || standingOf(o.db, child, s) != ofNoRow) {
			return keyMoveError(rel, key.field)
		}
		if err := o.setField(key.field, v, key.value); err != nil {
			return fmt.Errorf("orm: cannot link relation %q: cannot set %s.%s: %w", rel.Name, s.Table, key.field.DBName, err)
		}
		seen.linked = append(seen.linked, key.field.DBName)
	}
	return nil
}

func keyMoveError(rel *schema.Relationship, field *schema.Field) error {
	return fmt.Errorf("orm: cannot link relation %q: it would change primary key column %q of a row of %s; "+
		"delete the row and create it again", rel.Name, field.DBName, field.Schema.Table)
}

// storeLinks writes the foreign keys a link set on an entity whose own statement does not carry
// them. An entity without a row keeps them for its INSERT.
func (o *ORM[T]) storeLinks(entity EntityWithMeta, s *schema.Schema) error {
	seen := o.saving.visit(entity)
	if len(seen.linked) == 0 || !seen.exists {
		return nil
	}
	v := structOf(entity)
	key, err := pkPredicate(o.context(), s, v)
	if err != nil {
		return err
	}
	columns := map[string]any{}
	for _, column := range seen.linked {
		columns[column], _ = s.FieldsByDBName[column].ValueOf(o.context(), v)
	}
	if err := o.stampUpdateTimes(s, v, columns); err != nil {
		return err
	}
	update := o.updateOf(entity, s, key, nil)
	loaded := metaOf(entity).IsLoaded // SaveRelations takes the caller's word for the row otherwise
	if err := update.send(columns, loaded && o.softDeleteOf(s) != nil); err != nil {
		return fmt.Errorf("failed to store %v of %s: %w", seen.linked, tableNameOf(entity), err)
	}
	if loaded {
		o.noteWritten(entity, s, update.columns)
	}
	seen.linked = nil
	return nil
}

// saveJoined saves a many-to-many relation: its entities, and the rows of its join table.
//
// For a relation that was loaded it writes the difference to what was loaded. It used to write every
// row again and delete all others, among them those another session had added since, those a preload
// condition had left out, and those of soft-deleted entities.
//
// waited says that this is the second time, once every entity has a row that will get one.
func (o *ORM[T]) saveJoined(entity EntityWithMeta, v reflect.Value, rel *schema.Relationship, waited bool) error {
	field, ok := fieldAt(v, rel.Field)
	if !ok || field.Kind() != reflect.Slice || rel.JoinTable == nil {
		return nil
	}
	loaded := metaOf(entity).GetRelationMeta(rel.Name)
	if field.IsNil() && loaded == nil {
		return nil // never loaded or set
	}
	ownerRef, relatedRef, err := joinReferences(rel.Name, rel)
	if err != nil || ownerRef == nil || relatedRef == nil {
		return err
	}
	joinTable, ownerColumn, relatedColumn := rel.JoinTable.Name, ownerRef.ForeignKey.DBName, relatedRef.ForeignKey.DBName

	held := heldBy(o.context(), v, rel)
	owner, err := o.joinKey(rel, ownerRef.PrimaryKey, v)
	if err != nil {
		if len(held) == 0 {
			return nil
		}
		return err
	}

	var saved []reflect.Value
	for _, item := range held {
		related, ok := item.Interface().(EntityWithMeta)
		if !ok {
			continue
		}
		exists, err := o.saveRelated(related, true)
		if err != nil {
			return err
		}
		if !exists && waited {
			return noRowError(rel)
		}
		if !exists {
			// It is being saved further up and waits for this entity.
			o.saving.later = append(o.saving.later, func() error { return o.saveJoined(entity, v, rel, true) })
			return nil
		}
		saved = append(saved, item.Elem())
	}

	kept := map[string]any{}
	var keptKeys []any
	linked := linkedRows(o.db, entity, rel, owner, o.saving.visit(entity).created)
	changed := false
	for _, item := range saved {
		key, err := o.joinKey(rel, relatedRef.PrimaryKey, item)
		if err != nil {
			return err
		}
		text, ok := digest(key)
		if !ok {
			return fmt.Errorf("orm: cannot save relation %q: cannot compare the key %v", rel.Name, key)
		}
		if _, again := kept[text]; again {
			continue
		}
		kept[text] = key
		keptKeys = append(keptKeys, key)
		if linked != nil {
			if _, have := linked.there[text]; have {
				continue
			}
		}

		row := o.newBuilder().
			Insert(joinTable).
			Columns(ownerColumn, relatedColumn).
			Values(owner, key).
			OnConflict(ownerColumn, relatedColumn).
			DoNothing()
		if res := o.db.Executor().Exec(o.context(), row); res.Error != nil {
			return fmt.Errorf("failed to upsert join table %s: %w", joinTable, res.Error)
		}
		changed = true
	}

	limit := dbCore.BindParameterLimit(o.dialect())
	var stale []dbCore.Condition
	lost := map[string]any{}
	switch {
	case linked != nil:
		var texts []string
		for text, key := range linked.known {
			if _, have := kept[text]; !have {
				texts, lost[text] = append(texts, text), key
			}
		}
		sort.Strings(texts)
		keys := make([]any, len(texts))
		for i, text := range texts {
			keys[i] = lost[text]
		}
		if len(keys) > 0 {
			for _, chunk := range chunkValues(keys, limit, 1) {
				stale = append(stale, &dbCore.InCondition{Field: relatedColumn, Values: chunk})
			}
		}
	case len(keptKeys) == 0:
		stale = []dbCore.Condition{nil} // all of the owner's rows
	case !fitsOneStatement(len(keptKeys), limit, 1):
		// It cannot be split: each DELETE would remove the rows the others keep. checkCascade
		// refuses it before anything is written.
		return tooManyKeptJoinRows(rel.Name, joinTable, len(keptKeys), limit)
	default:
		stale = []dbCore.Condition{&dbCore.InCondition{Field: relatedColumn, Values: keptKeys, Not: true}}
	}
	for _, rows := range stale {
		builder := o.newBuilder().Delete(joinTable).
			Where(&dbCore.BinaryCondition{Left: ownerColumn, Operator: "=", Right: owner})
		if rows != nil {
			builder = builder.Where(rows)
		}
		if res := o.db.Executor().Exec(o.context(), builder); res.Error != nil {
			return fmt.Errorf("failed to clean up join table %s: %w", joinTable, res.Error)
		}
		changed = true
	}
	if text, ok := digest(owner); ok && loaded != nil && (changed || linked == nil) {
		o.noteLinks(loaded, text, kept, lost)
	}
	return nil
}

// noteLinks records the join rows that a Save left for a relation, and those it deleted.
func (o *ORM[T]) noteLinks(relation *RelationMeta, owner string, kept, lost map[string]any) {
	before := relation.links
	o.onRollback(func() { relation.links = before })
	relation.links = joinRows{noted: noteFor(o.db), owner: owner, related: kept}
	relation.links.wrote = true
	if ofUnknownEnd(o.db) {
		removed := maps.Clone(lost)
		if before.owner == owner {
			for text, key := range before.removed {
				if _, have := kept[text]; !have {
					removed[text] = key
				}
			}
		}
		relation.links.removed = removed
	}
}

// linkState is what is known of the join rows of a relation: there are the related keys it has for
// certain, and known all that a Save is to delete where the relation does not hold them any more.
type linkState struct{ there, known map[string]any }

// linkedRows returns the join rows that entity, whose key in them is owner, is known to have for rel,
// or nil when that is not known: the relation was not loaded, or loaded for another key. The slice is
// the whole relation then. A row that is new has none.
//
// What was read in another datasource, or written in a transaction that may not have lasted, is
// stored again. Rows that were not in the relation, since another session added them or a preload
// condition left them out, are not touched for that.
func linkedRows(db dbCore.ISession, entity EntityWithMeta, rel *schema.Relationship, owner any, isNew bool) *linkState {
	loaded := metaOf(entity).GetRelationMeta(rel.Name)
	if loaded == nil {
		return nil
	}
	if isNew {
		return &linkState{}
	}
	links := loaded.links
	if text, ok := digest(owner); !ok || text != links.owner || links.related == nil {
		return nil
	}
	if links.holdsFor(db) {
		return &linkState{there: links.related, known: links.related}
	}
	known := maps.Clone(links.related)
	maps.Copy(known, links.removed)
	return &linkState{known: known}
}

// joinKey returns the value of field in v that a join row of rel stores.
func (o *ORM[T]) joinKey(rel *schema.Relationship, field *schema.Field, v reflect.Value) (any, error) {
	values, null := keyValues(o.context(), v, []*schema.Field{field})
	if null || reflect.ValueOf(values[0]).IsZero() {
		return nil, fmt.Errorf("orm: cannot save relation %q: %s.%s, which its join table %s refers to, is empty",
			rel.Name, field.Schema.Table, field.DBName, rel.JoinTable.Name)
	}
	return values[0], nil
}

// joinedKeys returns the keys of rows that rel's join table stores, by their digest, or nil when
// they cannot be told apart.
func joinedKeys(ctx context.Context, rel *schema.Relationship, rows []reflect.Value) map[string]any {
	_, related, err := joinReferences(rel.Name, rel)
	if err != nil || related == nil {
		return nil
	}
	linked := make(map[string]any, len(rows))
	for _, row := range rows {
		values, _ := keyValues(ctx, row.Elem(), []*schema.Field{related.PrimaryKey})
		text, ok := digest(values[0])
		if !ok {
			return nil
		}
		linked[text] = values[0]
	}
	return linked
}

// checkCascade walks what Save would write through entity's relations and returns the first
// refusal, before anything is written.
//
// The cascade writes as it goes, so a refusal found on the way would leave the rows written before
// it in place while the Save reports failure, and a retry would write them twice. The walk descends
// into every related entity and asks each one:
//   - on an external_schema datasource, whether it opts in with CascadingSaves, if any of its
//     relations would be written (see CascadingSaves);
//   - on any datasource, whether a link would change the key of a row that is there (see link), or
//     take the key of an entity that was read without it;
//   - on any datasource, whether the row of a related entity that is to be updated can be addressed
//     (see pkPredicate);
//   - on any datasource, whether a many-to-many relation that would be written is linked by a
//     composite key (see joinReferences), and whether it keeps more related rows than the one DELETE
//     of the others can bind under the dialect's limit.
//
// Relations are walked in name order, so the refusal names the same relation on every run. An entity
// is visited once in a cascade, except that the one being saved is always looked at, since its hooks
// may have added to it. The walk is conservative where the cascade decides at run time: an entity
// that the cascade would find already stored is checked all the same.
func (o *ORM[T]) checkCascade(entity EntityWithMeta, s *schema.Schema, v reflect.Value) error {
	state := o.saving
	if state == nil {
		state = &cascade{schemas: &sync.Map{}, checked: map[visitedEntity]bool{}}
	}
	check := cascadeCheck{ctx: o.context(), db: o.db, cascade: state, isStored: o.forRelated().isStored, saved: identityOf(entity)}
	if o.db != nil {
		check.external = dbCore.IsExternalSchema(o.db.DataSource())
		check.limit = dbCore.BindParameterLimit(o.dialect())
	}
	delete(state.checked, identityOf(entity))
	return check.walk(entity, s, reflect.Indirect(v), "")
}

// cascadeCheck is one checkCascade. limit is the dialect's bind-parameter limit, 0 for none.
type cascadeCheck struct {
	*cascade
	ctx      context.Context
	db       dbCore.ISession
	isStored func(EntityWithMeta, *schema.Schema) (bool, error)
	saved    visitedEntity // the entity the check is for
	external bool
	limit    int
}

// walk checks one entity. path is the relation path that reached it, ending in a dot, or "" for the
// entity Save was called on.
func (c cascadeCheck) walk(entity EntityWithMeta, s *schema.Schema, v reflect.Value, path string) error {
	if key := identityOf(entity); key.entityType != nil {
		if c.checked[key] {
			return nil
		}
		c.checked[key] = true
	}
	optedIn := false
	if opted, ok := any(entity).(CascadingSaves); ok {
		optedIn = opted.CascadeSaves()
	}

	for _, rel := range sortedRelations(s) {
		var related []EntityWithMeta
		var schemas []*schema.Schema
		for _, held := range heldBy(c.ctx, v, rel) {
			item, ok := held.Interface().(EntityWithMeta)
			if !ok {
				continue
			}
			itemSchema, err := c.schemaOf(item)
			if err != nil {
				return err
			}
			related, schemas = append(related, item), append(schemas, itemSchema)
		}
		relationPath := path + rel.Name
		if err := c.checkKeys(entity, s, rel, v, related, schemas); err != nil {
			return err
		}
		if c.writes(entity, rel, v, related, schemas) {
			if c.external && !optedIn {
				return &cascadeRefusedError{relation: relationPath}
			}
			if err := c.checkJoinRows(entity, rel, v, relationPath, len(related)); err != nil {
				return err
			}
		}
		for i, item := range related {
			if metaOf(item).linked && standingOf(c.db, item, schemas[i]) != ofNoRow {
				continue // its relations are not saved
			}
			if err := c.walk(item, schemas[i], structOf(item), relationPath+"."); err != nil {
				return err
			}
		}
	}
	return nil
}

// checkKeys refuses a link between entity and what it holds in rel that saveRelated or link would.
func (c cascadeCheck) checkKeys(entity EntityWithMeta, s *schema.Schema, rel *schema.Relationship, v reflect.Value,
	related []EntityWithMeta, schemas []*schema.Schema) error {
	stored := standingOf(c.db, entity, s) != ofNoRow
	for i, item := range related {
		known := standingOf(c.db, item, schemas[i]) != ofNoRow
		if known {
			if err := readWithKey(c.ctx, item, schemas[i]); err != nil {
				return err
			}
		}
		if err := c.checkKeyParts(entity, item, schemas[i], rel, stored); err != nil {
			return err
		}
		if err := c.checkAddress(entity, s, item, schemas[i], rel, stored); err != nil {
			return err
		}
		if !stored {
			continue // it takes any key
		}
		child, parent, refused := structOf(item), v, known
		if rel.Type == schema.BelongsTo {
			child, parent, refused = v, structOf(item), !repointed(c.ctx, entity, rel)
		}
		if rel.Type == schema.Many2Many || !refused {
			continue
		}
		if field := movedKey(c.ctx, rel, child, parent); field != nil {
			return keyMoveError(rel, field)
		}
	}
	return nil
}

// checkKeyParts is readWithKey for the parts of a composite key that are stored elsewhere: in a link
// to item, or in the new row it gets with a new owner. A zero may be what the row has there, or what a
// query did not read. If no row has it, it is the latter.
func (c cascadeCheck) checkKeyParts(entity, item EntityWithMeta, s *schema.Schema, rel *schema.Relationship, stored bool) error {
	known := standingOf(c.db, item, s)
	switch rel.Type {
	case schema.HasOne, schema.HasMany:
		if stored || known != ofARow {
			return nil // one from another database is copied, and may have a zero there
		}
	case schema.BelongsTo:
		if repointed(c.ctx, entity, rel) {
			return nil
		}
		fallthrough
	default:
		if known == ofNoRow || known == ofAnUncertainRow && metaOf(item).seen.sameSource(c.db) {
			return nil // it is looked up, and inserted if it is not there
		}
	}
	for _, field := range s.PrimaryFields {
		if len(s.PrimaryFields) == 1 || !isZeroKey(c.ctx, field, structOf(item)) {
			continue
		}
		if there, err := c.isStored(item, s); err != nil || there {
			return err
		}
		return keylessError(c.ctx, item, s)
	}
	return nil
}

// checkAddress refuses an item that holds something its row does not when no UPDATE can address that
// row. stored says whether the row of entity, which holds it, is there.
//
// The entity that is being saved, and one that was before it, are met again where something points back
// at them. Their rows are not written from here.
func (c cascadeCheck) checkAddress(entity EntityWithMeta, es *schema.Schema, item EntityWithMeta, s *schema.Schema,
	rel *schema.Relationship, stored bool) error {
	known, v, child := standingOf(c.db, item, s), structOf(entity), structOf(item)
	if known == ofNoRow || identityOf(item) == c.saved || c.hasBegun(item) {
		return nil
	}
	_, keyErr := pkPredicate(c.ctx, s, child)
	if keyErr == nil {
		return nil
	}
	owned := rel.Type == schema.HasOne || rel.Type == schema.HasMany
	if owned && !stored && (movedKey(c.ctx, rel, child, v) != nil || !metaOf(item).seen.sameSource(c.db)) {
		return nil // it is inserted with its new owner: see goesWithANewOwner
	}
	if !hasNews(c.db, item, s) && !c.takesAnotherParent(item, s, true) && !(owned && len(unlinked(c.ctx, rel, child, v)) > 0) {
		return nil
	}
	if known == ofAnUncertainRow && len(s.PrimaryFields) > 0 {
		if there, err := c.isStored(item, s); err != nil || !there {
			return err // it is inserted
		}
	}
	if !stored && identityOf(entity) != c.saved && !c.hasBegun(entity) {
		if there, err := c.isStored(entity, es); err != nil || there {
			return err // only its key was given, to link it, and what it holds is not saved
		}
	}
	return fmt.Errorf("orm: cannot save relation %q: %w", rel.Name, keyErr)
}

// writes reports whether the cascade would write a row through rel: one of a related entity, or one
// of the join table. A many-to-many slice that is set but empty, or that was loaded and then set to
// nil, is how a caller clears the relation, so it is a write.
func (c cascadeCheck) writes(entity EntityWithMeta, rel *schema.Relationship, v reflect.Value,
	related []EntityWithMeta, schemas []*schema.Schema) bool {
	for i, item := range related {
		if needsWrite(c.db, item, schemas[i]) || c.takesAnotherParent(item, schemas[i], false) {
			return true
		}
		if (rel.Type == schema.HasOne || rel.Type == schema.HasMany) && len(unlinked(c.ctx, rel, structOf(item), v)) > 0 {
			return true
		}
	}
	if rel.Type != schema.Many2Many {
		return false
	}
	field, ok := fieldAt(v, rel.Field)
	if !ok || field.Kind() != reflect.Slice {
		return false
	}
	if metaOf(entity).GetRelationMeta(rel.Name) == nil {
		return !field.IsNil()
	}
	linked := c.linkedRows(entity, rel, v)
	if linked == nil {
		return true
	}
	rows := make([]reflect.Value, len(related))
	for i, item := range related {
		rows[i] = reflect.ValueOf(item)
	}
	now := joinedKeys(c.ctx, rel, rows)
	if len(now) != len(linked.known) {
		return true
	}
	for text := range now {
		if _, have := linked.there[text]; !have {
			return true
		}
	}
	return false
}

// takesAnotherParent reports whether a foreign key of entity would change for what it belongs to,
// which writes its row though nothing in it was changed. A parent with a zero in its key may get
// another one when it is stored. If certain, only one that the database gives a key counts: a zero can
// be a key like any other, and the parent may have its row already.
func (c cascadeCheck) takesAnotherParent(entity EntityWithMeta, s *schema.Schema, certain bool) bool {
	if metaOf(entity).linked {
		return false
	}
	v := structOf(entity)
	for _, rel := range sortedRelations(s) {
		if rel.Type != schema.BelongsTo || repointed(c.ctx, entity, rel) {
			continue
		}
		for _, parent := range heldBy(c.ctx, v, rel) {
			if len(unlinked(c.ctx, rel, v, parent.Elem())) > 0 {
				return true
			}
			for _, ref := range rel.References {
				if ref.PrimaryKey == nil {
					continue
				}
				if _, zero := ref.PrimaryKey.ValueOf(c.ctx, parent.Elem()); !zero {
					continue
				}
				if !certain || c.getsKey(parent, ref.PrimaryKey) {
					return true
				}
			}
		}
	}
	return false
}

// getsKey reports whether the database gives parent, which has no row, a value for the column field.
func (c cascadeCheck) getsKey(parent reflect.Value, field *schema.Field) bool {
	if !field.AutoIncrement && (!field.HasDefaultValue || field.DefaultValueInterface != nil) {
		return false
	}
	entity, ok := parent.Interface().(EntityWithMeta)
	if !ok {
		return false
	}
	s, err := c.schemaOf(entity)
	return err == nil && standingOf(c.db, entity, s) == ofNoRow
}

func (c cascadeCheck) linkedRows(entity EntityWithMeta, rel *schema.Relationship, v reflect.Value) *linkState {
	ownerRef, _, err := joinReferences(rel.Name, rel)
	if err != nil || ownerRef == nil {
		return nil
	}
	owner, _ := keyValues(c.ctx, v, []*schema.Field{ownerRef.PrimaryKey})
	return linkedRows(c.db, entity, rel, owner[0], !metaOf(entity).IsLoaded)
}

// checkJoinRows refuses a many-to-many relation whose join rows Save cannot write.
func (c cascadeCheck) checkJoinRows(entity EntityWithMeta, rel *schema.Relationship, v reflect.Value, path string, kept int) error {
	if rel.Type != schema.Many2Many {
		return nil
	}
	if _, _, err := joinReferences(path, rel); err != nil {
		return err
	}
	if c.linkedRows(entity, rel, v) != nil {
		return nil // the rows it lost are deleted by name, in as many statements as it takes
	}
	if kept > 0 && !fitsOneStatement(kept, c.limit, 1) {
		joinTable := ""
		if rel.JoinTable != nil {
			joinTable = rel.JoinTable.Name
		}
		return tooManyKeptJoinRows(path, joinTable, kept, c.limit)
	}
	return nil
}

// heldParent is what a belongs-to relation held when it was loaded or saved.
type heldParent struct {
	entity     any // the pointer, or nil for an entity held by value, which moves with its owner
	key        string
	foreignKey string
}

func parentOf(ctx context.Context, owner EntityWithMeta, rel *schema.Relationship) heldParent {
	var foreign, primary []*schema.Field
	for _, ref := range rel.References {
		if ref.PrimaryKey != nil && ref.ForeignKey != nil {
			foreign, primary = append(foreign, ref.ForeignKey), append(primary, ref.PrimaryKey)
		}
	}
	v := structOf(owner)
	var held heldParent
	values, _ := keyValues(ctx, v, foreign)
	held.foreignKey, _ = digestAll(values)
	for _, parent := range heldBy(ctx, v, rel) {
		if rel.Field.FieldType.Kind() == reflect.Pointer {
			held.entity = parent.Interface()
		}
		values, _ := keyValues(ctx, parent.Elem(), primary)
		held.key, _ = digestAll(values)
	}
	return held
}

// rememberParent records what the belongs-to relation rel of owner holds, now that its foreign key
// and its entity agree.
func rememberParent(ctx context.Context, owner EntityWithMeta, rel *schema.Relationship) {
	if rel.Type != schema.BelongsTo {
		return
	}
	meta := metaOf(owner)
	meta.parents = rememberParentIn(meta.parents, rel.Name, parentOf(ctx, owner, rel))
}

// repointed reports whether the caller changed the foreign key of a belongs-to relation and left its
// entity as it was: order.CustomerID = 5 on an order loaded with customer 1. The key is what they
// meant then. An entity they set themselves is what counts otherwise.
func repointed(ctx context.Context, owner EntityWithMeta, rel *schema.Relationship) bool {
	known, ok := metaOf(owner).parents[rel.Name]
	if !ok {
		return false
	}
	now := parentOf(ctx, owner, rel)
	return now.entity == known.entity && now.key == known.key && now.foreignKey != known.foreignKey
}

// sortedRelations returns the relations of s in name order, so that they are saved, and refused, in
// the same order on every run. gorm also notes the has-one and has-many relations of other models
// in the schema they lead to; those are not fields of this model.
func sortedRelations(s *schema.Schema) []*schema.Relationship {
	relations := make([]*schema.Relationship, 0, len(s.Relationships.Relations))
	for _, rel := range s.Relationships.Relations {
		if rel != nil && rel.Schema == s && rel.Field != nil && rel.FieldSchema != nil {
			relations = append(relations, rel)
		}
	}
	sort.Slice(relations, func(i, j int) bool { return relations[i].Name < relations[j].Name })
	return relations
}

// fieldAt returns field of the struct v, or false when it is in an embedded struct whose pointer is
// nil. schema.Field.ReflectValueOf would allocate that struct.
func fieldAt(v reflect.Value, field *schema.Field) (reflect.Value, bool) {
	for _, index := range field.StructField.Index {
		if index >= 0 {
			v = v.Field(index)
			continue
		}
		v = v.Field(-index - 1)
		if v.IsNil() {
			return reflect.Value{}, false
		}
		v = v.Elem()
	}
	return v, true
}

// heldBy returns pointers to the entities the relation rel of the struct v holds, in order, whether
// it holds pointers or values. A struct held by value that nobody set is not one of them.
func heldBy(ctx context.Context, v reflect.Value, rel *schema.Relationship) []reflect.Value {
	field, ok := fieldAt(v, rel.Field)
	if !ok {
		return nil
	}
	pointer := func(item reflect.Value) (reflect.Value, bool) {
		switch item.Kind() {
		case reflect.Pointer:
			return item, !item.IsNil() && item.Elem().Kind() == reflect.Struct
		case reflect.Struct:
			if item.CanAddr() {
				return item.Addr(), true
			}
			copied := reflect.New(item.Type())
			copied.Elem().Set(item)
			return copied, true
		}
		return reflect.Value{}, false
	}
	var held []reflect.Value
	if field.Kind() == reflect.Slice {
		for i := range field.Len() {
			if item, ok := pointer(field.Index(i)); ok {
				held = append(held, item)
			}
		}
		return held
	}
	if field.Kind() == reflect.Struct && isUnset(ctx, field, rel.FieldSchema) {
		return nil
	}
	if item, ok := pointer(field); ok {
		held = append(held, item)
	}
	return held
}

// isUnset reports whether every column and relation of the struct v is zero.
func isUnset(ctx context.Context, v reflect.Value, s *schema.Schema) bool {
	for _, column := range s.DBNames {
		if _, zero := s.FieldsByDBName[column].ValueOf(ctx, v); !zero {
			return false
		}
	}
	for _, rel := range sortedRelations(s) {
		if field, ok := fieldAt(v, rel.Field); ok && !field.IsZero() {
			return false
		}
	}
	return true
}
