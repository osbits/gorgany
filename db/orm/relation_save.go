package orm

import (
	"context"
	"fmt"
	"reflect"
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
	// once every entity has one, which is when finishing is set.
	later     []func() error
	finishing bool
}

// visit is how far a cascade has come with one entity.
type visit struct {
	begun   bool     // it is being saved, or was
	exists  bool     // its row is there, so another row can refer to it
	created bool     // the cascade inserted it
	written bool     // its statement was sent, so what is set on it now is not stored by it
	linked  []string // foreign key columns the cascade set and has not stored
}

// visitedEntity identifies an entity. The type is part of it because a struct and its first field
// share an address.
type visitedEntity struct {
	entityType reflect.Type
	address    uintptr
}

func identityOf(entity any) visitedEntity {
	v := reflect.ValueOf(entity)
	if v.Kind() != reflect.Ptr {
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
	root.saving.finishing = true
	for _, link := range root.saving.later {
		if err := link(); err != nil {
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
// that was given another key since it was read is a new one.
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
	seen.begun, seen.exists = true, metaOf(entity).IsLoaded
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
				rememberParent(o.context(), entity, rel)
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
				if err := o.link(child, childSchema, rel, v); err != nil {
					return err
				}
				if _, err := o.saveRelated(child, false); err != nil {
					return err
				}
			}
		case schema.Many2Many:
			if err := o.saveJoined(entity, v, rel); err != nil {
				return err
			}
		}
	}
	return nil
}

// saveRelated saves an entity that a relation holds and reports whether its row is there, which it
// is not while the entity is being saved further up.
//
// With reuse, an entity that has a key and was not loaded is looked up first. A row that is there is
// linked and left as it is, so &Role{ID: 10} refers to role 10.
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
	if known == ofARow {
		if needsWrite(o.db, related, s) {
			return true, r.updateEntity(related, false)
		}
		return true, r.saveRelationsOf(related, s)
	}
	stored := false
	if reuse || known == ofAnotherSource {
		if stored, err = r.isStored(related, s); err != nil {
			return false, err
		}
	}
	switch {
	case !stored:
		return true, r.createEntity(related)
	case known == ofAnotherSource:
		return true, r.updateEntity(related, false)
	}
	if metaOf(related).IsLoaded {
		ofAnotherRow(related)
	}
	r.markStored(related, s)
	seen.begun, seen.exists, seen.written = true, true, true
	return true, nil
}

// isStored reports whether the row entity's key names is there. An entity without a key has none.
func (o *ORM[T]) isStored(entity EntityWithMeta, s *schema.Schema) (bool, error) {
	key, err := pkPredicate(o.context(), s, structOf(entity))
	if err != nil {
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
			return fmt.Errorf("orm: cannot link relation %q: it would change primary key column %q of a row of %s; "+
				"delete the row and create it again", rel.Name, key.field.DBName, s.Table)
		}
		if err := key.field.Set(o.context(), v, key.value); err != nil {
			return fmt.Errorf("orm: cannot link relation %q: cannot set %s.%s: %w", rel.Name, s.Table, key.field.DBName, err)
		}
		seen.linked = append(seen.linked, key.field.DBName)
	}
	return nil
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
	if err := stampUpdateTimes(o.context(), s, v, columns); err != nil {
		return err
	}
	update := o.updateOf(entity, s, key, nil)
	if err := update.send(columns, o.softDeleteOf(s) != nil); err != nil {
		return fmt.Errorf("failed to store %v of %s: %w", seen.linked, tableNameOf(entity), err)
	}
	noteRow(o.db, entity, s, update.columns)
	seen.linked = nil
	return nil
}

// saveJoined saves a many-to-many relation: its entities, and the rows of its join table.
//
// For a relation that was loaded it writes the difference to what was loaded. It used to write every
// row again and delete all others, among them those another session had added since, those a preload
// condition had left out, and those of soft-deleted entities.
func (o *ORM[T]) saveJoined(entity EntityWithMeta, v reflect.Value, rel *schema.Relationship) error {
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
		if !exists && !o.saving.finishing {
			// It is being saved further up and waits for this entity.
			o.saving.later = append(o.saving.later, func() error { return o.saveJoined(entity, v, rel) })
			return nil
		}
		saved = append(saved, item.Elem())
	}

	kept := map[string]any{}
	var keptKeys []any
	linked := linkedRows(o.db, entity, rel, owner, o.saving.visit(entity).created)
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
		if _, have := linked[text]; have {
			continue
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
	}

	limit := dbCore.BindParameterLimit(o.dialect())
	var stale []dbCore.Condition
	switch {
	case linked != nil:
		var lost []string
		for text := range linked {
			if _, have := kept[text]; !have {
				lost = append(lost, text)
			}
		}
		sort.Strings(lost)
		keys := make([]any, len(lost))
		for i, text := range lost {
			keys[i] = linked[text]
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
	}
	if text, ok := digest(owner); ok && loaded != nil {
		loaded.links = joinRows{noted: noteFor(o.db), owner: text, related: kept}
	}
	return nil
}

// linkedRows returns the join rows that entity, whose key in them is owner, is known to have for rel,
// or nil when that is not known: the relation was not loaded, or loaded for another key, from another
// datasource, or in a transaction that was rolled back. A row that is new has none.
func linkedRows(db dbCore.ISession, entity EntityWithMeta, rel *schema.Relationship, owner any, isNew bool) map[string]any {
	loaded := metaOf(entity).GetRelationMeta(rel.Name)
	if loaded == nil {
		return nil
	}
	if isNew {
		return map[string]any{}
	}
	if text, ok := digest(owner); !ok || text != loaded.links.owner || !loaded.links.holdsFor(db) {
		return nil
	}
	return loaded.links.related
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
	check := cascadeCheck{ctx: o.context(), db: o.db, cascade: state}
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
		if c.writes(entity, rel, v, related, schemas) {
			if c.external && !optedIn {
				return &cascadeRefusedError{relation: relationPath}
			}
			if err := c.checkJoinRows(entity, rel, v, relationPath, len(related)); err != nil {
				return err
			}
		}
		for i, item := range related {
			if err := c.walk(item, schemas[i], structOf(item), relationPath+"."); err != nil {
				return err
			}
		}
	}
	return nil
}

// writes reports whether the cascade would write a row through rel: one of a related entity, or one
// of the join table. A many-to-many slice that is set but empty, or that was loaded and then set to
// nil, is how a caller clears the relation, so it is a write.
func (c cascadeCheck) writes(entity EntityWithMeta, rel *schema.Relationship, v reflect.Value,
	related []EntityWithMeta, schemas []*schema.Schema) bool {
	for i, item := range related {
		if needsWrite(c.db, item, schemas[i]) || c.takesAnotherParent(item, schemas[i]) {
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
	if len(now) != len(linked) {
		return true
	}
	for text := range now {
		if _, have := linked[text]; !have {
			return true
		}
	}
	return false
}

// takesAnotherParent reports whether a foreign key of entity would change for what it belongs to,
// which writes its row though nothing in it was changed.
func (c cascadeCheck) takesAnotherParent(entity EntityWithMeta, s *schema.Schema) bool {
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
				if ref.PrimaryKey != nil {
					if _, zero := ref.PrimaryKey.ValueOf(c.ctx, parent.Elem()); zero {
						return true // it gets its key when it is stored
					}
				}
			}
		}
	}
	return false
}

func (c cascadeCheck) linkedRows(entity EntityWithMeta, rel *schema.Relationship, v reflect.Value) map[string]any {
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
		if rel.Field.FieldType.Kind() == reflect.Ptr {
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
	if meta.parents == nil {
		meta.parents = map[string]heldParent{}
	}
	meta.parents[rel.Name] = parentOf(ctx, owner, rel)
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
		case reflect.Ptr:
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
