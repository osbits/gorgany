package orm

import (
	"maps"
	"reflect"
	"slices"
	"time"

	dbCore "github.com/osbits/gorgany/v2/db/sql/core"
)

// RelationMeta stores metadata about a loaded relation
type RelationMeta struct {
	Type       string
	ForeignKey string
	JoinTable  string
	LoadedAt   time.Time
	Count      int
	Extra      map[string]interface{}

	// links are the join rows of a many-to-many relation that was loaded or saved, so that a Save
	// writes the difference.
	links joinRows
}

// joinRows are the join rows a many-to-many relation is known to have.
type joinRows struct {
	noted
	owner   string         // digest of the key in them
	related map[string]any // the other key of each, by its digest; nil when they are not known
}

// EntityMeta stores metadata about an domain
//
// Every field is tagged out of the request binders and of JSON. The ORM writes TableName into
// its SQL as it stands and picks INSERT or UPDATE by IsLoaded, so a client that can set either
// chooses the statement; and LastQuery and LastArgs are not a response's to carry. BaseEntity
// tags its Meta field as well, and these tags cover an entity that declares the field itself.
type EntityMeta struct {
	TableName     string                   `json:"-" scheme:"-"`
	PrimaryKey    string                   `json:"-" scheme:"-"`
	DatabaseName  string                   `json:"-" scheme:"-"`
	IsLoaded      bool                     `json:"-" scheme:"-"`
	IsDirty       bool                     `json:"-" scheme:"-"`
	LoadedColumns map[string]bool          `json:"-" scheme:"-"`
	LastQuery     string                   `json:"-" scheme:"-"`
	LastArgs      []interface{}            `json:"-" scheme:"-"`
	QueryBuilder  dbCore.IQueryBuilder     `json:"-" scheme:"-"`
	QueryResult   *dbCore.QueryResult      `json:"-" scheme:"-"`
	RelationMeta  map[string]*RelationMeta `json:"-" scheme:"-"`
	DataSource    dbCore.IDataSource       `json:"-" scheme:"-"`

	// DirtyColumns, when non-empty, restricts an UPDATE's SET list to these columns.
	//
	// Nil or empty means "write every column", which is what every caller before this did and
	// what Save still does — so an entity that never sets it is unaffected. Only updateEntity
	// consults it; an INSERT writes the whole row by definition, and the primary key is never
	// skipped because it is the WHERE, not a SET. For the same reason a set that names a key
	// column is refused rather than written: the ORM cannot move a row to a new key.
	//
	// It exists because a full-row UPDATE writes columns the caller never touched, using
	// whatever the in-memory copy happens to hold. For an entity two processes share — a
	// session row is the one the framework ships — that turns a routine heartbeat into a
	// silent overwrite of state the other process changed.
	DirtyColumns map[string]bool `json:"-" scheme:"-"`

	// UpdateGuard is ANDed into an UPDATE's WHERE on top of the primary key. It is how a
	// caller says "only if the row still looks the way I read it".
	//
	// A guarded statement that matches nothing, against a row that is still there, is
	// ErrRowConflict — a different answer from ErrRowGone, and callers act on them
	// differently: gone means fail closed, conflict means re-read and reconcile.
	UpdateGuard []dbCore.Condition `json:"-" scheme:"-"`

	// snapshot is what the row held when the entity was read or saved, seen is where and when that
	// was, and parents is what its belongs-to relations held. They are the ORM's own notes, and a
	// cascading Save goes by them.
	snapshot snapshot
	seen     noted
	parents  map[string]heldParent
}

// clone returns a copy for another entity that holds the same row.
func (e *EntityMeta) clone() *EntityMeta {
	copied := *e
	copied.LoadedColumns = maps.Clone(e.LoadedColumns)
	copied.RelationMeta = make(map[string]*RelationMeta, len(e.RelationMeta))
	for name, relation := range e.RelationMeta {
		if relation != nil {
			own := *relation
			relation = &own
		}
		copied.RelationMeta[name] = relation
	}
	copied.DirtyColumns = maps.Clone(e.DirtyColumns)
	copied.snapshot = slices.Clone(e.snapshot)
	copied.parents = maps.Clone(e.parents)
	return &copied
}

// ofAnotherRow gives entity, which was copied from one that was loaded, a meta of its own for the row
// it is to be. A copy of a struct shares the meta of the original, which goes on describing that.
func ofAnotherRow(entity EntityWithMeta) *EntityMeta {
	meta := metaOf(entity).clone()
	meta.IsLoaded = false
	meta.snapshot, meta.seen = nil, noted{}
	entity.SetMeta(meta)
	return meta
}

// metaOf returns entity's meta, and gives it one when it has none.
func metaOf(entity EntityWithMeta) *EntityMeta {
	meta := entity.GetMeta()
	if meta == nil {
		meta = &EntityMeta{
			PrimaryKey:    "id",
			LoadedColumns: make(map[string]bool),
			RelationMeta:  make(map[string]*RelationMeta),
		}
		entity.SetMeta(meta)
	}
	return meta
}

// structOf returns the struct entity is or points to.
func structOf(entity any) reflect.Value {
	return reflect.Indirect(reflect.ValueOf(entity))
}

// tableNameOf returns the table entity's row is in.
func tableNameOf(entity EntityWithMeta) string {
	meta := metaOf(entity)
	if meta.TableName == "" {
		meta.TableName = GetTableName(entity)
	}
	return meta.TableName
}

// isDirtyColumn reports whether an UPDATE should carry this column.
//
// An empty DirtyColumns set means "all of them", so the default is the pre-existing
// full-row behaviour and only an entity that opts in narrows its writes.
func (e *EntityMeta) isDirtyColumn(columnName string) bool {
	if len(e.DirtyColumns) == 0 {
		return true
	}
	return e.DirtyColumns[columnName]
}

func (e *EntityMeta) IsRelationLoaded(relationName string) bool {
	return e.RelationMeta != nil && e.RelationMeta[relationName] != nil
}

func (e *EntityMeta) SetRelationLoaded(relationName string, meta *RelationMeta) {
	if e.RelationMeta == nil {
		e.RelationMeta = make(map[string]*RelationMeta)
	}
	e.RelationMeta[relationName] = meta
}

func (e *EntityMeta) GetRelationMeta(relationName string) *RelationMeta {
	if e.RelationMeta == nil {
		return nil
	}
	return e.RelationMeta[relationName]
}

func (e *EntityMeta) SetQueryResult(result *dbCore.QueryResult) {
	e.QueryResult = result
	e.IsLoaded = result.Found
}

func (e *EntityMeta) GetQueryResult() *dbCore.QueryResult {
	return e.QueryResult
}

// EntityWithMeta is an interface that all entities with metadata must implement
type EntityWithMeta interface {
	GetMeta() *EntityMeta
	SetMeta(*EntityMeta)
}

// BaseEntity provides the Meta field and implementation of EntityWithMeta
//
// Meta is never bound from a request and never marshalled; see EntityMeta. Before v2.8.1 only
// `json:"-"` on the embed kept it out, and the embed is written without one in most models.
type BaseEntity struct {
	Meta *EntityMeta `gorm:"-" json:"-" scheme:"-"`
}

func (e *BaseEntity) GetMeta() *EntityMeta {
	if e.Meta == nil {
		e.Meta = &EntityMeta{
			PrimaryKey:    "id",
			LoadedColumns: make(map[string]bool),
			RelationMeta:  make(map[string]*RelationMeta),
		}
	}
	return e.Meta
}

func (e *BaseEntity) SetMeta(meta *EntityMeta) {
	e.Meta = meta
}
