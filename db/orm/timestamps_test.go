package orm

import (
	"context"
	"testing"
	"time"

	dbCore "github.com/osbits/gorgany/v2/db/sql/core"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// The ORM builds its own INSERT and UPDATE, so gorm's callbacks never run and nothing filled
// the fields gorm marks autoCreateTime and autoUpdateTime: they were stored as the Go zero
// time, 0001-01-01, without an error. These tests fence the rules that replaced that, which
// are gorm's own.

// stampedEntity declares its timestamps with tags.
type stampedEntity struct {
	BaseEntity
	ID       int       `gorm:"primaryKey"`
	Name     string    `gorm:"column:name"`
	Made     time.Time `gorm:"column:made;autoCreateTime"`
	Changed  time.Time `gorm:"column:changed;autoUpdateTime"`
	MadeMs   int64     `gorm:"column:made_ms;autoCreateTime:milli"`
	Reviewed time.Time `gorm:"column:reviewed"`
}

func (stampedEntity) TableName() string { return "stamped" }

// conventionEntity declares them by name alone, as gorm.Model does.
type conventionEntity struct {
	BaseEntity
	ID        int `gorm:"primaryKey"`
	Name      string
	CreatedAt time.Time
	UpdatedAt *time.Time
}

func (conventionEntity) TableName() string { return "conventional" }

// optedOutEntity uses the names and refuses the behaviour.
type optedOutEntity struct {
	BaseEntity
	ID        int `gorm:"primaryKey"`
	Name      string
	CreatedAt time.Time `gorm:"autoCreateTime:false"`
	UpdatedAt time.Time `gorm:"autoUpdateTime:false"`
}

func (optedOutEntity) TableName() string { return "opted_out" }

// serverStampedEntity leaves its times to the server: gorm will not write either field.
type serverStampedEntity struct {
	BaseEntity
	ID        int `gorm:"primaryKey"`
	Name      string
	CreatedAt time.Time `gorm:"->"`
	UpdatedAt time.Time `gorm:"->"`
}

func (serverStampedEntity) TableName() string { return "server_stamped" }

// hookStampedEntity sets its own times in hooks, as applications did before the ORM did it.
type hookStampedEntity struct {
	BaseEntity
	ID        int `gorm:"primaryKey"`
	Name      string
	CreatedAt time.Time
	UpdatedAt time.Time
}

func (hookStampedEntity) TableName() string { return "hook_stamped" }

var hookTime = time.Date(2020, 2, 2, 2, 2, 2, 0, time.UTC)

func (h *hookStampedEntity) BeforeCreate(*gorm.DB) error {
	h.CreatedAt, h.UpdatedAt = hookTime, hookTime
	return nil
}

func (h *hookStampedEntity) BeforeUpdate(*gorm.DB) error {
	h.UpdatedAt = hookTime
	return nil
}

// holdClock makes the ORM's clock return at for the length of the test.
func holdClock(t *testing.T, at time.Time) {
	t.Helper()
	previous := clock
	clock = func() time.Time { return at }
	t.Cleanup(func() { clock = previous })
}

// captureInsert runs a create and returns the INSERT's columns with their values.
func captureInsert[T EntityWithMeta](t *testing.T, entity T) map[string]interface{} {
	t.Helper()

	mockDS := NewMockDataSource()
	var captured *dbCore.Query
	mockDS.session.executor.queryOneFunc = func(_ context.Context, q dbCore.IQueryBuilder, dest interface{}) dbCore.QueryResult {
		captured = q.Build()
		if row, ok := dest.(*map[string]interface{}); ok {
			*row = map[string]interface{}{"id": int64(7)}
		}
		return dbCore.QueryResult{RowsAffected: 1, Found: true}
	}

	require.NoError(t, New[T](mockDS.session).Create(entity))
	require.NotNil(t, captured, "no statement reached the executor")
	require.NotNil(t, captured.Insert, "the statement that reached the executor was not an INSERT")
	require.Len(t, captured.Insert.Values, 1)

	written := make(map[string]interface{}, len(captured.Insert.Columns))
	for i, column := range captured.Insert.Columns {
		written[column] = captured.Insert.Values[0][i]
	}
	return written
}

// captureSet runs an update of a loaded entity and returns the UPDATE's SET list, or nil when
// no statement was sent.
func captureSet[T EntityWithMeta](t *testing.T, entity T, table string, dirty map[string]bool) map[string]interface{} {
	t.Helper()

	entity.SetMeta(&EntityMeta{
		TableName:     table,
		PrimaryKey:    "id",
		IsLoaded:      true,
		LoadedColumns: make(map[string]bool),
		DirtyColumns:  dirty,
	})

	mockDS := NewMockDataSource()
	var captured *dbCore.Query
	mockDS.session.executor.execFunc = func(_ context.Context, q dbCore.IQueryBuilder) dbCore.QueryResult {
		captured = q.Build()
		return dbCore.QueryResult{RowsAffected: 1}
	}

	require.NoError(t, New[T](mockDS.session).Update(entity))
	if captured == nil {
		return nil
	}
	require.NotNil(t, captured.Update, "the statement that reached the executor was not an UPDATE")
	return captured.Update.Values
}

// TestCreateStampsZeroAutoTimeFields is the defect itself: both columns used to be written as
// the zero time.
func TestCreateStampsZeroAutoTimeFields(t *testing.T) {
	now := time.Date(2026, 12, 2, 10, 30, 0, 123456789, time.UTC)
	holdClock(t, now)

	entity := &stampedEntity{Name: "new"}
	written := captureInsert(t, entity)

	assert.Equal(t, now, written["made"], "an autoCreateTime column is written as now")
	assert.Equal(t, now, written["changed"], "an autoUpdateTime column is written as now on create too")
	assert.Equal(t, now.UnixMilli(), written["made_ms"], "an integer field takes the unit its tag asks for")
	assert.Equal(t, time.Time{}, written["reviewed"], "a time field with neither tag is not touched")

	assert.Equal(t, now, entity.Made, "the entity holds the time its row was given")
	assert.Equal(t, now, entity.Changed)
	assert.Equal(t, now.UnixMilli(), entity.MadeMs)
}

// TestCreateKeepsATimeTheCallerSet: an import, or a backfill, writes the time it was given.
func TestCreateKeepsATimeTheCallerSet(t *testing.T) {
	holdClock(t, time.Date(2026, 12, 2, 10, 30, 0, 0, time.UTC))
	earlier := time.Date(2019, 5, 6, 7, 8, 9, 0, time.UTC)

	entity := &stampedEntity{Name: "imported", Made: earlier, Changed: earlier, MadeMs: 42}
	written := captureInsert(t, entity)

	assert.Equal(t, earlier, written["made"])
	assert.Equal(t, earlier, written["changed"])
	assert.Equal(t, int64(42), written["made_ms"])
}

// TestCreateStampsTheConventionalNames: CreatedAt and UpdatedAt need no tag, as in gorm, and
// a pointer field is filled as a value one is.
func TestCreateStampsTheConventionalNames(t *testing.T) {
	now := time.Date(2026, 12, 2, 10, 30, 0, 0, time.UTC)
	holdClock(t, now)

	entity := &conventionEntity{Name: "new"}
	written := captureInsert(t, entity)

	assert.Equal(t, now, written["created_at"])
	require.NotNil(t, entity.UpdatedAt)
	assert.Equal(t, now, *entity.UpdatedAt)
	assert.Equal(t, entity.UpdatedAt, written["updated_at"])
}

// TestCreateKeepsATimeItsHookSet: applications set these fields in BeforeCreate while the ORM
// did not, and those values must win, so the stamp comes after the hooks.
func TestCreateKeepsATimeItsHookSet(t *testing.T) {
	holdClock(t, time.Date(2026, 12, 2, 10, 30, 0, 0, time.UTC))

	written := captureInsert(t, &hookStampedEntity{Name: "new"})

	assert.Equal(t, hookTime, written["created_at"])
	assert.Equal(t, hookTime, written["updated_at"])
}

// TestCreateLeavesAnOptedOutFieldAlone: autoCreateTime:false is gorm's way to keep the name
// without the behaviour.
func TestCreateLeavesAnOptedOutFieldAlone(t *testing.T) {
	holdClock(t, time.Date(2026, 12, 2, 10, 30, 0, 0, time.UTC))

	written := captureInsert(t, &optedOutEntity{Name: "new"})

	assert.Equal(t, time.Time{}, written["created_at"])
	assert.Equal(t, time.Time{}, written["updated_at"])
}

// TestCreateLeavesAServerStampedFieldAlone: a column gorm will not write is not in the INSERT,
// so setting the field would only make the entity disagree with its row.
func TestCreateLeavesAServerStampedFieldAlone(t *testing.T) {
	holdClock(t, time.Date(2026, 12, 2, 10, 30, 0, 0, time.UTC))

	entity := &serverStampedEntity{Name: "new"}
	written := captureInsert(t, entity)

	assert.NotContains(t, written, "created_at")
	assert.NotContains(t, written, "updated_at")
	assert.True(t, entity.CreatedAt.IsZero())
	assert.True(t, entity.UpdatedAt.IsZero())
}

// TestUpdateMovesTheUpdateTimeAndLeavesTheCreateTime is the other half of the defect.
func TestUpdateMovesTheUpdateTimeAndLeavesTheCreateTime(t *testing.T) {
	now := time.Date(2026, 12, 2, 10, 30, 0, 0, time.UTC)
	holdClock(t, now)
	earlier := time.Date(2019, 5, 6, 7, 8, 9, 0, time.UTC)

	entity := &stampedEntity{ID: 1, Name: "renamed", Made: earlier, Changed: earlier, MadeMs: 42}
	set := captureSet(t, entity, "stamped", nil)

	assert.Equal(t, now, set["changed"])
	assert.Equal(t, earlier, set["made"], "the create time is written back as it was")
	assert.Equal(t, int64(42), set["made_ms"])
	assert.Equal(t, now, entity.Changed, "the entity holds the time its row was given")
	assert.Equal(t, earlier, entity.Made)
}

// TestUpdateMovesTheUpdateTimeUnderADirtySetThatDoesNotNameIt: a row whose name changed has
// been updated, whether or not the caller thought to say so.
func TestUpdateMovesTheUpdateTimeUnderADirtySetThatDoesNotNameIt(t *testing.T) {
	now := time.Date(2026, 12, 2, 10, 30, 0, 0, time.UTC)
	holdClock(t, now)
	earlier := time.Date(2019, 5, 6, 7, 8, 9, 0, time.UTC)

	entity := &stampedEntity{ID: 1, Name: "renamed", Made: earlier, Changed: earlier}
	set := captureSet(t, entity, "stamped", map[string]bool{"name": true})

	assert.Equal(t, map[string]interface{}{"name": "renamed", "changed": now}, set)
}

// TestAnUpdateThatWritesNothingDoesNotMoveTheUpdateTime: no statement is sent, so the entity's
// copy must not move either.
func TestAnUpdateThatWritesNothingDoesNotMoveTheUpdateTime(t *testing.T) {
	holdClock(t, time.Date(2026, 12, 2, 10, 30, 0, 0, time.UTC))
	earlier := time.Date(2019, 5, 6, 7, 8, 9, 0, time.UTC)

	entity := &stampedEntity{ID: 1, Name: "same", Made: earlier, Changed: earlier}
	set := captureSet(t, entity, "stamped", map[string]bool{"no_such_column": true})

	assert.Nil(t, set, "no statement should have been sent")
	assert.Equal(t, earlier, entity.Changed)
}

// TestUpdateOverridesATimeItsHookSet: on update gorm writes now whatever the field holds, so
// a BeforeUpdate hook left over from before is harmless rather than authoritative.
func TestUpdateOverridesATimeItsHookSet(t *testing.T) {
	now := time.Date(2026, 12, 2, 10, 30, 0, 0, time.UTC)
	holdClock(t, now)

	entity := &hookStampedEntity{ID: 1, Name: "renamed", CreatedAt: hookTime}
	set := captureSet(t, entity, "hook_stamped", nil)

	assert.Equal(t, now, set["updated_at"])
	assert.Equal(t, hookTime, set["created_at"])
}

// TestUpdateLeavesOptedOutAndServerStampedFieldsAlone.
func TestUpdateLeavesOptedOutAndServerStampedFieldsAlone(t *testing.T) {
	holdClock(t, time.Date(2026, 12, 2, 10, 30, 0, 0, time.UTC))
	earlier := time.Date(2019, 5, 6, 7, 8, 9, 0, time.UTC)

	optedOut := &optedOutEntity{ID: 1, Name: "renamed", UpdatedAt: earlier}
	assert.Equal(t, earlier, captureSet(t, optedOut, "opted_out", nil)["updated_at"])

	serverStamped := &serverStampedEntity{ID: 1, Name: "renamed", UpdatedAt: earlier}
	set := captureSet(t, serverStamped, "server_stamped", nil)
	assert.NotContains(t, set, "updated_at")
	assert.Equal(t, earlier, serverStamped.UpdatedAt)
}
