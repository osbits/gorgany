//go:build livedb

package e2e

import (
	"strings"
	"testing"

	"github.com/osbits/gorgany/v2/db/orm"
	dbCore "github.com/osbits/gorgany/v2/db/sql/core"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// noteTicket is nothing but a number the server gives out.
type noteTicket struct {
	orm.BaseEntity
	ID int64
}

func TestARowOfOnlyAGeneratedKey(t *testing.T) {
	onNotes(t, func(t *testing.T, _ ormEngine, g *gorm.DB, s dbCore.ISession) {
		drop := func() { assert.NoError(t, g.Migrator().DropTable(&noteTicket{})) }
		drop()
		t.Cleanup(drop)
		require.NoError(t, g.AutoMigrate(&noteTicket{}))
		first, second := &noteTicket{}, &noteTicket{}
		require.NoError(t, orm.New[*noteTicket](s).Create(first))
		require.NoError(t, orm.New[*noteTicket](s).Create(second))
		assert.Equal(t, []int64{1, 2}, []int64{first.ID, second.ID})
	})
}

// TestSavingUnderANewKey: a Save of an entity that was given another key updated the row of that key.
// Without one it wrote nothing and reported success.
func TestSavingUnderANewKey(t *testing.T) {
	onNotes(t, func(t *testing.T, _ ormEngine, g *gorm.DB, s dbCore.ISession) {
		lines := orm.New[*noteLine](s)
		textOf := func(line int64) (text []string) {
			require.NoError(t, g.Table("note_lines").Where("order_id = 1 AND line_no = ?", line).Pluck("text", &text).Error)
			return text
		}
		line, err := lines.FirstByQuery(s.Query().Eq("line_no", 1))
		require.NoError(t, err)

		line.LineNo = 7
		require.NoError(t, lines.Save(line))
		assert.Equal(t, []string{"p"}, textOf(7), "a copy")
		assert.Equal(t, []string{"p"}, textOf(1), "the row it was read from stays")

		line.Text = "changed"
		require.NoError(t, lines.Save(line))
		assert.Equal(t, []string{"changed"}, textOf(7), "it is the entity's row from then on")

		line.LineNo = 2
		require.NoError(t, lines.Save(line))
		assert.Equal(t, []string{"changed"}, textOf(2), "a row that is there is updated, as before")

		line.LineNo = 8
		require.NoError(t, lines.Update(line))
		assert.Empty(t, textOf(8), "Update never inserts")
		line.LineNo = 9
		assert.ErrorIs(t, lines.UpdateExisting(line), orm.ErrRowGone)

		tags := orm.New[*noteTag](s)
		tag, err := tags.FirstByQuery(s.Query().Eq("name", "red"))
		require.NoError(t, err)
		tag.ID = 0
		assert.ErrorContains(t, tags.Save(tag), "is zero")
	})
}

// TestAKeyThatCannotBeAddressedIsRefusedFirst: the row of the owner was written before the one of a
// line whose key has a zero in it was refused.
func TestAKeyThatCannotBeAddressedIsRefusedFirst(t *testing.T) {
	onNotes(t, func(t *testing.T, _ ormEngine, g *gorm.DB, s dbCore.ISession) {
		require.NoError(t, orm.New[*noteLine](s).Create(&noteLine{OrderID: 1, LineNo: 0, Text: "zero"}))
		orders := orm.New[*noteOrder](s)
		noteOf := func(id int64) string {
			var note string
			require.NoError(t, g.Table("note_orders").Where("id = ?", id).Pluck("note", &note).Error)
			return note
		}
		read := func() *noteOrder {
			order, err := orders.FirstByQuery(s.Query().Eq("id", 1))
			require.NoError(t, err)
			require.NoError(t, orders.LoadRelation(order, "Lines"))
			require.Len(t, order.Lines, 3)
			return order
		}
		zeroOf := func(order *noteOrder) *noteLine {
			for _, line := range order.Lines {
				if line.LineNo == 0 {
					return line
				}
			}
			return nil
		}

		order := read()
		order.Note = "looked at"
		require.NoError(t, orders.Save(order), "a line that did not change is not written")
		assert.Equal(t, "looked at", noteOf(1))

		order = read()
		order.Note = "half"
		zeroOf(order).Text = "changed"
		assert.ErrorContains(t, orders.Save(order), `"line_no"`)
		assert.Equal(t, "looked at", noteOf(1))

		// Further down, below an entity that is new.
		remark := &noteRemark{Line: zeroOf(order)}
		assert.ErrorContains(t, orm.New[*noteRemark](s).Save(remark), `"line_no"`)
		assert.Zero(t, remark.ID)
		zeroOf(order).Text = "zero"
		require.NoError(t, orm.New[*noteRemark](s).Save(remark), "it can be linked")
		assert.NotZero(t, remark.ID)
	})
}

// keyDoc and what it is made of are numbered from zero, and point back at what they are a part of.
type keyDoc struct {
	orm.BaseEntity
	ID       int64         `gorm:"primaryKey;autoIncrement:false"`
	Title    string        `gorm:"size:50"`
	Sections []*keySection `gorm:"foreignKey:DocID"`
}

type keySection struct {
	orm.BaseEntity
	DocID int64      `gorm:"primaryKey;autoIncrement:false"`
	No    int64      `gorm:"primaryKey;autoIncrement:false"`
	Name  string     `gorm:"size:50"`
	Paras []*keyPara `gorm:"foreignKey:ParaDoc,ParaSection;references:DocID,No"`
}

type keyPara struct {
	orm.BaseEntity
	ParaDoc     int64        `gorm:"primaryKey;autoIncrement:false"`
	ParaSection int64        `gorm:"primaryKey;autoIncrement:false"`
	ParaNo      int64        `gorm:"primaryKey;autoIncrement:false"`
	Text        string       `gorm:"size:50"`
	Section     *keySection  `gorm:"foreignKey:ParaDoc,ParaSection;references:DocID,No"`
	Comments    []*keyRemark `gorm:"foreignKey:OnDoc,OnSection,OnPara;references:ParaDoc,ParaSection,ParaNo"`
}

type keyRemark struct {
	orm.BaseEntity
	OnDoc     int64    `gorm:"primaryKey;autoIncrement:false"`
	OnSection int64    `gorm:"primaryKey;autoIncrement:false"`
	OnPara    int64    `gorm:"primaryKey;autoIncrement:false"`
	RemarkNo  int64    `gorm:"primaryKey;autoIncrement:false"`
	Text      string   `gorm:"size:50"`
	Para      *keyPara `gorm:"foreignKey:OnDoc,OnSection,OnPara;references:ParaDoc,ParaSection,ParaNo"`
}

// keyCountry has a key that a hook writes the way it is stored.
type keyCountry struct {
	orm.BaseEntity
	Code  string `gorm:"primaryKey;size:20"`
	Name  string `gorm:"size:50"`
	Saves int
}

func (c *keyCountry) BeforeSave(*gorm.DB) error {
	c.Code = strings.ToLower(strings.TrimSpace(c.Code))
	c.Saves++
	if c.Name == "only this" {
		c.GetMeta().DirtyColumns = map[string]bool{"name": true}
	}
	return nil
}

// keyHooked changes a column of its own after it was inserted.
type keyHooked struct {
	orm.BaseEntity
	HA   int64     `gorm:"primaryKey;autoIncrement:false"`
	HB   int64     `gorm:"primaryKey;autoIncrement:false"`
	Text string    `gorm:"size:50"`
	Kids []*keyKid `gorm:"foreignKey:A,B;references:HA,HB"`
}

func (h *keyHooked) AfterCreate(*gorm.DB) error { h.Text += "!"; return nil }

type keyKid struct {
	orm.BaseEntity
	ID     int64
	A, B   int64
	Parent *keyHooked `gorm:"foreignKey:A,B;references:HA,HB"`
}

type keyParked struct {
	orm.BaseEntity
	Code      string `gorm:"primaryKey;size:20"`
	DeletedAt gorm.DeletedAt
}

func onKeys(t *testing.T, test func(t *testing.T, g *gorm.DB, s dbCore.ISession)) {
	models := []any{&keyDoc{}, &keySection{}, &keyPara{}, &keyRemark{}, &keyCountry{}, &keyHooked{}, &keyKid{}, &keyParked{}}
	onNotes(t, func(t *testing.T, _ ormEngine, g *gorm.DB, s dbCore.ISession) {
		g = g.Session(&gorm.Session{NewDB: true})
		g.Config.DisableForeignKeyConstraintWhenMigrating = true
		drop := func() { assert.NoError(t, g.Migrator().DropTable(models...)) }
		drop()
		t.Cleanup(drop)
		require.NoError(t, g.AutoMigrate(models...))
		test(t, g, s)
	})
}

// TestAZeroInAKeyIsNoReasonToRefuse: the check that comes before a save refused rows the save does not
// write, and those it had just written.
func TestAZeroInAKeyIsNoReasonToRefuse(t *testing.T) {
	onKeys(t, func(t *testing.T, g *gorm.DB, s dbCore.ISession) {
		rows := func(table string) int64 { return scalar[int64](t, g, "SELECT COUNT(*) FROM "+table) }
		require.NoError(t, orm.New[*keyDoc](s).Create(&keyDoc{ID: 1, Title: "t", Sections: []*keySection{
			{No: 0, Name: "intro", Paras: []*keyPara{{ParaNo: 1, Text: "a"}, {ParaNo: 2, Text: "b"}}},
			{No: 1, Name: "one", Paras: []*keyPara{{ParaNo: 1, Text: "c"}}},
		}}))
		read := func() *keyDoc {
			doc, err := orm.New[*keyDoc](s).FirstByQuery(s.Query().Eq("id", 1))
			require.NoError(t, err)
			require.NoError(t, orm.New[*keyDoc](s).LoadRelation(doc, "Sections"))
			for _, section := range doc.Sections {
				require.NoError(t, orm.New[*keySection](s).LoadRelation(section, "Paras"))
				for _, para := range section.Paras {
					para.Section = section
				}
			}
			return doc
		}

		doc := read()
		doc.Title = "new"
		require.NoError(t, orm.New[*keyDoc](s).Save(doc), "nothing else was changed")
		assert.Equal(t, "new", scalar[string](t, g, "SELECT title FROM key_docs WHERE id = 1"))

		for _, section := range read().Sections {
			if section.No == 0 {
				para := section.Paras[0]
				remark := &keyRemark{OnDoc: 1, OnPara: para.ParaNo, RemarkNo: 1, Text: "nice", Para: para}
				require.NoError(t, orm.New[*keyRemark](s).Save(remark), "it only belongs to such a row")

				para.Text = "changed"
				para.Comments = []*keyRemark{{RemarkNo: 2, Text: "too"}}
				require.NoError(t, orm.New[*keyPara](s).SaveRelations(para), "which does not write the row itself")
			}
		}
		assert.EqualValues(t, 2, rows("key_remarks"))

		section := &keySection{No: 0, Name: "intro"}
		para := &keyPara{ParaNo: 1, Text: "a", Section: section}
		para.Comments = []*keyRemark{{RemarkNo: 1, Text: "c", Para: para}}
		section.Paras = []*keyPara{para}
		require.NoError(t, orm.New[*keyDoc](s).Save(&keyDoc{ID: 5, Title: "fresh", Sections: []*keySection{section}}))
		assert.Equal(t, []int64{2, 3, 4, 3}, []int64{rows("key_docs"), rows("key_sections"), rows("key_paras"), rows("key_remarks")})

		hooked := &keyHooked{HA: 1, HB: 0, Text: "h"}
		hooked.Kids = []*keyKid{{Parent: hooked}, {Parent: hooked}}
		require.NoError(t, orm.New[*keyHooked](s).Save(hooked), "it was written in this save")
		assert.EqualValues(t, 2, rows("key_kids"))
	})
}

// TestAHookMaySetTheKey: whether a Save inserts was decided before the hook ran, by a key that the hook
// then changed back.
func TestAHookMaySetTheKey(t *testing.T) {
	onKeys(t, func(t *testing.T, g *gorm.DB, s dbCore.ISession) {
		countries := orm.New[*keyCountry](s)
		require.NoError(t, countries.Create(&keyCountry{Code: "de", Name: "Germany"}))
		read := func() *keyCountry {
			country, err := countries.FirstByQuery(s.Query().Eq("code", "de"))
			require.NoError(t, err)
			return country
		}
		for i, typed := range []string{"DE", " de"} {
			country := read()
			country.Code, country.Name = typed, "as "+typed
			require.NoError(t, countries.Save(country))
			assert.Equal(t, "as "+typed, read().Name)
			assert.Equal(t, i+2, read().Saves, "the hook runs once")
		}
		country := read()
		country.Code, country.Name = " FR", "France"
		require.NoError(t, countries.Save(country))
		assert.Equal(t, "France", scalar[string](t, g, "SELECT name FROM key_countries WHERE code = 'fr'"))
		assert.Equal(t, "as  de", read().Name)
		assert.Equal(t, 4, country.Saves)

		original := read()
		dup := *original
		dup.Code, dup.Name = "fr", "only this"
		require.NoError(t, countries.Save(&dup))
		original.Name, original.Saves = "Germany", 10
		require.NoError(t, countries.Save(original))
		assert.Equal(t, 11, read().Saves, "what the hook set for a copy is not for the original")
	})
}

// TestASoftDeletingModelExpectsItsRow: Save says so with ErrRowGone, whatever the reason.
func TestASoftDeletingModelExpectsItsRow(t *testing.T) {
	onKeys(t, func(t *testing.T, _ *gorm.DB, s dbCore.ISession) {
		parked := orm.New[*keyParked](s)
		car := &keyParked{Code: "a"}
		require.NoError(t, parked.Create(car))
		car.Code = "b"
		assert.ErrorIs(t, parked.Save(car), orm.ErrRowGone)
	})
}
