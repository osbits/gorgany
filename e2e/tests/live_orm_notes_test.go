//go:build livedb

package e2e

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/osbits/gorgany/v2/db/orm"
	dbCore "github.com/osbits/gorgany/v2/db/sql/core"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// What the ORM knows about a row it did not read, and what it still knows after a transaction that
// was rolled back, or whose end it was not told.

type noteTag struct {
	orm.BaseEntity
	ID        int64
	Name      string `gorm:"size:50"`
	Color     string `gorm:"size:50"`
	DeletedAt gorm.DeletedAt
	Orders    []*noteOrder `gorm:"many2many:note_order_tags;"`
}

type noteCustomer struct {
	orm.BaseEntity
	ID   int64
	Name string `gorm:"size:50"`
	City string `gorm:"size:50"`
}

type noteOrder struct {
	orm.BaseEntity
	ID         int64
	Note       string `gorm:"size:50"`
	CustomerID *int64
	Customer   *noteCustomer
	Tags       []*noteTag  `gorm:"many2many:note_order_tags;"`
	Items      []*noteItem `gorm:"foreignKey:OrderID"`
	Lines      []*noteLine `gorm:"foreignKey:OrderID"`
}

type noteItem struct {
	orm.BaseEntity
	ID      int64
	OrderID int64
	Name    string `gorm:"size:50"`
}

// noteLine has the key of its order in its own.
type noteLine struct {
	orm.BaseEntity
	OrderID int64  `gorm:"primaryKey;autoIncrement:false"`
	LineNo  int64  `gorm:"primaryKey;autoIncrement:false"`
	Text    string `gorm:"size:50"`
}

// noteRemark is about one line, by both parts of its key.
type noteRemark struct {
	orm.BaseEntity
	ID         int64
	LineOrder  int64
	LineNumber int64
	Line       *noteLine `gorm:"foreignKey:LineOrder,LineNumber;references:OrderID,LineNo"`
}

type noteMember struct {
	orm.BaseEntity
	ID     int64
	Name   string `gorm:"size:50"`
	BossID *int64
	Boss   *noteMember
	Peers  []*noteMember `gorm:"many2many:note_peers;joinForeignKey:member_id;joinReferences:peer_id"`
}

// onNotes runs test on every engine, with two customers, tags red, blue and green, and order 1 with
// all three, two items and two lines.
func onNotes(t *testing.T, test func(t *testing.T, engine ormEngine, g *gorm.DB, s dbCore.ISession)) {
	models := []any{&noteCustomer{}, &noteTag{}, &noteOrder{}, &noteItem{}, &noteLine{}, &noteRemark{}, &noteMember{}}
	for _, engine := range ormEngines(t) {
		t.Run(engine.name, func(t *testing.T) {
			g := gormOf(t, engine.ds)
			drop := func() {
				assert.NoError(t, g.Migrator().DropTable(append([]any{"note_order_tags", "note_peers"}, models...)...))
			}
			drop()
			t.Cleanup(drop)
			require.NoError(t, g.AutoMigrate(models...))
			s, err := engine.ds.NewSession()
			require.NoError(t, err)
			t.Cleanup(func() { assert.NoError(t, s.Close()) })
			require.NoError(t, orm.New[*noteCustomer](s).Create(&noteCustomer{Name: "ann", City: "rome"}))
			require.NoError(t, orm.New[*noteCustomer](s).Create(&noteCustomer{Name: "bob", City: "bern"}))
			require.NoError(t, orm.New[*noteOrder](s).Create(&noteOrder{Note: "one",
				Tags:  []*noteTag{{Name: "red", Color: "r"}, {Name: "blue", Color: "b"}, {Name: "green", Color: "g"}},
				Items: []*noteItem{{Name: "x"}, {Name: "y"}}, Lines: []*noteLine{{LineNo: 1, Text: "p"}, {LineNo: 2, Text: "q"}}}))
			test(t, engine, g, s)
		})
	}
}

// inOwnTransaction runs fn the way an application did before orm.Transaction, with a session of its
// own around the IDBTransaction.
func inOwnTransaction(s dbCore.ISession, fn func(s dbCore.ISession) error) error {
	return s.Transaction(context.Background(), func(tx dbCore.IDBTransaction) error { return fn(ownTransaction{s, tx}) })
}

type ownTransaction struct {
	dbCore.ISession
	tx dbCore.IDBTransaction
}

func (o ownTransaction) Executor() dbCore.IQueryExecutor { return o.tx }
func (o ownTransaction) Query() dbCore.IQueryBuilder     { return o.tx.Query() }

// otherSource is s as a session of another datasource, a replica.
type otherSource struct {
	dbCore.ISession
	source *struct{ dbCore.IDataSource }
}

func (o otherSource) DataSource() dbCore.IDataSource { return o.source }

func elsewhere(s dbCore.ISession) dbCore.ISession {
	return otherSource{s, &struct{ dbCore.IDataSource }{s.DataSource()}}
}

var errNo = errors.New("no")

func inTransaction(s dbCore.ISession, fn func(s dbCore.ISession) error) error {
	return orm.Transaction(context.Background(), s, fn)
}

func tagsOf(t *testing.T, g *gorm.DB, order int64) (ids []int64) {
	t.Helper()
	require.NoError(t, g.Raw("SELECT note_tag_id FROM note_order_tags WHERE note_order_id = ? ORDER BY note_tag_id", order).Scan(&ids).Error)
	return ids
}

// TestARowNamedByItsKeyKeepsWhatItHolds: the columns the caller did not set are not known to be
// empty. A retry after a rollback wrote them.
func TestARowNamedByItsKeyKeepsWhatItHolds(t *testing.T) {
	onNotes(t, func(t *testing.T, _ ormEngine, g *gorm.DB, s dbCore.ISession) {
		tag := func() string {
			return scalar[string](t, g, "SELECT CONCAT(name, '/', color) FROM note_tags WHERE id = 2")
		}
		customer := func() string {
			return scalar[string](t, g, "SELECT CONCAT(name, '/', city) FROM note_customers WHERE id = 1")
		}
		for name, run := range map[string]func(dbCore.ISession, func(dbCore.ISession) error) error{
			"orm.Transaction": inTransaction, "an own one": inOwnTransaction,
		} {
			for _, outcome := range []error{errNo, nil} {
				order := &noteOrder{Note: name, Customer: &noteCustomer{ID: 1}, Tags: []*noteTag{{ID: 2}}}
				err := run(s, func(tx dbCore.ISession) error {
					require.NoError(t, orm.New[*noteOrder](tx).Save(order))
					return outcome
				})
				require.ErrorIs(t, err, outcome)
				if name == "an own one" && outcome != nil {
					order.ID = 0 // which the ORM cannot know to do here
					require.NoError(t, orm.New[*noteOrder](s).Create(order))
				}
				require.NoError(t, orm.New[*noteOrder](s).Save(order))
				require.NoError(t, orm.New[*noteOrder](s).Save(order))
				assert.Equal(t, "blue/b", tag(), "%s, %v", name, outcome)
				assert.Equal(t, "ann/rome", customer(), "%s, %v", name, outcome)
				assert.Equal(t, []int64{2}, tagsOf(t, g, order.ID), "%s, %v", name, outcome)
			}
		}

		order := &noteOrder{Customer: &noteCustomer{ID: 1}, Tags: []*noteTag{{ID: 2}}}
		require.NoError(t, orm.New[*noteOrder](s).Save(order))
		order.Customer.City, order.Tags[0].Color = "oslo", "c"
		require.NoError(t, orm.New[*noteOrder](s).Save(order))
		assert.Equal(t, "ann/oslo", customer(), "what is changed on it is written, and nothing else")
		assert.Equal(t, "blue/c", tag())
	})
}

// TestARetryLeavesTheLinksItDoesNotKnow: after a rollback, the slice was taken for the whole relation.
func TestARetryLeavesTheLinksItDoesNotKnow(t *testing.T) {
	onNotes(t, func(t *testing.T, _ ormEngine, g *gorm.DB, s dbCore.ISession) {
		read := func(ids ...any) *noteOrder {
			all, err := orm.New[*noteOrder](s).PreloadWithCondition(map[string]any{
				"Tags": &dbCore.InCondition{Field: "id", Values: ids}})
			require.NoError(t, err)
			require.Len(t, all[0].Tags, len(ids))
			return all[0]
		}
		save := func(s dbCore.ISession, order *noteOrder) { require.NoError(t, orm.New[*noteOrder](s).Save(order)) }
		for name, run := range map[string]func(dbCore.ISession, func(dbCore.ISession) error) error{
			"orm.Transaction": inTransaction, "an own one": inOwnTransaction,
		} {
			for _, outcome := range []error{errNo, nil} {
				order := read(1)
				require.ErrorIs(t, run(s, func(tx dbCore.ISession) error { save(tx, order); return outcome }), outcome)
				save(s, order)
				assert.Equal(t, []int64{1, 2, 3}, tagsOf(t, g, 1), "%s, %v", name, outcome)

				order = read(1, 2)
				order.Tags = order.Tags[1:]
				require.ErrorIs(t, run(s, func(tx dbCore.ISession) error { save(tx, order); save(tx, order); return outcome }), outcome)
				save(s, order)
				assert.Equal(t, []int64{2, 3}, tagsOf(t, g, 1), "%s, %v: one that was removed is", name, outcome)

				order.Tags = append(order.Tags, &noteTag{ID: 1})
				require.ErrorIs(t, run(s, func(tx dbCore.ISession) error { save(tx, order); return outcome }), outcome)
				save(s, order)
				assert.Equal(t, []int64{1, 2, 3}, tagsOf(t, g, 1), "%s, %v: and one that was added", name, outcome)
			}
		}
	})
}

// TestARollbackTakesBackWhatTheORMSet: the entity went on with the key, the version and the mark of
// a transaction that never was.
func TestARollbackTakesBackWhatTheORMSet(t *testing.T) {
	onNotes(t, func(t *testing.T, engine ormEngine, g *gorm.DB, s dbCore.ISession) {
		tags, items := orm.New[*noteTag](s), orm.New[*noteItem](s)
		tag, err := tags.Find(1)
		require.NoError(t, err)
		require.ErrorIs(t, inTransaction(s, func(tx dbCore.ISession) error {
			require.NoError(t, orm.New[*noteTag](tx).Delete(tag))
			assert.True(t, tag.DeletedAt.Valid)
			return errNo
		}), errNo)
		tag.Color = "new"
		require.NoError(t, tags.Save(tag))
		assert.EqualValues(t, 1, scalar[int64](t, g, "SELECT COUNT(*) FROM note_tags WHERE id = 1 AND deleted_at IS NULL AND color = 'new'"))

		item, err := items.Find(1)
		require.NoError(t, err)
		order := &noteOrder{Items: []*noteItem{item}, Tags: []*noteTag{tag}}
		require.ErrorIs(t, inTransaction(s, func(tx dbCore.ISession) error {
			require.NoError(t, orm.New[*noteOrder](tx).Save(order))
			assert.Equal(t, order.ID, item.OrderID)
			return errNo
		}), errNo)
		assert.EqualValues(t, 1, item.OrderID)
		require.NoError(t, items.Save(item))
		assert.EqualValues(t, 1, scalar[int64](t, g, "SELECT order_id FROM note_items WHERE id = 1"))
		require.NoError(t, orm.New[*noteOrder](s).Save(order))
		assert.Equal(t, order.ID, scalar[int64](t, g, "SELECT order_id FROM note_items WHERE id = 1"))

		held, err := orm.New[*noteOrder](s).Find(1)
		require.NoError(t, err)
		held.Customer = &noteCustomer{ID: 2}
		require.NoError(t, orm.New[*noteOrder](s).Save(held))
		held.Customer = &noteCustomer{ID: 1}
		require.ErrorIs(t, inTransaction(s, func(tx dbCore.ISession) error {
			require.NoError(t, orm.New[*noteOrder](tx).Save(held))
			return errNo
		}), errNo)
		require.NoError(t, orm.New[*noteOrder](s).Save(held))
		assert.EqualValues(t, 1, scalar[int64](t, g, "SELECT customer_id FROM note_orders WHERE id = 1"), "the retry links the customer")

		var found *noteCustomer
		require.ErrorIs(t, inTransaction(s, func(tx dbCore.ISession) error {
			customer := &noteCustomer{Name: "cat"}
			require.NoError(t, orm.New[*noteCustomer](tx).Create(customer))
			found, err = orm.New[*noteCustomer](tx).Find(customer.ID)
			require.NoError(t, err)
			return errNo
		}), errNo)
		if engine.name != "sqlserver" { // which takes no value for an IDENTITY column
			dangling := &noteOrder{Customer: found}
			require.NoError(t, orm.New[*noteOrder](s).Save(dangling))
			assert.Equal(t, "cat", scalar[string](t, g, "SELECT c.name FROM note_customers c JOIN note_orders o ON o.customer_id = c.id WHERE o.id = ?", dangling.ID))
		} else {
			assert.Error(t, orm.New[*noteOrder](s).Save(&noteOrder{Customer: found}))
		}
	})
}

// TestARowversionIsTakenBack: the retry was guarded with the version of the rollback, and conflicted
// though nobody else had written.
func TestARowversionIsTakenBack(t *testing.T) {
	type noteVersion struct {
		orm.BaseEntity
		ID      int64
		Name    string
		Version []byte `gorm:"->" grgorm:"readback"`
	}
	for _, engine := range ormEngines(t) {
		if engine.name != "sqlserver" {
			continue
		}
		g := gormOf(t, engine.ds)
		require.NoError(t, g.Exec("DROP TABLE IF EXISTS note_versions; CREATE TABLE note_versions (id BIGINT IDENTITY PRIMARY KEY, name NVARCHAR(50), version ROWVERSION)").Error)
		t.Cleanup(func() { assert.NoError(t, g.Exec("DROP TABLE note_versions").Error) })
		s, err := engine.ds.NewSession()
		require.NoError(t, err)
		t.Cleanup(func() { assert.NoError(t, s.Close()) })
		entity := &noteVersion{Name: "a"}
		require.NoError(t, orm.New[*noteVersion](s).Create(entity))
		entity.Name = "b"
		save := func(s dbCore.ISession) error {
			entity.GetMeta().UpdateGuard = []dbCore.Condition{&dbCore.BinaryCondition{Left: "version", Operator: "=", Right: entity.Version}}
			return orm.New[*noteVersion](s).Save(entity)
		}
		require.ErrorIs(t, inTransaction(s, func(tx dbCore.ISession) error {
			require.NoError(t, save(tx))
			require.NoError(t, save(tx))
			return errNo
		}), errNo)
		require.NoError(t, save(s))
		assert.Equal(t, "b", scalar[string](t, g, "SELECT name FROM note_versions"))
	}
}

// TestWhatAnotherDatasourceReadIsNotWrittenHere: a replica may be behind, and in a database that is
// copied to, the key may be another row's.
func TestWhatAnotherDatasourceReadIsNotWrittenHere(t *testing.T) {
	onNotes(t, func(t *testing.T, _ ormEngine, g *gorm.DB, s dbCore.ISession) {
		read := func() *noteOrder {
			all, err := orm.New[*noteOrder](elsewhere(s)).PreloadWith("Tags", "Items")
			require.NoError(t, err)
			for _, order := range all {
				if order.ID == 1 {
					return order
				}
			}
			t.Fatal("no order 1")
			return nil
		}
		order := read()
		require.NoError(t, g.Exec("UPDATE note_tags SET name = 'renamed' WHERE id = 2").Error)
		require.NoError(t, g.Exec("UPDATE note_items SET name = 'renamed' WHERE id = 2").Error)
		order.Note, order.Tags[0].Color, order.Items[0].Name = "changed", "changed", "changed"
		require.NoError(t, orm.New[*noteOrder](s).Save(order))
		require.NoError(t, orm.New[*noteOrder](s).Save(order))
		assert.Equal(t, []string{"changed", "renamed", "changed", "renamed"}, scalar[[]string](t, g,
			"SELECT color FROM note_tags WHERE id = 1 UNION ALL SELECT name FROM note_tags WHERE id = 2 "+
				"UNION ALL SELECT name FROM note_items WHERE id = 1 UNION ALL SELECT name FROM note_items WHERE id = 2"))
		assert.Equal(t, []int64{1, 2, 3}, tagsOf(t, g, 1))

		customer, err := orm.New[*noteCustomer](elsewhere(s)).Find(1)
		require.NoError(t, err)
		require.NoError(t, g.Exec("UPDATE note_customers SET city = 'moved' WHERE id = 1").Error)
		customer.Name = "changed"
		require.NoError(t, orm.New[*noteOrder](s).Save(&noteOrder{Customer: customer}))
		assert.Equal(t, "changed/moved", scalar[string](t, g, "SELECT CONCAT(name, '/', city) FROM note_customers WHERE id = 1"),
			"what is changed is written, and not the rest")

		held := read()
		held.GetMeta().DirtyColumns = map[string]bool{"note": true}
		require.NoError(t, orm.New[*noteOrder](s).Save(held))
		held.GetMeta().DirtyColumns = nil
		held.Items = append(held.Items, &noteItem{Name: "added"})
		tag := &noteTag{Name: "holder"}
		tag.Orders = []*noteOrder{held}
		require.NoError(t, orm.New[*noteTag](s).Save(tag))
		assert.EqualValues(t, 1, scalar[int64](t, g, "SELECT COUNT(*) FROM note_items WHERE name = 'added' AND order_id = 1"),
			"its relations are saved, since it was read")

		items, err := orm.New[*noteItem](elsewhere(s)).AllByQuery(s.Query().Eq("name", "added"))
		require.NoError(t, err)
		taker := &noteOrder{Note: "taker", Items: items}
		require.NoError(t, orm.New[*noteOrder](s).Save(taker), "an item can be given to a new order")
		assert.Equal(t, taker.ID, scalar[int64](t, g, "SELECT order_id FROM note_items WHERE name = 'added'"))

		local, err := orm.New[*noteOrder](s).Find(taker.ID)
		require.NoError(t, err)
		items, err = orm.New[*noteItem](elsewhere(s)).AllByQuery(s.Query().Eq("name", "added"))
		require.NoError(t, err)
		local.ID, local.Items = 0, items
		require.NoError(t, orm.New[*noteOrder](s).Create(local), "and to a copy of one that is of here")
		assert.Equal(t, local.ID, scalar[int64](t, g, "SELECT order_id FROM note_items WHERE name = 'added'"))

		items, err = orm.New[*noteItem](elsewhere(s)).AllByQuery(s.Query().Eq("name", "added"))
		require.NoError(t, err)
		items[0].Name = "taken over"
		require.NoError(t, g.Exec("UPDATE note_items SET order_id = 1 WHERE name = 'added'").Error)
		for _, owner := range []*noteOrder{{Items: items}, read()} {
			owner.Items = items
			if owner.ID == 1 {
				require.NoError(t, g.Exec("UPDATE note_items SET order_id = ? WHERE name = 'added'", taker.ID).Error)
			}
			for range 3 {
				assert.ErrorContains(t, orm.New[*noteOrder](s).Save(owner), "belongs to a different one")
			}
		}
		items, err = orm.New[*noteItem](elsewhere(s)).AllByQuery(s.Query().Eq("name", "added"))
		require.NoError(t, err)
		byHand := read()
		items[0].OrderID, byHand.Items = byHand.ID, items
		require.NoError(t, g.Exec("UPDATE note_items SET order_id = ? WHERE name = 'added'", local.ID).Error)
		assert.ErrorContains(t, orm.New[*noteOrder](s).Save(byHand), "belongs to a different one")
		require.NoError(t, g.Exec("UPDATE note_items SET order_id = ? WHERE name = 'added'", taker.ID).Error)
		assert.Equal(t, taker.ID, scalar[int64](t, g, "SELECT order_id FROM note_items WHERE name = 'added'"),
			"the row with that key here is of another order")

		items, err = orm.New[*noteItem](elsewhere(s)).AllByQuery(s.Query().Eq("name", "added"))
		require.NoError(t, err)
		items[0].OrderID = 0
		receiver := &noteOrder{Items: items}
		require.NoError(t, orm.New[*noteOrder](s).Save(receiver), "it still has the owner that was read")
		assert.Equal(t, receiver.ID, scalar[int64](t, g, "SELECT order_id FROM note_items WHERE name = 'added'"))

		copied := read()
		copied.ID, copied.Tags = 0, nil
		assert.Error(t, orm.New[*noteOrder](s).Create(copied), "item 1 is there, and may be another one")
		assert.EqualValues(t, 2, scalar[int64](t, g, "SELECT COUNT(*) FROM note_items WHERE order_id = 1"))
	})
}

// TestACopyTakesTheRowsWithItsKeyAlong: they were read, so the copy was stored and the lines refused.
func TestACopyTakesTheRowsWithItsKeyAlong(t *testing.T) {
	onNotes(t, func(t *testing.T, _ ormEngine, g *gorm.DB, s dbCore.ISession) {
		orders := orm.New[*noteOrder](s)
		all, err := orders.PreloadWith("Lines")
		require.NoError(t, err)
		order := all[0]
		order.ID = 0
		create := func(s dbCore.ISession) { require.NoError(t, orm.New[*noteOrder](s).Create(order)) }
		require.ErrorIs(t, inTransaction(s, func(tx dbCore.ISession) error { create(tx); return errNo }), errNo)
		create(s)
		lines := func(id int64) int64 {
			return scalar[int64](t, g, "SELECT COUNT(*) FROM note_lines WHERE order_id = ?", id)
		}
		assert.EqualValues(t, 2, lines(order.ID))
		assert.EqualValues(t, 2, lines(1), "the original has its own")

		other := &noteOrder{Note: "other"}
		require.NoError(t, orders.Create(other))
		other.Note, other.Lines = "changed", order.Lines
		assert.ErrorContains(t, orders.Save(other), `primary key column "order_id"`)
		assert.Equal(t, "other", scalar[string](t, g, "SELECT note FROM note_orders WHERE id = ?", other.ID), "refused before anything is written")
	})
}

// TestLinksThatLeadToMoreLinks: d is reached only by a link that waited, and has one that waits.
func TestLinksThatLeadToMoreLinks(t *testing.T) {
	onNotes(t, func(t *testing.T, _ ormEngine, g *gorm.DB, s dbCore.ISession) {
		people := func() (a, b, c, d *noteMember) {
			a, b, c, d = &noteMember{Name: "a"}, &noteMember{Name: "b"}, &noteMember{Name: "c"}, &noteMember{Name: "d"}
			a.Boss, b.Peers, c.Boss = b, []*noteMember{a, c}, d
			return a, b, c, d
		}
		a, _, c, d := people()
		d.Boss = c
		require.NoError(t, orm.New[*noteMember](s).Save(a))
		assert.Equal(t, c.ID, scalar[int64](t, g, "SELECT boss_id FROM note_members WHERE id = ?", d.ID))

		a, b, c, d := people()
		d.Peers = []*noteMember{c}
		require.NoError(t, orm.New[*noteMember](s).Save(a))
		assert.EqualValues(t, 2, scalar[int64](t, g, "SELECT COUNT(*) FROM note_peers WHERE member_id = ?", b.ID))
		assert.Equal(t, c.ID, scalar[int64](t, g, "SELECT peer_id FROM note_peers WHERE member_id = ?", d.ID))
	})
}

// TestSaveRelationsOfWhatWasNotLoaded: it ran for ever.
func TestSaveRelationsOfWhatWasNotLoaded(t *testing.T) {
	onNotes(t, func(t *testing.T, _ ormEngine, g *gorm.DB, s dbCore.ISession) {
		one, two := &noteMember{Name: "one"}, &noteMember{Name: "two"}
		require.NoError(t, orm.New[*noteMember](s).Save(one))
		named := &noteMember{ID: one.ID, Boss: two}
		two.Peers = []*noteMember{named}
		require.NoError(t, orm.New[*noteMember](s).SaveRelations(named))
		assert.Equal(t, two.ID, scalar[int64](t, g, "SELECT boss_id FROM note_members WHERE id = ?", one.ID))
		assert.Equal(t, one.ID, scalar[int64](t, g, "SELECT peer_id FROM note_peers WHERE member_id = ?", two.ID))
	})
}

// wrapped is a session as a logging layer passes it on.
type wrapped struct{ dbCore.ISession }

// logged is one whose statements go through an executor of the application's.
type logged struct{ dbCore.ISession }

type loggingExecutor struct {
	dbCore.IQueryExecutor
	seen []string //nolint:unused // which makes it a value that cannot be compared
}

// ExecInsert is what MySQL needs of an executor to report a generated key.
func (l loggingExecutor) ExecInsert(ctx context.Context, query dbCore.IQueryBuilder) dbCore.InsertResult {
	return l.IQueryExecutor.(dbCore.LastInsertIDExecutor).ExecInsert(ctx, query)
}

func (l logged) Executor() dbCore.IQueryExecutor {
	return loggingExecutor{IQueryExecutor: l.ISession.Executor()}
}

// joining is one whose Transaction is part of the one that is open.
type joining struct{ ownTransaction }

func (j joining) Transaction(_ context.Context, fn func(dbCore.IDBTransaction) error) error {
	return fn(j.tx)
}

// savepoint is one that takes back its part of the transaction that is open.
type savepoint struct{ ownTransaction }

func (p savepoint) Transaction(ctx context.Context, fn func(dbCore.IDBTransaction) error) error {
	begin, back := "SAVEPOINT part", "ROLLBACK TO SAVEPOINT part"
	if p.tx.Query().Dialect().Name() == "sqlserver" {
		begin, back = "SAVE TRANSACTION part", "ROLLBACK TRANSACTION part"
	}
	if result := p.tx.ExecRaw(ctx, begin); result.Error != nil {
		return result.Error
	}
	err := fn(p.tx)
	if err != nil {
		if result := p.tx.ExecRaw(ctx, back); result.Error != nil {
			return result.Error
		}
	}
	return err
}

// auditing fails after the callback has returned, and before the commit.
type auditing struct{ dbCore.ISession }

func (a auditing) Transaction(ctx context.Context, fn func(dbCore.IDBTransaction) error) error {
	return a.ISession.Transaction(ctx, func(tx dbCore.IDBTransaction) error {
		if err := fn(tx); err != nil {
			return err
		}
		panic("no audit")
	})
}

// silent keeps the error to itself.
type silent struct{ dbCore.ISession }

func (q silent) Transaction(ctx context.Context, fn func(dbCore.IDBTransaction) error) error {
	_ = q.ISession.Transaction(ctx, fn)
	return nil
}

// retrying runs the callback again after an error.
type retrying struct{ dbCore.ISession }

func (r retrying) Transaction(ctx context.Context, fn func(dbCore.IDBTransaction) error) error {
	if err := r.ISession.Transaction(ctx, fn); err == nil {
		return nil
	}
	return r.ISession.Transaction(ctx, fn)
}

// TestATransactionIsRecognised through what an application puts around its session: the ORM took what
// was rolled back for stored, and the retry stored nothing and reported success.
func TestATransactionIsRecognised(t *testing.T) {
	onNotes(t, func(t *testing.T, _ ormEngine, g *gorm.DB, s dbCore.ISession) {
		stored := func(note string) int64 {
			return scalar[int64](t, g, "SELECT COUNT(*) FROM note_orders o JOIN note_items i ON i.order_id = o.id WHERE o.note = ?", note)
		}
		save := func(s dbCore.ISession, order *noteOrder) { require.NoError(t, orm.New[*noteOrder](s).Save(order)) }
		for name, within := range map[string]func(tx dbCore.ISession, order *noteOrder){
			"wrapped": func(tx dbCore.ISession, order *noteOrder) { save(wrapped{tx}, order) },
			"logged":  func(tx dbCore.ISession, order *noteOrder) { save(logged{wrapped{tx}}, order) },
			"nested": func(tx dbCore.ISession, order *noteOrder) {
				require.NoError(t, inTransaction(wrapped{tx}, func(tx dbCore.ISession) error { save(tx, order); return nil }))
			},
			"joined": func(tx dbCore.ISession, order *noteOrder) {
				own := joining{ownTransaction{s, tx.Executor().(dbCore.IDBTransaction)}}
				require.NoError(t, inTransaction(own, func(tx dbCore.ISession) error { save(tx, order); return nil }))
			},
		} {
			order := &noteOrder{Note: name, Items: []*noteItem{{Name: "i"}}}
			require.ErrorIs(t, inTransaction(s, func(tx dbCore.ISession) error { within(tx, order); return errNo }), errNo)
			assert.Zero(t, order.ID, name)
			save(s, order)
			assert.EqualValues(t, 1, stored(name), name)
		}

		ownLogged := &noteOrder{Note: "logged, in one of its own", Items: []*noteItem{{Name: "i"}}}
		save(s, ownLogged)
		ownLogged.Items[0].Name = "changed"
		require.ErrorIs(t, inOwnTransaction(s, func(tx dbCore.ISession) error { save(logged{tx}, ownLogged); return errNo }), errNo)
		save(s, ownLogged)
		assert.EqualValues(t, 1, scalar[int64](t, g, "SELECT COUNT(*) FROM note_items WHERE order_id = ? AND name = 'changed'", ownLogged.ID),
			"it cannot know that this one was rolled back, so it writes the item again")

		attempts := 0
		order := &noteOrder{Note: "again", Items: []*noteItem{{Name: "i"}}}
		require.NoError(t, inTransaction(retrying{s}, func(tx dbCore.ISession) error {
			save(tx, order)
			if attempts++; attempts == 1 {
				return errNo
			}
			return nil
		}))
		assert.EqualValues(t, 1, stored("again"), "the second attempt stores what the first did not")

		changed, err := orm.New[*noteOrder](s).FirstByQuery(s.Query().Eq("note", "again"))
		require.NoError(t, err)
		require.ErrorIs(t, s.Transaction(context.Background(), func(tx dbCore.IDBTransaction) error {
			own := joining{ownTransaction{s, tx}}
			changed.Customer = &noteCustomer{ID: 1, City: "x"}
			require.NoError(t, inTransaction(own, func(tx dbCore.ISession) error { save(tx, changed); return nil }))
			return errNo
		}), errNo)
		save(s, changed)
		assert.EqualValues(t, 1, scalar[int64](t, g, "SELECT customer_id FROM note_orders WHERE id = ?", changed.ID),
			"one that joins a transaction of the application's own has not committed")

		failed := &noteOrder{Note: "joined and failed", Items: []*noteItem{{Name: "i"}}, Customer: &noteCustomer{City: "y"}}
		require.ErrorIs(t, s.Transaction(context.Background(), func(tx dbCore.IDBTransaction) error {
			own := joining{ownTransaction{s, tx}}
			return inTransaction(own, func(tx dbCore.ISession) error { save(tx, failed); return errNo })
		}), errNo)
		assert.Zero(t, failed.ID)
		save(s, failed)
		assert.EqualValues(t, 1, stored("joined and failed"))
		assert.NotZero(t, *failed.CustomerID)

		inPart := &noteOrder{Note: "savepoint", Items: []*noteItem{{Name: "i"}}}
		require.NoError(t, s.Transaction(context.Background(), func(tx dbCore.IDBTransaction) error {
			own := savepoint{ownTransaction{s, tx}}
			require.ErrorIs(t, inTransaction(own, func(tx dbCore.ISession) error { save(tx, inPart); return errNo }), errNo)
			require.NoError(t, inTransaction(own, func(tx dbCore.ISession) error { save(tx, inPart); return nil }))
			return nil
		}))
		assert.EqualValues(t, 1, stored("savepoint"), "saved again in the transaction around it")

		audited := &noteOrder{Note: "audited", Items: []*noteItem{{Name: "i"}}}
		assert.Panics(t, func() {
			_ = inTransaction(auditing{s}, func(tx dbCore.ISession) error { save(tx, audited); return nil })
		})
		save(s, audited)
		assert.EqualValues(t, 1, stored("audited"), "nothing was committed")

		swallowed := &noteOrder{Note: "swallowed"}
		require.NoError(t, inTransaction(silent{s}, func(tx dbCore.ISession) error { save(tx, swallowed); return errNo }))
		assert.Zero(t, swallowed.ID, "fn failed, whatever the session says")
	})
}

func TestAnEntityReadWithoutItsKeyIsNotLinked(t *testing.T) {
	onNotes(t, func(t *testing.T, _ ormEngine, g *gorm.DB, s dbCore.ISession) {
		customer, err := orm.New[*noteCustomer](s).RawQuery("SELECT name, city FROM note_customers WHERE id = 1")
		require.NoError(t, err)
		assert.ErrorContains(t, orm.New[*noteOrder](s).Save(&noteOrder{Customer: customer}), `"id"`)
		assert.EqualValues(t, 1, scalar[int64](t, g, "SELECT COUNT(*) FROM note_orders"))

		remarks := orm.New[*noteRemark](s)
		line, err := orm.New[*noteLine](s).RawQuery("SELECT order_id, text FROM note_lines WHERE line_no = 1")
		require.NoError(t, err)
		assert.ErrorContains(t, remarks.Save(&noteRemark{Line: line}), `"line_no"`, "there is no line 0")
		assert.ErrorContains(t, orm.New[*noteOrder](s).Save(&noteOrder{Lines: []*noteLine{line}}), `"line_no"`)
		line, err = orm.New[*noteLine](elsewhere(s)).RawQuery("SELECT order_id, text FROM note_lines WHERE line_no = 1")
		require.NoError(t, err)
		assert.ErrorContains(t, remarks.Save(&noteRemark{Line: line}), `"line_no"`)
		assert.EqualValues(t, 2, scalar[int64](t, g, "SELECT COUNT(*) FROM note_lines"))
		require.NoError(t, orm.New[*noteLine](s).Create(&noteLine{OrderID: 1, Text: "zero"}))
		line, err = orm.New[*noteLine](s).FirstByQuery(s.Query().Eq("line_no", 0))
		require.NoError(t, err)
		require.NoError(t, remarks.Save(&noteRemark{Line: line}))
		require.NoError(t, remarks.Save(&noteRemark{LineOrder: 1, LineNumber: 1, Line: line}))
		assert.Equal(t, []int64{0, 0}, scalar[[]int64](t, g, "SELECT line_number FROM note_remarks"))
	})
}

// TestALimitHoldsWhateverThePlan: with a statistic from when the table was small, Postgres ran the
// subquery that picks the rows once for each row of the table, and all of them were deleted.
func TestALimitHoldsWhateverThePlan(t *testing.T) {
	for _, engine := range ormEngines(t) {
		t.Run(engine.name, func(t *testing.T) {
			g := gormOf(t, engine.ds)
			s, err := engine.ds.NewSession()
			require.NoError(t, err)
			t.Cleanup(func() { assert.NoError(t, s.Close()) })
			require.NoError(t, g.Migrator().DropTable("note_queue"))
			t.Cleanup(func() { assert.NoError(t, g.Migrator().DropTable("note_queue")) })
			for name, write := range map[string]func() dbCore.IQueryBuilder{
				"delete":         func() dbCore.IQueryBuilder { return s.Query().Delete("note_queue") },
				"ordered delete": func() dbCore.IQueryBuilder { return s.Query().Delete("note_queue").OrderBy("id", "ASC") },
				"update":         func() dbCore.IQueryBuilder { return s.Query().Update("note_queue").Set("state", 1) },
			} {
				if name == "ordered delete" && engine.name == "sqlserver" {
					continue // refused there
				}
				for _, limit := range []int{1, 10} {
					require.NoError(t, g.Migrator().DropTable("note_queue"))
					require.NoError(t, g.Exec("CREATE TABLE note_queue (id INT PRIMARY KEY, state INT NOT NULL)").Error)
					require.NoError(t, g.Exec("INSERT INTO note_queue (id, state) VALUES (1, 0)").Error)
					if engine.name == "postgres" {
						require.NoError(t, g.Exec("ANALYZE note_queue").Error)
					}
					for id := 2; id <= 100; id++ {
						require.NoError(t, g.Exec("INSERT INTO note_queue (id, state) VALUES (?, 0)", id).Error)
					}
					ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
					res := s.Executor().Exec(ctx, write().Eq("state", 0).Limit(limit))
					cancel()
					require.NoError(t, res.Error, name)
					assert.EqualValues(t, limit, res.RowsAffected, name)
					assert.EqualValues(t, 100-limit, scalar[int64](t, g, "SELECT COUNT(*) FROM note_queue WHERE state = 0"), name)
				}
			}
		})
	}
}
