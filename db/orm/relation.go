package orm

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	dbCore "github.com/osbits/gorgany/v2/db/sql/core"
	"gorm.io/gorm/schema"
)

// cascadeRefusedError is the refusal SaveRelations returns on an external_schema datasource.
//
// It is a type rather than fmt.Errorf so that its text is the sentence an operator reads and
// errors.Is still finds core.ErrExternalSchema behind it, as it does behind every other
// external_schema refusal. relation is the path from the saved entity, such as "Items" or,
// for a relation of a related entity, "Items.Tags".
type cascadeRefusedError struct {
	relation string
}

func (e *cascadeRefusedError) Error() string {
	return fmt.Sprintf("orm: refusing to cascade Save into relation %q on an external_schema "+
		"datasource; save related entities explicitly or implement CascadeSaves()", e.relation)
}

func (e *cascadeRefusedError) Unwrap() error { return dbCore.ErrExternalSchema }

// joinReferences returns the reference that links a many-to-many join row to its owner and
// the one that links it to the related entity, or nils when the relation has no such pair, in
// which case SaveRelations leaves it alone.
//
// Each side must be one column. SaveRelations writes and deletes join rows by one owner
// column and one related column, so a composite key on either side was addressed by one of
// its parts: an owner keyed by (tenant, id) deleted its join rows in every tenant, and a
// related entity keyed by (tenant, code) had its tenant written into the code column, and
// every join row of the owner deleted, the one being kept included. Such a relation is
// refused, before anything is written, until join rows are addressed by every column.
func joinReferences(relation string, rel *schema.Relationship) (owner, related *schema.Reference, err error) {
	var owners, relateds []*schema.Reference
	for _, ref := range rel.References {
		if ref.PrimaryKey == nil || ref.ForeignKey == nil {
			continue
		}
		if ref.OwnPrimaryKey {
			owners = append(owners, ref)
		} else {
			relateds = append(relateds, ref)
		}
	}
	if len(owners) > 1 || len(relateds) > 1 {
		columns := make([]string, 0, len(owners)+len(relateds))
		for _, ref := range append(owners, relateds...) {
			columns = append(columns, ref.ForeignKey.DBName)
		}
		table := ""
		if rel.JoinTable != nil {
			table = rel.JoinTable.Name
		}
		return nil, nil, fmt.Errorf("orm: Save cannot write many-to-many relation %q: its join table %s "+
			"links a composite key (%s), which Save would address by one column; write its join rows "+
			"explicitly", relation, table, strings.Join(columns, ", "))
	}
	if len(owners) == 0 || len(relateds) == 0 {
		return nil, nil, nil
	}
	return owners[0], relateds[0], nil
}

// PreloadBuilder provides a fluent interface for building preload queries
type PreloadBuilder[T EntityWithMeta] struct {
	orm        *ORM[T]
	relations  []string
	conditions map[string]interface{}
}

// Preload creates a new PreloadBuilder for the given ORM
func (o *ORM[T]) Preload() *PreloadBuilder[T] {
	return &PreloadBuilder[T]{
		orm:        o,
		relations:  make([]string, 0),
		conditions: make(map[string]interface{}),
	}
}

// With adds a relation to preload, or a path of them such as "Roles.Permissions"
func (pb *PreloadBuilder[T]) With(relation string) *PreloadBuilder[T] {
	pb.relations = append(pb.relations, relation)
	return pb
}

// WithCondition preloads relation too, and only those of its entities that condition matches: a
// map[string]interface{} of column to value, a core.Condition or a slice of them. For a path such as
// "Roles.Permissions" the condition is on its last relation.
func (pb *PreloadBuilder[T]) WithCondition(relation string, condition interface{}) *PreloadBuilder[T] {
	pb.conditions[relation] = condition
	if !slices.Contains(pb.relations, relation) {
		pb.relations = append(pb.relations, relation)
	}
	return pb
}

// All returns every entity with its relations loaded
func (pb *PreloadBuilder[T]) All() ([]T, error) {
	entities, err := pb.orm.All()
	if err != nil {
		return nil, err
	}
	if err := pb.load(entities); err != nil {
		return nil, err
	}
	return entities, nil
}

// First returns one entity with its relations loaded, or the zero T when there is none
func (pb *PreloadBuilder[T]) First() (T, error) {
	var none T
	entity, err := pb.orm.FirstByQuery(pb.orm.newBuilder())
	if err != nil || isNilValue(entity) {
		return none, err
	}
	if err := pb.load([]T{entity}); err != nil {
		return none, err
	}
	return entity, nil
}

// load reads the builder's relations for entities, each relation with one query, or a few where the
// dialect limits what one statement can bind.
func (pb *PreloadBuilder[T]) load(entities []T) error {
	owners := make([]EntityWithMeta, 0, len(entities))
	for _, entity := range entities {
		if !isNilValue(entity) {
			owners = append(owners, entity)
		}
	}
	for _, relation := range pb.relations {
		if err := pb.orm.loadPath(owners, relation, "", pb.conditions); err != nil {
			return fmt.Errorf("failed to preload relation '%s': %w", relation, err)
		}
	}
	return nil
}

// Convenience methods for preloading

// PreloadWith is a convenience method to preload relations and return all entities
func (o *ORM[T]) PreloadWith(relations ...string) ([]T, error) {
	builder := o.Preload()
	for _, relation := range relations {
		builder = builder.With(relation)
	}
	return builder.All()
}

// PreloadWithCondition is a convenience method to preload relations with conditions and return all entities
func (o *ORM[T]) PreloadWithCondition(relations map[string]interface{}) ([]T, error) {
	builder := o.Preload()
	for _, relation := range slices.Sorted(maps.Keys(relations)) {
		builder = builder.WithCondition(relation, relations[relation])
	}
	return builder.All()
}

// PreloadFirst is a convenience method to preload relations and return the first entity
func (o *ORM[T]) PreloadFirst(relations ...string) (T, error) {
	builder := o.Preload()
	for _, relation := range relations {
		builder = builder.With(relation)
	}
	return builder.First()
}

// PreloadFirstWithCondition is a convenience method to preload relations with conditions and return the first entity
func (o *ORM[T]) PreloadFirstWithCondition(relations map[string]interface{}) (T, error) {
	builder := o.Preload()
	for _, relation := range slices.Sorted(maps.Keys(relations)) {
		builder = builder.WithCondition(relation, relations[relation])
	}
	return builder.First()
}

// With is a convenience method that returns a PreloadBuilder with the given relations
func (o *ORM[T]) With(relations ...string) *PreloadBuilder[T] {
	builder := o.Preload()
	for _, relation := range relations {
		builder = builder.With(relation)
	}
	return builder
}

// chunkValues splits the values of an IN list into lists that each fit in one statement
// beside reserved other bind parameters, under a dialect limit of limit parameters per
// statement.
//
// SQL Server refuses a request with more than 2100 parameters, and a relation load over a
// large parent set reaches that with one IN list; its dialect reports the limit (see
// core.BindParameterLimit). The loads run one query per chunk and merge what they return,
// which is the same rows the one query would have: each chunk's query differs only in which
// keys its IN names. A limit of 0 or less means the dialect declares none, and gives one chunk
// holding every value, so on Postgres and MySQL, which declare none, a load is the one query
// it always was. When reserved alone takes the whole limit a chunk still holds one value, and
// the statement is refused by the parameter cap rather than never sent.
func chunkValues(values []any, limit, reserved int) [][]any {
	if limit <= 0 || len(values) <= limit-reserved {
		return [][]any{values}
	}
	size := limit - reserved
	if size < 1 {
		size = 1
	}
	chunks := make([][]any, 0, (len(values)+size-1)/size)
	for start := 0; start < len(values); start += size {
		end := min(start+size, len(values))
		chunks = append(chunks, values[start:end:end])
	}
	return chunks
}

// fitsOneStatement reports whether n values and reserved other bind parameters fit in one
// statement under limit, 0 meaning no limit.
func fitsOneStatement(n, limit, reserved int) bool {
	return limit <= 0 || n+reserved <= limit
}

// tooManyKeptJoinRows is the refusal of a many-to-many save whose kept join rows do not fit in
// the one DELETE that removes the others.
func tooManyKeptJoinRows(relation, joinTable string, kept, limit int) error {
	return fmt.Errorf("orm: Save cannot rewrite the join rows of many-to-many relation %q: the %d "+
		"related rows it keeps and the owner's key need %d bind parameters in the one DELETE of %s that "+
		"removes the others, and the dialect allows %d per statement; write the join rows explicitly",
		relation, kept, kept+1, joinTable, limit)
}
