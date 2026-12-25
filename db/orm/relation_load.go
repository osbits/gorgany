package orm

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"time"

	dbCore "github.com/osbits/gorgany/v2/db/sql/core"
	"gorm.io/gorm/schema"
)

// LoadRelation loads a relation of entity, or a path of them such as "User.Roles". A relation that
// is loaded already is not read again.
func (o *ORM[T]) LoadRelation(entity T, relationPath string) error {
	if isNilValue(entity) {
		return errors.New("domain cannot be nil")
	}
	return o.loadPath([]EntityWithMeta{entity}, relationPath, "", nil)
}

// loadPath loads the relation path names for owners, which are of one type, each level in one go.
// prefix is the path that led to them, and conditions narrow the relations they are keyed by.
func (o *ORM[T]) loadPath(owners []EntityWithMeta, path, prefix string, conditions map[string]any) error {
	if len(owners) == 0 {
		return nil
	}
	name, rest, nested := strings.Cut(path, ".")
	s, err := keySchema(owners[0])
	if err != nil {
		return fmt.Errorf("cannot load relation %q: %w", prefix+name, err)
	}
	rel, ok := s.Relationships.Relations[name]
	if !ok || rel.Schema != s {
		return fmt.Errorf("orm: %s has no relation %q", s.Name, name)
	}

	var missing []EntityWithMeta
	for _, owner := range owners {
		if !metaOf(owner).IsRelationLoaded(name) || repointed(o.context(), owner, rel) {
			missing = append(missing, owner)
		}
	}
	if len(missing) > 0 {
		if err := o.loadRelation(missing, rel, conditions[prefix+name]); err != nil {
			return fmt.Errorf("failed to load relation %q: %w", prefix+name, err)
		}
	}
	if !nested {
		return nil
	}

	var held []EntityWithMeta
	seen := map[visitedEntity]bool{}
	for _, owner := range owners {
		for _, item := range heldBy(o.context(), structOf(owner), rel) {
			related, ok := item.Interface().(EntityWithMeta)
			if !ok {
				return fmt.Errorf("orm: cannot load %q: %s does not implement EntityWithMeta", prefix+path, rel.FieldSchema.Name)
			}
			if key := identityOf(related); !seen[key] {
				seen[key] = true
				held = append(held, related)
			}
		}
	}
	return o.forRelated().loadPath(held, rest, prefix+name+".", conditions)
}

// errUnmatchedKey says that a row the database matched to one of several owners cannot be matched
// here: a collation took "ABC" and "abc" for one key, say, or the two sides store it differently.
var errUnmatchedKey = errors.New("a related row matches none of the entities it was read for")

// loadRelation reads rel for every one of owners and sets it on them.
func (o *ORM[T]) loadRelation(owners []EntityWithMeta, rel *schema.Relationship, condition any) error {
	if rel.FieldSchema == nil || len(rel.References) == 0 {
		return errors.New("the schema does not say what links it")
	}
	joined := ""
	if rel.Type == schema.Many2Many {
		joined = rel.FieldSchema.Table
	}
	extra, err := relationConditions(joined, condition)
	if err != nil {
		return err
	}
	extra = append(extra, o.aliveOnly(rel.FieldSchema, joined)...)

	var read func(owners []EntityWithMeta) ([][]reflect.Value, error)
	switch rel.Type {
	case schema.HasOne, schema.HasMany, schema.BelongsTo:
		read = func(owners []EntityWithMeta) ([][]reflect.Value, error) { return o.readLinked(owners, rel, extra) }
	case schema.Many2Many:
		read = func(owners []EntityWithMeta) ([][]reflect.Value, error) { return o.readJoined(owners, rel, extra) }
	default:
		return fmt.Errorf("unsupported relation type %q", rel.Type)
	}

	rows, err := read(owners)
	if errors.Is(err, errUnmatchedKey) && len(owners) > 1 {
		rows = make([][]reflect.Value, len(owners))
		for i := range owners {
			own, err := read(owners[i : i+1])
			if err != nil {
				return err
			}
			rows[i] = own[0]
		}
	} else if err != nil {
		return err
	}
	for i, owner := range owners {
		if err := o.assignRelation(owner, rel, rows[i]); err != nil {
			return err
		}
	}
	return nil
}

// readLinked reads the related rows of a has-one, has-many or belongs-to relation: those whose
// linking columns hold what the owner's do, every one of them, and whose polymorphic type is the
// owner's.
func (o *ORM[T]) readLinked(owners []EntityWithMeta, rel *schema.Relationship, extra []dbCore.Condition) (
	[][]reflect.Value, error) {

	extra = append([]dbCore.Condition{}, extra...)
	var ownerFields, relatedFields []*schema.Field
	for _, ref := range rel.References {
		switch {
		case ref.PrimaryKey == nil:
			extra = append(extra, columnEquals("", ref.ForeignKey.DBName, ref.PrimaryValue))
		case ref.OwnPrimaryKey:
			ownerFields, relatedFields = append(ownerFields, ref.PrimaryKey), append(relatedFields, ref.ForeignKey)
		default:
			ownerFields, relatedFields = append(ownerFields, ref.ForeignKey), append(relatedFields, ref.PrimaryKey)
		}
	}
	keys, err := groupByKey(o.context(), owners, ownerFields)
	if err != nil {
		return nil, err
	}

	rows := make([][]reflect.Value, len(owners))
	for _, match := range o.keyConditions("", fieldColumns(relatedFields), keys.list, bindCount(extra)) {
		builder := whereAll(o.newBuilder().Select("*").From(rel.FieldSchema.Table).Where(match), extra)
		found, err := o.readRelated(builder, rel)
		if err != nil {
			return nil, err
		}
		for _, row := range found {
			key, err := keys.of(o.context(), row.Elem(), relatedFields)
			if err != nil {
				return nil, err
			}
			for _, owner := range key.owners {
				rows[owner] = append(rows[owner], row)
			}
		}
	}
	return rows, nil
}

// readJoined reads the related rows of a many-to-many relation through its join table. For
// several owners the join rows are read as well, since a related row does not say whose it is.
func (o *ORM[T]) readJoined(owners []EntityWithMeta, rel *schema.Relationship, extra []dbCore.Condition) (
	[][]reflect.Value, error) {

	if rel.JoinTable == nil {
		return nil, errors.New("it has no join table")
	}
	joinTable, relatedTable := rel.JoinTable.Name, rel.FieldSchema.Table
	var ownerFields, relatedFields, ownerLinks, relatedLinks []*schema.Field
	for _, ref := range rel.References {
		switch {
		case ref.PrimaryKey == nil || ref.ForeignKey == nil:
			return nil, errors.New("its join table is not linked by keys alone")
		case ref.OwnPrimaryKey:
			ownerFields, ownerLinks = append(ownerFields, ref.PrimaryKey), append(ownerLinks, ref.ForeignKey)
		default:
			relatedFields, relatedLinks = append(relatedFields, ref.PrimaryKey), append(relatedLinks, ref.ForeignKey)
		}
	}
	if len(ownerFields) == 0 || len(relatedFields) == 0 {
		return nil, errors.New("its join table does not name both sides")
	}
	on := &dbCore.CompositeCondition{Operator: "AND"}
	for i, field := range relatedFields {
		on.Conditions = append(on.Conditions,
			manyToManyJoinCondition(relatedTable, field.DBName, joinTable, relatedLinks[i].DBName))
	}
	keys, err := groupByKey(o.context(), owners, ownerFields)
	if err != nil {
		return nil, err
	}

	rows := make([][]reflect.Value, len(owners))
	var related []reflect.Value
	position := map[string]int{}
	for _, match := range o.keyConditions(joinTable, fieldColumns(ownerLinks), keys.list, bindCount(extra)) {
		found, err := o.readRelated(whereAll(o.newBuilder().
			Select(relatedTable+".*").
			From(relatedTable).
			InnerJoin(joinTable, on).
			Where(match), extra), rel)
		if err != nil {
			return nil, err
		}
		for _, row := range found {
			key, err := keyOf(o.context(), row.Elem(), relatedFields)
			if err != nil {
				return nil, err
			}
			if _, have := position[key]; !have {
				position[key] = len(related)
				related = append(related, row)
			}
		}
	}
	if len(related) == 0 {
		return rows, nil
	}
	if len(keys.list) == 1 {
		for _, owner := range keys.list[0].owners {
			rows[owner] = related
		}
		return rows, nil
	}

	links := map[*ownerKey]map[int]bool{}
	linked := map[int]bool{}
	for _, match := range o.keyConditions("", fieldColumns(ownerLinks), keys.list, 0) {
		var joinRows []map[string]interface{}
		builder := o.newBuilder().
			Select(append(fieldColumns(ownerLinks), fieldColumns(relatedLinks)...)...).
			From(joinTable).
			Where(match)
		if res := o.db.Executor().Find(o.context(), builder, &joinRows); res.Error != nil {
			return nil, res.Error
		}
		for _, joinRow := range joinRows {
			// Set through the join table's own fields, so that a key reads as the type it has
			// in the model rather than as the driver returned it.
			typed := reflect.New(rel.JoinTable.ModelType).Elem()
			for _, link := range append(append([]*schema.Field{}, ownerLinks...), relatedLinks...) {
				value, _ := columnValue(joinRow, link.DBName)
				if err := link.Set(o.context(), typed, value); err != nil {
					return nil, fmt.Errorf("cannot read %s.%s: %w", joinTable, link.DBName, err)
				}
			}
			owner, err := keys.of(o.context(), typed, ownerLinks)
			if err != nil {
				return nil, err
			}
			key, err := keyOf(o.context(), typed, relatedLinks)
			if err != nil {
				return nil, err
			}
			if at, have := position[key]; have { // left out by a condition otherwise
				if links[owner] == nil {
					links[owner] = map[int]bool{}
				}
				links[owner][at], linked[at] = true, true
			}
		}
	}
	if len(linked) < len(related) { // each was read through a join row, so it has one
		return nil, errUnmatchedKey
	}
	for _, key := range keys.list {
		for at := range related {
			if links[key][at] {
				for _, owner := range key.owners {
					rows[owner] = append(rows[owner], related[at])
				}
			}
		}
	}
	return rows, nil
}

// readRelated runs builder and returns the rows as pointers to rel's model, marked as loaded.
func (o *ORM[T]) readRelated(builder dbCore.IQueryBuilder, rel *schema.Relationship) ([]reflect.Value, error) {
	dest := reflect.New(reflect.SliceOf(reflect.PointerTo(rel.FieldSchema.ModelType)))
	if res := o.db.Executor().Find(o.context(), builder, dest.Interface()); res.Error != nil {
		return nil, res.Error
	}
	var rows []reflect.Value
	for i := range dest.Elem().Len() {
		row := dest.Elem().Index(i)
		if row.IsNil() {
			continue
		}
		if entity, ok := row.Interface().(EntityWithMeta); ok {
			o.markStored(entity, rel.FieldSchema)
		}
		rows = append(rows, row)
	}
	return rows, nil
}

// markStored records on entity that it holds what its row does. Without it, a Save of the entity
// that was loaded with a relation inserted its related rows a second time.
func (o *ORM[T]) markStored(entity EntityWithMeta, s *schema.Schema) {
	meta := metaOf(entity)
	meta.TableName = s.Table
	if len(s.PrimaryFieldDBNames) > 0 {
		meta.PrimaryKey = s.PrimaryFieldDBNames[0]
	}
	meta.IsLoaded = true
	meta.IsDirty = false
	meta.DataSource = o.db.DataSource()
	noteRow(o.db, entity, s, nil)
}

// assignRelation sets rel on owner to rows, or to nothing when there are none, and records it as
// loaded.
func (o *ORM[T]) assignRelation(owner EntityWithMeta, rel *schema.Relationship, rows []reflect.Value) error {
	value := structOf(owner)
	if !value.CanAddr() {
		return fmt.Errorf("cannot set it on a %s passed by value", value.Type())
	}
	field := rel.Field.ReflectValueOf(o.context(), value)
	loaded := &RelationMeta{
		Type:     relationTypeNames[rel.Type],
		LoadedAt: time.Now(),
		Count:    len(rows),
	}
	if rel.References[0].ForeignKey != nil {
		loaded.ForeignKey = rel.References[0].ForeignKey.DBName
	}
	if rel.JoinTable != nil {
		loaded.JoinTable = rel.JoinTable.Name
	}

	set := func(target, row reflect.Value) error {
		if target.Kind() != reflect.Ptr {
			row = row.Elem()
		}
		if !row.Type().AssignableTo(target.Type()) {
			return fmt.Errorf("cannot hold a %s in a %s", row.Type(), target.Type())
		}
		target.Set(row)
		if target.Kind() != reflect.Ptr {
			// Another owner may hold a copy of the same row, and a copy shares its meta.
			if copied, ok := target.Addr().Interface().(EntityWithMeta); ok {
				copied.SetMeta(metaOf(copied).clone())
			}
		}
		return nil
	}
	if field.Kind() == reflect.Slice {
		related := reflect.MakeSlice(field.Type(), len(rows), len(rows))
		for i, row := range rows {
			if err := set(related.Index(i), row); err != nil {
				return err
			}
		}
		field.Set(related)
	} else {
		field.Set(reflect.Zero(field.Type()))
		if len(rows) > 0 {
			loaded.Count = 1
			if err := set(field, rows[0]); err != nil {
				return err
			}
		}
	}

	if rel.Type == schema.Many2Many {
		if ownerRef, _, err := joinReferences(rel.Name, rel); err == nil && ownerRef != nil {
			key, _ := keyValues(o.context(), value, []*schema.Field{ownerRef.PrimaryKey})
			if text, ok := digest(key[0]); ok {
				loaded.links = joinRows{noted: noteFor(o.db), owner: text, related: joinedKeys(o.context(), rel, rows)}
			}
		}
	}
	metaOf(owner).SetRelationLoaded(rel.Name, loaded)
	rememberParent(o.context(), owner, rel)
	return nil
}

var relationTypeNames = map[schema.RelationshipType]string{
	schema.HasOne: "HasOne", schema.HasMany: "HasMany", schema.BelongsTo: "BelongsTo", schema.Many2Many: "Many2Many",
}

// ownerKey is one key and the positions of the owners that hold it: several orders have one
// customer.
type ownerKey struct {
	values []any
	owners []int
}

type ownerKeys struct {
	list []*ownerKey
	byID map[string]*ownerKey
}

// groupByKey groups owners by what fields hold. One with a NULL among them has no related rows and
// is left out.
func groupByKey(ctx context.Context, owners []EntityWithMeta, fields []*schema.Field) (*ownerKeys, error) {
	keys := &ownerKeys{byID: map[string]*ownerKey{}}
	spellings := map[string]bool{}
	for i, owner := range owners {
		values, null := keyValues(ctx, structOf(owner), fields)
		if null {
			continue
		}
		text, ok := digestAll(values)
		if !ok {
			return nil, fmt.Errorf("cannot compare the key %v (%s)", values, strings.Join(fieldColumns(fields), ", "))
		}
		key := keys.byID[text]
		if key == nil {
			key = &ownerKey{values: values}
			keys.byID[text] = key
			keys.list = append(keys.list, key)
			// Two keys that differ in case alone may be one to the database, which would return
			// their row once.
			if folded := strings.ToLower(text); spellings[folded] {
				return nil, errUnmatchedKey
			} else {
				spellings[folded] = true
			}
		}
		key.owners = append(key.owners, i)
	}
	return keys, nil
}

// of returns the key that fields of row hold.
func (keys *ownerKeys) of(ctx context.Context, row reflect.Value, fields []*schema.Field) (*ownerKey, error) {
	if len(keys.list) == 1 {
		return keys.list[0], nil
	}
	text, err := keyOf(ctx, row, fields)
	if err != nil {
		return nil, err
	}
	key := keys.byID[text]
	if key == nil {
		return nil, errUnmatchedKey
	}
	return key, nil
}

func keyOf(ctx context.Context, row reflect.Value, fields []*schema.Field) (string, error) {
	values, _ := keyValues(ctx, row, fields)
	text, ok := digestAll(values)
	if !ok {
		return "", fmt.Errorf("cannot compare the key %v (%s)", values, strings.Join(fieldColumns(fields), ", "))
	}
	return text, nil
}

// keyValues returns what fields of v hold, pointers followed, and whether one of them is NULL.
func keyValues(ctx context.Context, v reflect.Value, fields []*schema.Field) (values []any, null bool) {
	for _, field := range fields {
		value, _ := field.ValueOf(ctx, v)
		for held := reflect.ValueOf(value); held.Kind() == reflect.Ptr; held = reflect.ValueOf(value) {
			if held.IsNil() {
				value = nil
				break
			}
			value = held.Elem().Interface()
		}
		if text, ok := digest(value); ok && text == "null" {
			null = true
		}
		values = append(values, value)
	}
	return values, null
}

// keyConditions returns the conditions that match columns, of table when it is named, against
// keys: one for each statement it takes under the dialect's bind-parameter limit beside reserved
// other parameters.
func (o *ORM[T]) keyConditions(table string, columns []string, keys []*ownerKey, reserved int) []dbCore.Condition {
	if len(keys) == 0 || len(columns) == 0 {
		return nil
	}
	// A name that is not a simple identifier is bound as a value everywhere but in a
	// RawCondition's "?." placeholders.
	plain := table == "" || dbCore.IsSimpleIdentifier(table)
	name := func(column string) string {
		if table == "" {
			return column
		}
		return table + "." + column
	}
	equals := func(key *ownerKey) dbCore.Condition {
		all := &dbCore.CompositeCondition{Operator: "AND"}
		for i, column := range columns {
			if plain {
				all.Conditions = append(all.Conditions, columnEquals("", name(column), key.values[i]))
			} else {
				all.Conditions = append(all.Conditions, columnEquals(table, column, key.values[i]))
			}
		}
		if len(all.Conditions) == 1 {
			return all.Conditions[0]
		}
		return all
	}
	if len(keys) == 1 {
		return []dbCore.Condition{equals(keys[0])}
	}

	limit := dbCore.BindParameterLimit(o.dialect())
	var conditions []dbCore.Condition
	if len(columns) == 1 && plain {
		values := make([]any, len(keys))
		for i, key := range keys {
			values[i] = key.values[0]
		}
		for _, chunk := range chunkValues(values, limit, reserved) {
			conditions = append(conditions, &dbCore.InCondition{Field: name(columns[0]), Values: chunk})
		}
		return conditions
	}

	size := len(keys)
	if limit > 0 {
		size = max((limit-reserved)/len(columns), 1)
	}
	for start := 0; start < len(keys); start += size {
		either := &dbCore.CompositeCondition{Operator: "OR"}
		for _, key := range keys[start:min(start+size, len(keys))] {
			either.Conditions = append(either.Conditions, equals(key))
		}
		conditions = append(conditions, either)
	}
	return conditions
}

// bindCount returns how many values conditions bind.
func bindCount(conditions []dbCore.Condition) int {
	count := 0
	for _, condition := range conditions {
		_, args := condition.ToSQL()
		count += len(args)
	}
	return count
}

// relationConditions returns what narrows a preloaded relation: a map of column to value, a
// condition or several. Anything else is an error: it used to be ignored, and the relation was
// loaded in full.
//
// table qualifies the columns of a map where the statement joins another table that may have the
// same ones.
func relationConditions(table string, condition any) ([]dbCore.Condition, error) {
	switch given := condition.(type) {
	case nil:
		return nil, nil
	case []dbCore.Condition:
		return append([]dbCore.Condition{}, given...), nil
	case dbCore.Condition:
		return []dbCore.Condition{given}, nil
	case map[string]interface{}:
		columns := make([]string, 0, len(given))
		for column := range given {
			columns = append(columns, column)
		}
		sort.Strings(columns)
		conditions := make([]dbCore.Condition, 0, len(columns))
		for _, column := range columns {
			qualifier := table
			if !dbCore.IsSimpleIdentifier(column) || strings.Contains(column, ".") {
				qualifier = "" // qualified by the caller, or refused by the dialect
			}
			conditions = append(conditions, columnEquals(qualifier, column, given[column]))
		}
		return conditions, nil
	}
	return nil, fmt.Errorf("a relation cannot be narrowed by a %T; use a map[string]interface{} or a core.Condition", condition)
}

// manyToManyJoinCondition is the ON of a many-to-many load: the related table's referenced column
// equals the join table's column that references it.
//
// The names are the "?." identifiers of a RawCondition because of how each dialect renders one.
// Postgres and MySQL emit them as written, whatever they look like. An operand of a
// BinaryCondition that is not a simple ASCII identifier is bound as a value there, so a join on
// 2024tags.id compared the join column with the text '2024tags.id'. SQL Server quotes each name.
func manyToManyJoinCondition(relatedTable, relatedKey, joinTable, joinColumn string) dbCore.Condition {
	return &dbCore.RawCondition{
		SQL:  "?.? = ?.?",
		Args: []any{relatedTable, relatedKey, joinTable, joinColumn},
	}
}
