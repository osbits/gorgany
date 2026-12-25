//go:build livedb

package e2e

import (
	"context"
	"errors"
	"testing"

	"github.com/osbits/gorgany/v2/db/orm"
	dbCore "github.com/osbits/gorgany/v2/db/sql/core"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// The models of these tests are migrated by gorm, foreign key constraints included, so a row
// written before the one it refers to fails.

type relCustomer struct {
	orm.BaseEntity
	ID     int64
	Name   string      `gorm:"size:50"`
	Orders []*relOrder `gorm:"foreignKey:CustomerID"`
}

type relOrder struct {
	orm.BaseEntity
	ID         int64
	CustomerID *int64
	Customer   *relCustomer
	Label      string      `gorm:"size:50"`
	Invoice    *relInvoice `gorm:"foreignKey:OrderID"`
	Notes      []relNote   `gorm:"polymorphic:Owner"`
	Tags       []*relTag   `gorm:"many2many:rel_order_tags;"`
}

type relInvoice struct {
	orm.BaseEntity
	ID      int64
	OrderID int64
	Total   int64
}

type relNote struct {
	orm.BaseEntity
	ID        int64
	OwnerID   int64
	OwnerType string `gorm:"size:50"`
	Text      string `gorm:"size:50"`
}

type relTag struct {
	orm.BaseEntity
	ID        int64
	Name      string `gorm:"size:50"`
	DeletedAt gorm.DeletedAt
}

// relShop has a composite key, and relShelf holds its shop by value.
type relShop struct {
	orm.BaseEntity
	Tenant  int64       `gorm:"primaryKey;autoIncrement:false"`
	Code    string      `gorm:"primaryKey;size:20"`
	Shelves []*relShelf `gorm:"foreignKey:ShopTenant,ShopCode;references:Tenant,Code"`
}

type relShelf struct {
	orm.BaseEntity
	ID         int64
	ShopTenant int64
	ShopCode   string  `gorm:"size:20"`
	Shop       relShop `gorm:"foreignKey:ShopTenant,ShopCode;references:Tenant,Code"`
	Label      string  `gorm:"size:50"`
}

// relCountry is referred to by a column that is not its key.
type relCountry struct {
	orm.BaseEntity
	ID     int64
	ISO    string     `gorm:"size:3;uniqueIndex"`
	Cities []*relCity `gorm:"foreignKey:CountryISO;references:ISO"`
}

type relCity struct {
	orm.BaseEntity
	ID         int64
	CountryISO string `gorm:"size:3"`
	Name       string `gorm:"size:50"`
}

type relPerson struct {
	orm.BaseEntity
	ID     int64
	Name   string `gorm:"size:50"`
	BossID *int64
	Boss   *relPerson
	TeamID *int64
	Team   *relTeam
}

// relTeam refers back to those who belong to it through a join table.
type relTeam struct {
	orm.BaseEntity
	ID      int64
	Name    string       `gorm:"size:50"`
	Members []*relPerson `gorm:"many2many:rel_team_members;"`
}

type RelAudit struct {
	CreatedBy string `gorm:"size:50"`
}

type relPlace struct {
	Street string `gorm:"size:50"`
}

type relDoc struct {
	orm.BaseEntity
	ID     int64
	Labels []string `gorm:"serializer:json;size:200"`
	*RelAudit
	Home relPlace `gorm:"embedded;embeddedPrefix:home_"`
	Work relPlace `gorm:"embedded;embeddedPrefix:work_"`
}

// onRelations runs test on every engine, with fresh tables.
func onRelations(t *testing.T, test func(t *testing.T, engine string, g *gorm.DB, s dbCore.ISession)) {
	models := []any{&relCustomer{}, &relOrder{}, &relInvoice{}, &relNote{}, &relTag{}, &relShop{}, &relShelf{},
		&relCountry{}, &relCity{}, &relTeam{}, &relPerson{}, &relDoc{}}
	for _, engine := range ormEngines(t) {
		t.Run(engine.name, func(t *testing.T) {
			g := gormOf(t, engine.ds)
			drop := func() {
				assert.NoError(t, g.Migrator().DropTable(append([]any{"rel_order_tags", "rel_team_members"}, models...)...))
			}
			drop()
			t.Cleanup(drop)
			require.NoError(t, g.AutoMigrate(models...))
			s, err := engine.ds.NewSession()
			require.NoError(t, err)
			t.Cleanup(func() { assert.NoError(t, s.Close()) })
			test(t, engine.name, g, s)
		})
	}
}

func scalar[T any](t *testing.T, g *gorm.DB, sql string, args ...any) (value T) {
	t.Helper()
	require.NoError(t, g.Raw(sql, args...).Scan(&value).Error)
	return value
}

func TestSaveStoresTheKeyOfWhatAnEntityBelongsTo(t *testing.T) {
	onRelations(t, func(t *testing.T, _ string, g *gorm.DB, s dbCore.ISession) {
		orders := orm.New[*relOrder](s)
		stored := func(id int64) *int64 {
			return scalar[*int64](t, g, "SELECT customer_id FROM rel_orders WHERE id = ?", id)
		}

		order := &relOrder{Label: "a", Customer: &relCustomer{Name: "ann"}}
		require.NoError(t, orders.Save(order))
		ann := order.Customer.ID
		require.NotZero(t, ann)
		assert.Equal(t, &ann, stored(order.ID), "a new customer")

		order.Customer = &relCustomer{Name: "bob"}
		require.NoError(t, orders.Save(order))
		bob := order.Customer.ID
		assert.Equal(t, &bob, stored(order.ID), "another one on an order that is there")

		order.Customer = &relCustomer{ID: ann}
		require.NoError(t, orders.Save(order))
		assert.Equal(t, &ann, stored(order.ID), "one named by its key")
		require.NoError(t, orders.Save(order))
		assert.Equal(t, "ann", scalar[string](t, g, "SELECT name FROM rel_customers WHERE id = ?", ann),
			"which is linked, not written")

		loaded, err := orders.Find(order.ID)
		require.NoError(t, err)
		require.NoError(t, orders.LoadRelation(loaded, "Customer"))
		loaded.CustomerID = &bob
		require.NoError(t, orders.Save(loaded))
		assert.Equal(t, &bob, stored(order.ID), "a changed key wins over the customer loaded for the old one")
		require.NoError(t, orders.LoadRelation(loaded, "Customer"))
		assert.Equal(t, "bob", loaded.Customer.Name, "and is loaded anew")

		loaded.GetMeta().DirtyColumns = map[string]bool{"label": true}
		loaded.Customer = &relCustomer{Name: "cat"}
		require.NoError(t, orders.Save(loaded))
		assert.Equal(t, &loaded.Customer.ID, stored(order.ID), "whatever DirtyColumns names")

		direct := &relOrder{Label: "d"}
		require.NoError(t, orders.Save(direct))
		direct.Customer = &relCustomer{ID: ann}
		require.NoError(t, orders.SaveRelations(direct))
		assert.Equal(t, &ann, stored(direct.ID), "SaveRelations by itself")
	})
}

func TestSavingWhatWasLoadedWritesItOnce(t *testing.T) {
	onRelations(t, func(t *testing.T, _ string, g *gorm.DB, s dbCore.ISession) {
		orders, customers := orm.New[*relOrder](s), orm.New[*relCustomer](s)
		require.NoError(t, customers.Save(&relCustomer{Name: "ann", Orders: []*relOrder{
			{Label: "a", Invoice: &relInvoice{Total: 5}, Notes: []relNote{{Text: "n"}}, Tags: []*relTag{{Name: "red"}, {Name: "blue"}}},
			{Label: "b"},
		}}))
		rows := func() []int64 {
			var counts []int64
			for _, table := range []string{"rel_customers", "rel_orders", "rel_invoices", "rel_notes", "rel_tags", "rel_order_tags"} {
				counts = append(counts, scalar[int64](t, g, "SELECT COUNT(*) FROM "+table))
			}
			return counts
		}
		require.Equal(t, []int64{1, 2, 1, 1, 2, 2}, rows())
		assert.Equal(t, "rel_orders", scalar[string](t, g, "SELECT owner_type FROM rel_notes"), "the type of a polymorphic owner")

		ann, err := customers.FirstByQuery(s.Query())
		require.NoError(t, err)
		for _, path := range []string{"Orders.Invoice", "Orders.Notes", "Orders.Tags", "Orders.Customer"} {
			require.NoError(t, customers.LoadRelation(ann, path))
		}
		require.Len(t, ann.Orders, 2)
		a, b := ann.Orders[0], ann.Orders[1]
		if a.Label == "b" {
			a, b = b, a
		}
		assert.EqualValues(t, 5, a.Invoice.Total)
		assert.Len(t, a.Notes, 1)
		assert.Len(t, a.Tags, 2)
		assert.Equal(t, "ann", a.Customer.Name)
		assert.Nil(t, b.Invoice, "an order without an invoice has none")
		assert.Empty(t, b.Notes)

		// Another session writes to what this one only looked at.
		require.NoError(t, g.Exec("UPDATE rel_invoices SET total = 7").Error)
		require.NoError(t, g.Exec("INSERT INTO rel_order_tags (rel_order_id, rel_tag_id) SELECT ?, id FROM rel_tags WHERE name = 'red'", b.ID).Error)
		a.Label = "a2"
		require.NoError(t, customers.Save(ann))
		assert.Equal(t, []int64{1, 2, 1, 1, 2, 3}, rows(), "nothing is inserted again, and no join row is lost")
		assert.Equal(t, "a2", scalar[string](t, g, "SELECT label FROM rel_orders WHERE id = ?", a.ID))
		assert.EqualValues(t, 7, scalar[int64](t, g, "SELECT total FROM rel_invoices"), "nor written back")

		a.Tags = a.Tags[:1]
		a.Notes[0].Text = "changed"
		a.Notes = append(a.Notes, relNote{Text: "second"})
		require.NoError(t, orders.Save(a))
		require.NoError(t, orders.Save(a))
		assert.Equal(t, []int64{1, 2, 1, 2, 2, 2}, rows(), "a held value is saved once, and a dropped tag unlinked")
		assert.EqualValues(t, 1, scalar[int64](t, g, "SELECT COUNT(*) FROM rel_notes WHERE text = 'changed'"))
	})
}

func TestRelationsThroughOtherKeys(t *testing.T) {
	onRelations(t, func(t *testing.T, _ string, g *gorm.DB, s dbCore.ISession) {
		shops, shelves := orm.New[*relShop](s), orm.New[*relShelf](s)
		require.NoError(t, shops.Save(&relShop{Tenant: 1, Code: "x", Shelves: []*relShelf{{Label: "1x"}}}))
		require.NoError(t, shops.Save(&relShop{Tenant: 2, Code: "x", Shelves: []*relShelf{{Label: "2x"}, {Label: "2x too"}}}))
		require.NoError(t, shelves.Save(&relShelf{Label: "1y", Shop: relShop{Tenant: 1, Code: "y"}}))

		all, err := shops.PreloadWith("Shelves")
		require.NoError(t, err)
		got := map[string]int{}
		for _, shop := range all {
			for _, shelf := range shop.Shelves {
				got[shop.Code+shelf.Label]++
				assert.Equal(t, shop.Tenant, shelf.ShopTenant)
			}
		}
		assert.Equal(t, map[string]int{"x1x": 1, "x2x": 1, "x2x too": 1, "y1y": 1}, got, "every column of a composite key counts")

		back, err := shelves.PreloadWith("Shop")
		require.NoError(t, err)
		require.Len(t, back, 4)
		for _, shelf := range back {
			assert.Equal(t, shelf.ShopTenant, shelf.Shop.Tenant)
			assert.Equal(t, shelf.ShopCode, shelf.Shop.Code)
			require.NoError(t, shelves.Save(shelf))
		}
		assert.EqualValues(t, 3, scalar[int64](t, g, "SELECT COUNT(*) FROM rel_shops"))

		countries := orm.New[*relCountry](s)
		require.NoError(t, countries.Save(&relCountry{ISO: "xx"}))
		require.NoError(t, countries.Save(&relCountry{ISO: "ch", Cities: []*relCity{{Name: "Bern"}}}))
		assert.Equal(t, "ch", scalar[string](t, g, "SELECT country_iso FROM rel_cities"))
		ch, err := countries.FirstByQuery(s.Query().Eq("iso", "ch"))
		require.NoError(t, err)
		require.NoError(t, countries.LoadRelation(ch, "Cities"))
		assert.Len(t, ch.Cities, 1)
	})
}

func TestSaveEndsOnACycle(t *testing.T) {
	onRelations(t, func(t *testing.T, _ string, g *gorm.DB, s dbCore.ISession) {
		ann := &relCustomer{Name: "ann"}
		ann.Orders = []*relOrder{{Label: "a", Customer: ann}, {Label: "b", Customer: ann}}
		require.NoError(t, orm.New[*relCustomer](s).Save(ann))

		bob := &relCustomer{Name: "bob"}
		order := &relOrder{Label: "c", Customer: bob}
		bob.Orders = []*relOrder{order}
		require.NoError(t, orm.New[*relOrder](s).Save(order))

		assert.EqualValues(t, 2, scalar[int64](t, g, "SELECT COUNT(*) FROM rel_customers"))
		assert.EqualValues(t, 3, scalar[int64](t, g, "SELECT COUNT(*) FROM rel_orders o JOIN rel_customers c ON c.id = o.customer_id"))

		people := orm.New[*relPerson](s)
		self := &relPerson{Name: "self"}
		self.Boss = self
		require.NoError(t, people.Save(self))
		one, two := &relPerson{Name: "one"}, &relPerson{Name: "two"}
		one.Boss, two.Boss = two, one
		require.NoError(t, people.Save(one))
		assert.Equal(t, []string{"self-self", "one-two", "two-one"}[0:1],
			scalar[[]string](t, g, "SELECT CONCAT(p.name, '-', b.name) FROM rel_people p JOIN rel_people b ON b.id = p.boss_id WHERE p.name = 'self'"))
		assert.EqualValues(t, 3, scalar[int64](t, g, "SELECT COUNT(*) FROM rel_people p JOIN rel_people b ON b.id = p.boss_id"),
			"each of two that refer to each other is linked")
	})
}

// TestACycleThroughAJoinTable: the team is saved before the person that belongs to it, and has the
// person as a member, who had no key yet. The save failed with the team stored.
func TestACycleThroughAJoinTable(t *testing.T) {
	onRelations(t, func(t *testing.T, _ string, g *gorm.DB, s dbCore.ISession) {
		ann, bob := &relPerson{Name: "ann"}, &relPerson{Name: "bob"}
		ann.Team = &relTeam{Name: "t", Members: []*relPerson{ann, bob}}
		bob.Team = ann.Team
		people := orm.New[*relPerson](s)
		require.NoError(t, people.Save(ann))
		require.NoError(t, people.Save(ann))
		assert.EqualValues(t, 2, scalar[int64](t, g, "SELECT COUNT(*) FROM rel_people p JOIN rel_team_members m ON m.rel_person_id = p.id AND m.rel_team_id = p.team_id"))
	})
}

// TestACopyIsStoredAsOne: an entity whose key was changed since it was read was updated under the new
// key, which wrote it over another row.
func TestACopyIsStoredAsOne(t *testing.T) {
	onRelations(t, func(t *testing.T, _ string, g *gorm.DB, s dbCore.ISession) {
		customers, orders := orm.New[*relCustomer](s), orm.New[*relOrder](s)
		require.NoError(t, customers.Save(&relCustomer{Name: "ann", Orders: []*relOrder{
			{Label: "a", Tags: []*relTag{{Name: "red"}, {Name: "blue"}}}}}))
		ann, err := customers.FirstByQuery(s.Query())
		require.NoError(t, err)
		require.NoError(t, customers.LoadRelation(ann, "Orders.Tags"))
		a := ann.Orders[0]

		copied := *a
		copied.ID, copied.Label = 0, "copy"
		ann.Orders = append(ann.Orders, &copied)
		require.NoError(t, customers.Save(ann))
		require.NoError(t, customers.Save(ann))
		assert.Equal(t, "a", scalar[string](t, g, "SELECT label FROM rel_orders WHERE id = ?", a.ID))
		assert.Equal(t, "copy", scalar[string](t, g, "SELECT label FROM rel_orders WHERE id = ?", copied.ID))
		assert.EqualValues(t, 4, scalar[int64](t, g, "SELECT COUNT(*) FROM rel_order_tags"), "with the same tags")

		created, err := orders.Find(a.ID)
		require.NoError(t, err)
		require.NoError(t, orders.LoadRelation(created, "Tags"))
		created.ID = 0
		require.NoError(t, orders.Create(created))
		assert.EqualValues(t, 6, scalar[int64](t, g, "SELECT COUNT(*) FROM rel_order_tags"), "and so has one that Create stores")

		first, second := created.Tags[0].Name, created.Tags[1]
		created.Tags = []*relTag{created.Tags[0]}
		created.Tags[0].ID = second.ID
		require.NoError(t, orders.Save(created))
		assert.Equal(t, second.Name, scalar[string](t, g, "SELECT name FROM rel_tags WHERE id = ?", second.ID),
			"a tag given another key is that one, and does not call it %s", first)
		assert.EqualValues(t, 1, scalar[int64](t, g, "SELECT COUNT(*) FROM rel_order_tags WHERE rel_order_id = ? AND rel_tag_id = ?", created.ID, second.ID))
		assert.EqualValues(t, 5, scalar[int64](t, g, "SELECT COUNT(*) FROM rel_order_tags"))
	})
}

// TestARetryStoresWhatWasRolledBack: the ORM took what a transaction had written for stored after it
// was rolled back, so the retry skipped it and reported success.
func TestARetryStoresWhatWasRolledBack(t *testing.T) {
	onRelations(t, func(t *testing.T, _ string, g *gorm.DB, s dbCore.ISession) {
		ctx := context.Background()
		require.NoError(t, orm.New[*relCustomer](s).Save(&relCustomer{Name: "ann"}))
		ann, err := orm.New[*relCustomer](s).FirstByQuery(s.Query())
		require.NoError(t, err)
		ann.Name = "changed"
		order := &relOrder{Label: "a", Customer: ann, Invoice: &relInvoice{Total: 5}, Tags: []*relTag{{Name: "red"}}}

		failed := errors.New("no")
		save := func(outcome error) error {
			return orm.Transaction(ctx, s, func(tx dbCore.ISession) error {
				require.NoError(t, orm.New[*relOrder](tx).WithContext(ctx).Save(order))
				require.NoError(t, orm.New[*relOrder](tx).WithContext(ctx).Save(order))
				return outcome
			})
		}
		require.ErrorIs(t, save(failed), failed)
		require.Panics(t, func() {
			_ = orm.Transaction(ctx, s, func(tx dbCore.ISession) error {
				require.NoError(t, orm.New[*relOrder](tx).Save(order))
				panic("no")
			})
		})
		assert.Zero(t, order.ID, "it has no row, and the key was not its own")
		assert.Zero(t, scalar[int64](t, g, "SELECT COUNT(*) FROM rel_orders"))
		assert.Equal(t, "ann", scalar[string](t, g, "SELECT name FROM rel_customers"))

		require.NoError(t, save(nil))
		assert.EqualValues(t, 1, scalar[int64](t, g, "SELECT COUNT(*) FROM rel_orders o JOIN rel_customers c ON c.id = o.customer_id "+
			"JOIN rel_invoices i ON i.order_id = o.id JOIN rel_order_tags m ON m.rel_order_id = o.id JOIN rel_tags t ON t.id = m.rel_tag_id "+
			"WHERE c.name = 'changed' AND i.total = 5 AND t.name = 'red'"))
		assert.EqualValues(t, 1, scalar[int64](t, g, "SELECT COUNT(*) FROM rel_invoices"))

		require.NoError(t, g.Exec("UPDATE rel_customers SET name = 'by another'").Error)
		require.NoError(t, orm.New[*relOrder](s).Save(order))
		assert.Equal(t, "by another", scalar[string](t, g, "SELECT name FROM rel_customers"), "what was committed is known")
	})
}

// TestWhatWasReadIsNotWrittenBack: an entity that a query returned was written back whole by the save
// of another one that refers to it.
func TestWhatWasReadIsNotWrittenBack(t *testing.T) {
	onRelations(t, func(t *testing.T, _ string, g *gorm.DB, s dbCore.ISession) {
		customers := orm.New[*relCustomer](s)
		require.NoError(t, customers.Save(&relCustomer{Name: "ann"}))
		id := scalar[int64](t, g, "SELECT id FROM rel_customers")
		first := func(all []*relCustomer, err error) (*relCustomer, error) { return all[0], err }
		for name, read := range map[string]func() (*relCustomer, error){
			"Find":         func() (*relCustomer, error) { return customers.Find(id) },
			"All":          func() (*relCustomer, error) { return first(customers.All()) },
			"FirstByQuery": func() (*relCustomer, error) { return customers.FirstByQuery(s.Query()) },
			"AllByQuery":   func() (*relCustomer, error) { return first(customers.AllByQuery(s.Query().Select("id"))) },
			"RawQuery":     func() (*relCustomer, error) { return customers.RawQuery("SELECT * FROM rel_customers") },
			"RawQueryAll":  func() (*relCustomer, error) { return first(customers.RawQueryAll("SELECT * FROM rel_customers")) },
		} {
			ann, err := read()
			require.NoError(t, err, name)
			require.NoError(t, g.Exec("UPDATE rel_customers SET name = ?", name).Error)
			order := &relOrder{Label: name, Customer: ann}
			require.NoError(t, orm.New[*relOrder](s).Save(order))
			assert.Equal(t, &id, order.CustomerID, name)
			assert.Equal(t, name, scalar[string](t, g, "SELECT name FROM rel_customers"), name)
		}
	})
}

func TestARefusedUpdateLeavesNothingBehind(t *testing.T) {
	onRelations(t, func(t *testing.T, _ string, g *gorm.DB, s dbCore.ISession) {
		orders := orm.New[*relOrder](s)
		order := &relOrder{Label: "a"}
		require.NoError(t, orders.Save(order))
		order.Customer = &relCustomer{Name: "new"}
		order.GetMeta().UpdateGuard = []dbCore.Condition{&dbCore.BinaryCondition{Left: "label", Operator: "=", Right: "b"}}
		assert.ErrorIs(t, orders.Save(order), orm.ErrRowConflict)
		order.GetMeta().UpdateGuard = nil
		require.NoError(t, g.Exec("DELETE FROM rel_orders").Error)
		assert.ErrorIs(t, orders.UpdateExisting(order), orm.ErrRowGone)
		assert.Zero(t, scalar[int64](t, g, "SELECT COUNT(*) FROM rel_customers"))
	})
}

func TestPreloadReadsEveryRelation(t *testing.T) {
	onRelations(t, func(t *testing.T, _ string, g *gorm.DB, s dbCore.ISession) {
		customers, orders := orm.New[*relCustomer](s), orm.New[*relOrder](s)
		red := &relTag{Name: "red"}
		require.NoError(t, customers.Save(&relCustomer{Name: "ann", Orders: []*relOrder{
			{Label: "a", Tags: []*relTag{red, {Name: "blue"}}}, {Label: "b", Tags: []*relTag{red}, Invoice: &relInvoice{Total: 1}}}}))
		require.NoError(t, customers.Save(&relCustomer{Name: "bob", Orders: []*relOrder{{Label: "c"}}}))
		require.NoError(t, orders.Save(&relOrder{Label: "nobody's"}))

		describe := func(all []*relCustomer) map[string][]string {
			got := map[string][]string{}
			for _, customer := range all {
				got[customer.Name] = []string{}
				for _, order := range customer.Orders {
					text := order.Label + ":"
					for _, tag := range order.Tags {
						text += tag.Name + ","
					}
					got[customer.Name] = append(got[customer.Name], text)
				}
			}
			return got
		}
		all, err := customers.PreloadWith("Orders.Tags", "Orders.Invoice")
		require.NoError(t, err)
		got := describe(all)
		assert.ElementsMatch(t, []string{"a:red,blue,", "b:red,"}, got["ann"])
		assert.Equal(t, []string{"c:"}, got["bob"])

		all, err = customers.PreloadWithCondition(map[string]any{
			"Orders":      map[string]any{"label": "a"},
			"Orders.Tags": map[string]any{"name": "red"},
		})
		require.NoError(t, err)
		assert.Equal(t, map[string][]string{"ann": {"a:red,"}, "bob": {}}, describe(all))
		for _, customer := range all {
			require.NoError(t, customers.Save(customer))
		}
		assert.EqualValues(t, 3, scalar[int64](t, g, "SELECT COUNT(*) FROM rel_order_tags"),
			"saving what a condition narrowed unlinks nothing")

		held, err := orders.PreloadWith("Customer")
		require.NoError(t, err)
		require.Len(t, held, 4)
		for _, order := range held {
			if order.CustomerID == nil {
				assert.Nil(t, order.Customer)
			} else {
				require.NotNil(t, order.Customer, "every order of a customer has it")
				assert.Equal(t, *order.CustomerID, order.Customer.ID)
			}
		}

		first, err := orders.Preload().With("Tags").First()
		require.NoError(t, err)
		assert.NotNil(t, first)
		_, err = orders.PreloadWith("Nope")
		assert.ErrorContains(t, err, "Nope")
		_, err = orders.PreloadWithCondition(map[string]any{"Tags": "name = 'red'"})
		assert.Error(t, err, "a condition that cannot be applied is not ignored")
	})
}

func TestDeletedRowsStayAwayUnlessAsked(t *testing.T) {
	onRelations(t, func(t *testing.T, _ string, g *gorm.DB, s dbCore.ISession) {
		tags, orders := orm.New[*relTag](s), orm.New[*relOrder](s)
		red, blue := &relTag{Name: "red"}, &relTag{Name: "blue"}
		order := &relOrder{Label: "a", Tags: []*relTag{red, blue}}
		require.NoError(t, orders.Save(order))
		stale, err := tags.Find(red.ID)
		require.NoError(t, err)

		require.NoError(t, tags.Delete(red))
		assert.True(t, red.DeletedAt.Valid)
		assert.EqualValues(t, 2, scalar[int64](t, g, "SELECT COUNT(*) FROM rel_tags"), "the row is kept")

		found, err := tags.Find(red.ID)
		require.NoError(t, err)
		assert.Nil(t, found)
		all, err := tags.All()
		require.NoError(t, err)
		assert.Len(t, all, 1)
		count, err := tags.Count()
		require.NoError(t, err)
		assert.EqualValues(t, 1, count)
		joined := s.Query().InnerJoin("rel_order_tags", &dbCore.RawCondition{SQL: "rel_order_tags.rel_tag_id = rel_tags.id"})
		all, err = tags.AllByQuery(joined)
		require.NoError(t, err)
		require.Len(t, all, 1)
		count, err = tags.CountByQuery(joined)
		require.NoError(t, err)
		assert.EqualValues(t, 1, count)
		require.ErrorIs(t, tags.Refresh(stale), orm.ErrRowGone)

		stale.Name = "stale"
		require.ErrorIs(t, tags.UpdateExisting(stale), orm.ErrRowGone)
		require.ErrorIs(t, tags.Save(stale), orm.ErrRowGone, "Save says so too, rather than write nothing")
		assert.EqualValues(t, 0, scalar[int64](t, g, "SELECT COUNT(*) FROM rel_tags WHERE name = 'stale'"),
			"a copy read before the row was deleted does not bring it back")

		loaded, err := orders.Find(order.ID)
		require.NoError(t, err)
		require.NoError(t, orders.LoadRelation(loaded, "Tags"))
		require.Len(t, loaded.Tags, 1)
		loaded.Tags = nil
		require.NoError(t, orders.Save(loaded))
		assert.Equal(t, []int64{red.ID}, scalar[[]int64](t, g, "SELECT rel_tag_id FROM rel_order_tags"),
			"the link to a deleted tag is kept for when it comes back")

		restored, err := tags.Unscoped().Find(red.ID)
		require.NoError(t, err)
		restored.DeletedAt = gorm.DeletedAt{}
		require.NoError(t, tags.Unscoped().Save(restored))
		found, err = tags.Find(red.ID)
		require.NoError(t, err)
		require.NotNil(t, found)
		require.NoError(t, tags.Unscoped().Delete(blue))
		assert.EqualValues(t, 1, scalar[int64](t, g, "SELECT COUNT(*) FROM rel_tags"))
	})
}

func TestAJoinedQueryReadsTheModelsColumns(t *testing.T) {
	onRelations(t, func(t *testing.T, _ string, g *gorm.DB, s dbCore.ISession) {
		orders := orm.New[*relOrder](s)
		require.NoError(t, orders.Save(&relOrder{Label: "pad"}))
		order := &relOrder{Label: "a", Customer: &relCustomer{Name: "ann"}}
		require.NoError(t, orders.Save(order))
		require.NotEqual(t, order.ID, order.Customer.ID)

		joined := s.Query().InnerJoin("rel_customers", &dbCore.RawCondition{SQL: "rel_customers.id = rel_orders.customer_id"})
		all, err := orders.AllByQuery(joined)
		require.NoError(t, err)
		require.Len(t, all, 1)
		assert.Equal(t, order.ID, all[0].ID)
		first, err := orders.FirstByQuery(joined)
		require.NoError(t, err)
		assert.Equal(t, order.ID, first.ID)
	})
}

func TestSerializedAndEmbeddedFieldsAreStored(t *testing.T) {
	onRelations(t, func(t *testing.T, _ string, g *gorm.DB, s dbCore.ISession) {
		docs := orm.New[*relDoc](s)
		doc := &relDoc{Labels: []string{"a", "b"}, RelAudit: &RelAudit{CreatedBy: "ann"},
			Home: relPlace{Street: "home"}, Work: relPlace{Street: "work"}}
		require.NoError(t, docs.Save(doc))
		doc.Labels = append(doc.Labels, "c")
		require.NoError(t, docs.Save(doc))
		bare := &relDoc{}
		require.NoError(t, docs.Save(bare), "an embedded pointer may be nil")
		require.NoError(t, docs.Save(bare))

		found, err := docs.Find(doc.ID)
		require.NoError(t, err)
		assert.Equal(t, []string{"a", "b", "c"}, found.Labels)
		assert.Equal(t, "ann", found.CreatedBy)
		assert.Equal(t, "home", found.Home.Street)
		assert.Equal(t, "work", found.Work.Street)
	})
}
