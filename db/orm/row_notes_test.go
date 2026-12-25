package orm

import (
	"context"
	"database/sql/driver"
	"testing"
	"time"

	dbCore "github.com/osbits/gorgany/v2/db/sql/core"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// What a cascading Save goes by: which entity holds which row. The live tests run the same against
// the engines.

// read returns entity as a query of db would.
func read[T EntityWithMeta](t *testing.T, db dbCore.ISession, entity T) T {
	t.Helper()
	metaOf(entity).IsLoaded = true
	noteRead(db, entity, mustSchema(t, entity))
	return entity
}

func TestAnEntityWithAnotherKeyIsAnotherRow(t *testing.T) {
	mockDS, sent := answering(t, dbCore.DataSourcePolicy{}, nil)
	db := mockDS.session
	book := read(t, db, &savedBook{ID: 1, AuthorID: 7, Title: "one"})
	copied := *book
	copied.ID, copied.Title = 0, "copy"
	author := read(t, db, &savedAuthor{ID: 7, Books: []*savedBook{book, &copied}})
	require.NoError(t, New[*savedAuthor](db).SaveRelations(author))
	assert.Equal(t, []string{"INSERT INTO saved_books (author_id, title) VALUES (?, ?) RETURNING id"}, *sent)
	assert.EqualValues(t, 100, copied.ID)

	*sent = nil
	require.NoError(t, New[*savedAuthor](db).SaveRelations(author))
	assert.Empty(t, *sent, "the original and its copy share no notes")

	db.executor.countRawFunc = func(_ context.Context, sql string, args ...any) (int64, error) {
		*sent = append(*sent, sql)
		return int64(1), nil
	}
	genre := read(t, db, &savedGenre{ID: 1, Name: "one"})
	genre.ID = 2
	held := read(t, db, &savedBook{ID: 3, AuthorID: 7, Genres: []savedGenre{*genre}})
	require.NoError(t, New[*savedBook](db).SaveRelations(held))
	assert.Equal(t, []string{
		"SELECT COUNT(*) FROM saved_genres WHERE id = ?",
		"INSERT INTO saved_book_genres (saved_book_id, saved_genre_id) VALUES (?, ?) ON CONFLICT (saved_book_id, saved_genre_id) DO NOTHING",
		"DELETE FROM saved_book_genres WHERE saved_book_id = ? AND saved_genre_id NOT IN (?)",
	}, *sent, "genre 2 is linked, not overwritten with what genre 1 holds")
}

func TestACopyHasNoLinksYet(t *testing.T) {
	mockDS, sent := answering(t, dbCore.DataSourcePolicy{}, func(dest any) {
		*dest.(*[]*savedGenre) = []*savedGenre{{ID: 1, Name: "one"}}
	})
	books := New[*savedBook](mockDS.session)
	book := read(t, mockDS.session, &savedBook{ID: 5, AuthorID: 7, Title: "t"})
	require.NoError(t, books.LoadRelation(book, "Genres"))
	copied := *book
	copied.ID = 0
	*sent = nil
	require.NoError(t, books.Create(&copied))
	assert.Equal(t, []string{
		"INSERT INTO saved_books (author_id, title) VALUES (?, ?) RETURNING id",
		"INSERT INTO saved_book_genres (saved_book_id, saved_genre_id) VALUES (?, ?) ON CONFLICT (saved_book_id, saved_genre_id) DO NOTHING",
	}, *sent)

	*sent = nil
	require.NoError(t, books.SaveRelations(book))
	require.NoError(t, books.SaveRelations(&copied))
	assert.Empty(t, *sent, "both have theirs now")

	copied.ID = 6
	require.NoError(t, books.SaveRelations(&copied))
	assert.Equal(t, []string{
		"INSERT INTO saved_book_genres (saved_book_id, saved_genre_id) VALUES (?, ?) ON CONFLICT (saved_book_id, saved_genre_id) DO NOTHING",
		"DELETE FROM saved_book_genres WHERE saved_book_id = ? AND saved_genre_id NOT IN (?)",
	}, *sent, "what book 6 has is not known")
}

func TestAnEntityOfAnotherDatabase(t *testing.T) {
	from, _ := answering(t, dbCore.DataSourcePolicy{}, nil)
	for name, there := range map[string]int64{"copied": 0, "from a replica": 1} {
		t.Run(name, func(t *testing.T) {
			to, sent := answering(t, dbCore.DataSourcePolicy{}, nil)
			to.session.executor.countRawFunc = func(context.Context, string, ...any) (int64, error) { return there, nil }
			book := read(t, from.session, &savedBook{ID: 1, AuthorID: 7, Title: "one"})
			author := read(t, from.session, &savedAuthor{ID: 7, Books: []*savedBook{book}})
			want := []string{"INSERT INTO saved_books (id, author_id, title) VALUES (?, ?, ?) RETURNING id"}
			if there > 0 {
				want = []string{} // a replica may be behind
			}
			require.NoError(t, New[*savedAuthor](to.session).SaveRelations(author))
			assert.Equal(t, want, *sent)

			*sent = nil
			book.Title = "two"
			require.NoError(t, New[*savedAuthor](to.session).SaveRelations(author))
			want = []string{"UPDATE saved_books SET author_id = ?, title = ? WHERE id = ?"}
			if there > 0 {
				want = []string{"UPDATE saved_books SET title = ? WHERE id = ?"} // and not what may be old
			}
			assert.Equal(t, want, *sent)
		})
	}
}

// mockTransaction is the IDBTransaction of a session an application wrote for one.
type mockTransaction struct {
	*MockExecutor
	dbCore.IQueryBuilder
	session *MockSession
}

func (m *mockTransaction) Query() dbCore.IQueryBuilder { return m.session.Query() }

func (m *mockTransaction) Count(ctx context.Context, q dbCore.IQueryBuilder) (int64, error) {
	return m.MockExecutor.Count(ctx, q)
}

type ownSession struct {
	*MockSession
	tx *mockTransaction
}

func (s ownSession) Executor() dbCore.IQueryExecutor { return s.tx }

// TestWhatATransactionWroteIsForgottenWithIt: a transaction was rolled back, and the retry with the
// same entities skipped what they had been changed to and reported success.
func TestWhatATransactionWroteIsForgottenWithIt(t *testing.T) {
	mockDS, sent := answering(t, dbCore.DataSourcePolicy{}, nil)
	begin := func() ownSession {
		return ownSession{mockDS.session, &mockTransaction{MockExecutor: mockDS.session.executor, session: mockDS.session}}
	}
	mockDS.session.executor.countRawFunc = func(context.Context, string, ...any) (int64, error) { return 1, nil }
	book := read(t, mockDS.session, &savedBook{ID: 1, AuthorID: 7, Title: "one"})
	author := read(t, mockDS.session, &savedAuthor{ID: 7, Books: []*savedBook{book}})
	book.Title = "changed"
	update := []string{"UPDATE saved_books SET author_id = ?, title = ? WHERE id = ?"}

	first := begin()
	require.NoError(t, New[*savedAuthor](first).SaveRelations(author))
	require.NoError(t, New[*savedAuthor](first).SaveRelations(author))
	assert.Equal(t, update, *sent, "the transaction knows what it wrote")
	*sent = nil
	require.NoError(t, New[*savedAuthor](begin()).SaveRelations(author))
	assert.Equal(t, update, *sent, "another one does not")
	*sent = nil
	require.NoError(t, New[*savedAuthor](mockDS.session).SaveRelations(author))
	require.NoError(t, New[*savedAuthor](mockDS.session).SaveRelations(author))
	assert.Equal(t, update, *sent)

	genre := read(t, mockDS.session, &savedGenre{ID: 3})
	book.Genres = []savedGenre{*genre}
	book.GetMeta().SetRelationLoaded("Genres", &RelationMeta{links: joinRows{owner: "n1", related: map[string]any{}}})
	link := "INSERT INTO saved_book_genres (saved_book_id, saved_genre_id) VALUES (?, ?) ON CONFLICT (saved_book_id, saved_genre_id) DO NOTHING"
	for _, tx := range []ownSession{begin(), begin()} {
		*sent = nil
		require.NoError(t, New[*savedBook](tx).SaveRelations(book))
		assert.Contains(t, *sent, link, "join rows too")
	}
}

// TestALinkIsACascadeOnAnExternalSchema: the author is not changed, and neither is the book,
// but the book gets another author.
func TestALinkIsACascadeOnAnExternalSchema(t *testing.T) {
	type shelf struct {
		BaseEntity
		ID     int64
		BookID int64
		Book   *savedBook
	}
	mockDS, sent := answering(t, externalSchema, nil)
	db := mockDS.session
	hold := func(author *savedAuthor) *shelf {
		return read(t, db, &shelf{ID: 1, BookID: 2, Book: read(t, db, &savedBook{ID: 2, AuthorID: 7, Author: author})})
	}
	require.NoError(t, New[*shelf](db).SaveRelations(hold(read(t, db, &savedAuthor{ID: 7}))))
	err := New[*shelf](db).SaveRelations(hold(read(t, db, &savedAuthor{ID: 8})))
	assert.ErrorIs(t, err, dbCore.ErrExternalSchema)
	assert.ErrorContains(t, err, `"Book"`)
	assert.Empty(t, *sent)
}

func TestAWriteOfSomeColumnsIsNoted(t *testing.T) {
	mockDS, sent := answering(t, dbCore.DataSourcePolicy{}, nil)
	db := mockDS.session
	book := read(t, db, &savedBook{ID: 1, AuthorID: 7, Title: "one"})
	book.Title = "two"
	book.GetMeta().DirtyColumns = map[string]bool{"title": true}
	require.NoError(t, New[*savedBook](db).Save(book))
	book.GetMeta().DirtyColumns = nil
	*sent = nil
	author := read(t, db, &savedAuthor{ID: 7, Books: []*savedBook{book}})
	require.NoError(t, New[*savedAuthor](db).SaveRelations(author))
	assert.Empty(t, *sent)
	book.Title = "one"
	require.NoError(t, New[*savedAuthor](db).SaveRelations(author))
	assert.Len(t, *sent, 1, "back to what it was when it was read is a change too")
}

type versioned struct {
	BaseEntity
	ID        int64
	BookID    int64
	Book      *savedBook
	Version   int64 `gorm:"->" grgorm:"readback"`
	UpdatedAt time.Time
	DeletedAt gorm.DeletedAt
}

// TestEveryUpdateReadsBack: a link that is stored by itself, and a soft delete, change the row as any
// update does. The entity kept the version from before, and its next guarded save conflicted.
func TestEveryUpdateReadsBack(t *testing.T) {
	mockDS, sent := answering(t, dbCore.DataSourcePolicy{}, nil)
	db := mockDS.session
	version := 10
	db.executor.queryOneFunc = func(_ context.Context, q dbCore.IQueryBuilder, dest any) dbCore.QueryResult {
		sql, _, err := q.ToSQL()
		require.NoError(t, err)
		*sent = append(*sent, sql)
		version++
		*dest.(*map[string]any) = map[string]any{"version": version}
		return dbCore.QueryResult{Found: true, RowsAffected: 1}
	}
	entity := read(t, db, &versioned{ID: 1, BookID: 2, Version: 10, Book: read(t, db, &savedBook{ID: 3})})
	require.NoError(t, New[*versioned](db).SaveRelations(entity))
	assert.EqualValues(t, 11, entity.Version)
	assert.WithinDuration(t, time.Now(), entity.UpdatedAt, time.Minute)
	require.NoError(t, New[*versioned](db).Delete(entity))
	assert.EqualValues(t, 12, entity.Version)
	assert.Equal(t, []string{
		"UPDATE versioneds SET book_id = ?, updated_at = ? WHERE id = ? AND deleted_at IS NULL RETURNING version",
		"UPDATE versioneds SET deleted_at = ? WHERE id = ? AND deleted_at IS NULL RETURNING version",
	}, *sent)
	assert.False(t, needsWrite(db, entity, mustSchema(t, entity)))
}

// tags has a value when it is nil, and sealed one that is another each time.
type tags []string

func (l tags) Value() (driver.Value, error) {
	if l == nil {
		return "[]", nil
	}
	return "[…]", nil
}

type sealed struct{ plain string }

var seals int

func (s sealed) Value() (driver.Value, error) {
	seals++
	return seals, nil
}

func TestASnapshotSeesEveryChange(t *testing.T) {
	type row struct {
		BaseEntity
		ID      int64
		Tags    tags `gorm:"type:text"`
		Sealed  sealed
		Options map[string]any `gorm:"serializer:json"`
		Labels  []string       `gorm:"serializer:json"`
		At      *time.Time
		Raw     []byte
		Score   float64
	}
	at := time.Now()
	fresh := func() *row {
		return &row{ID: 1, Options: map[string]any{"a": 1, "b": []any{"x"}}, Labels: []string{"l"}, At: &at, Sealed: sealed{"s"}}
	}
	s := mustSchema(t, &row{})
	seals = 0 // gorm asks for one, to learn the type
	taken := takeSnapshot(s, structOf(fresh()))
	assert.True(t, taken.unchanged(s, structOf(fresh())))
	elsewhere := at.In(time.FixedZone("x", 3600)).Round(0)
	same := fresh()
	same.At = &elsewhere
	assert.True(t, taken.unchanged(s, structOf(same)), "one instant is one value")
	assert.Zero(t, seals, "Value is not called to look at an entity")

	later := at.Add(1)
	for name, change := range map[string]func(*row){
		"an empty list":     func(r *row) { r.Tags = tags{} },
		"a hidden field":    func(r *row) { r.Sealed.plain = "t" },
		"in a map":          func(r *row) { r.Options["b"] = []any{"y"} },
		"in a slice":        func(r *row) { r.Labels[0] = "m" },
		"behind a pointer":  func(r *row) { r.At = &later },
		"no pointer":        func(r *row) { r.At = nil },
		"empty for NULL":    func(r *row) { r.Raw = []byte{} },
		"a number":          func(r *row) { r.Score = -1 },
		"another type in a": func(r *row) { r.Options["a"] = int64(1) },
	} {
		changed := fresh()
		change(changed)
		assert.False(t, taken.unchanged(s, structOf(changed)), name)
		assert.True(t, taken.sameKey(s, structOf(changed)), name)
	}
	moved := fresh()
	moved.ID = 2
	assert.False(t, taken.sameKey(s, structOf(moved)))

	text, ok := digest(tags(nil))
	assert.True(t, ok)
	assert.Equal(t, "s[]", text, "a nil slice can have a value")
}

// TestAParentHeldByValueMoves: the relation was compared by its address, which is another one in a
// copy of the struct.
func TestAParentHeldByValueMoves(t *testing.T) {
	type label struct {
		BaseEntity
		ID      int64
		GenreID int64
		Genre   savedGenre
	}
	mockDS, sent := answering(t, dbCore.DataSourcePolicy{}, func(dest any) {
		*dest.(*[]*savedGenre) = []*savedGenre{{ID: 1, Name: "one"}}
	})
	labels := New[*label](mockDS.session)
	held := read(t, mockDS.session, &label{ID: 5, GenreID: 1})
	require.NoError(t, labels.LoadRelation(held, "Genre"))
	moved := *held
	moved.GenreID = 2
	*sent = nil
	require.NoError(t, labels.Save(&moved))
	assert.EqualValues(t, 2, moved.GenreID, "the key that was changed is what counts")
	assert.Equal(t, []string{"UPDATE labels SET genre_id = ? WHERE id = ?"}, *sent)
}

func TestAGuardIsAskedBeforeParentsAreWritten(t *testing.T) {
	mockDS, sent := answering(t, dbCore.DataSourcePolicy{}, nil)
	book := read(t, mockDS.session, &savedBook{ID: 1, Author: &savedAuthor{Name: "new"}})
	assert.ErrorIs(t, New[*savedBook](mockDS.session).UpdateExisting(book), ErrRowGone)
	assert.Equal(t, []string{"SELECT id FROM saved_books WHERE id = ? LIMIT 1"}, *sent)
}

// inline has its meta by value, as a model that declares the field itself may.
type inline struct {
	Meta  EntityMeta `gorm:"-"`
	ID    int64
	Title string
}

func (e *inline) GetMeta() *EntityMeta     { return &e.Meta }
func (e *inline) SetMeta(meta *EntityMeta) { e.Meta = *meta }

// TestACopyThatHoldsItsMetaByValueIsLoaded: what was noted went to a meta that the entity had no part
// in, so it was inserted a second time.
func TestACopyThatHoldsItsMetaByValueIsLoaded(t *testing.T) {
	mockDS, sent := answering(t, dbCore.DataSourcePolicy{}, nil)
	entities := New[*inline](mockDS.session)
	entity := &inline{Title: "a"}
	require.NoError(t, entities.Create(entity))
	entity.ID = 0
	require.NoError(t, entities.Create(entity))
	entity.Title = "b"
	require.NoError(t, entities.Save(entity))
	assert.Equal(t, []string{"INSERT INTO inlines (title) VALUES (?) RETURNING id",
		"INSERT INTO inlines (title) VALUES (?) RETURNING id", "UPDATE inlines SET title = ? WHERE id = ?"}, *sent)
}

// inTransactionOf runs fn as Transaction does, and rolls back.
func inTransactionOf(session *MockSession, fn func(tx dbCore.ISession)) {
	open := &transaction{}
	fn(&transactionSession{ISession: session, open: open, tx: &mockTransaction{MockExecutor: session.executor, session: session}})
	open.end(false)
}

// TestARetryOnAnExternalSchema: the first save wrote nothing but the order, so it was let through,
// and the retry was refused.
func TestARetryOnAnExternalSchema(t *testing.T) {
	mockDS, sent := answering(t, externalSchema, func(dest any) {
		*dest.(*[]*savedGenre) = []*savedGenre{{ID: 1, Name: "one"}}
	})
	books := New[*savedBook](mockDS.session)
	book := read(t, mockDS.session, &savedBook{ID: 5, AuthorID: 7, Title: "t"})
	require.NoError(t, books.LoadRelation(book, "Genres"))
	inTransactionOf(mockDS.session, func(tx dbCore.ISession) { require.NoError(t, New[*savedBook](tx).Save(book)) })
	require.NoError(t, books.Save(book))
	require.NoError(t, New[*savedBook](ownSession{mockDS.session,
		&mockTransaction{MockExecutor: mockDS.session.executor, session: mockDS.session}}).Save(book))
	*sent = nil
	require.NoError(t, books.Save(book))
	assert.Equal(t, []string{"UPDATE saved_books SET author_id = ?, title = ? WHERE id = ?"}, *sent)
}

// TestARollbackLeavesWhatTheCallerSet: only what the ORM set, and nobody changed since, is taken back.
func TestARollbackLeavesWhatTheCallerSet(t *testing.T) {
	type copyOfBook struct {
		BaseEntity
		ID     int64
		BookID *int64
		Book   *savedBook
		Shelf  string
	}
	mockDS, _ := answering(t, dbCore.DataSourcePolicy{}, nil)
	first := &savedBook{ID: 1}
	held := read(t, mockDS.session, &copyOfBook{ID: 9, BookID: &first.ID})
	fresh := &copyOfBook{Shelf: "a"}
	inTransactionOf(mockDS.session, func(tx dbCore.ISession) {
		held.Book = &savedBook{Title: "new"}
		require.NoError(t, New[*copyOfBook](tx).Save(held))
		assert.Equal(t, held.Book.ID, *held.BookID)
		require.NoError(t, New[*copyOfBook](tx).Save(fresh))
		fresh.ID, fresh.Shelf = 77, "b"
	})
	assert.EqualValues(t, 1, first.ID, "the key that the foreign key pointed at is not written")
	assert.Same(t, &first.ID, held.BookID)
	assert.Zero(t, held.Book.ID)
	assert.False(t, held.Book.GetMeta().IsLoaded)
	assert.True(t, held.GetMeta().IsLoaded)
	assert.EqualValues(t, 77, fresh.ID)
	assert.Equal(t, "b", fresh.Shelf)
	assert.False(t, fresh.GetMeta().IsLoaded)

	inTransactionOf(mockDS.session, func(tx dbCore.ISession) {
		held.Book = &savedBook{Title: "new"}
		require.NoError(t, New[*copyOfBook](tx).Save(held))
		held.Book = nil
		*held.BookID = 2
	})
	assert.EqualValues(t, 2, *held.BookID, "changed through its pointer")
}

// TestAnEntityWithoutARowEndsTheSave: the link to it waited for a row it never got, and was put off
// again and again.
func TestAnEntityWithoutARowEndsTheSave(t *testing.T) {
	mockDS, sent := answering(t, dbCore.DataSourcePolicy{}, nil)
	db := mockDS.session
	member := &clubMember{ID: 1}
	member.Clubs = []*clubOfMember{{Name: "a", Members: []*clubMember{member}}}
	require.NoError(t, New[*clubMember](db).SaveRelations(member))
	assert.Contains(t, *sent, "INSERT INTO club_members (club_id, member_id) VALUES (?, ?) ON CONFLICT (club_id, member_id) DO NOTHING")
	assert.False(t, member.GetMeta().IsLoaded, "nobody read or stored it")

	nameless := &clubMember{}
	nameless.Main = &clubOfMember{Name: "b", Members: []*clubMember{nameless}}
	assert.ErrorContains(t, New[*clubMember](db).SaveRelations(nameless), `"Members"`)
}

type clubMember struct {
	BaseEntity
	ID     int64
	MainID int64
	Main   *clubOfMember
	Clubs  []*clubOfMember `gorm:"many2many:club_members;joinForeignKey:member_id;joinReferences:club_id"`
}

type clubOfMember struct {
	BaseEntity
	ID      int64
	Name    string
	Members []*clubMember `gorm:"many2many:club_members;joinForeignKey:club_id;joinReferences:member_id"`
}

// TestAZeroPartOfAKey: lines may be numbered from 0.
func TestAZeroPartOfAKey(t *testing.T) {
	type line struct {
		BaseEntity
		AuthorID int64 `gorm:"primaryKey;autoIncrement:false"`
		LineNo   int64 `gorm:"primaryKey;autoIncrement:false"`
	}
	type page struct {
		BaseEntity
		ID         int64
		LineAuthor int64
		LineNumber int64
		Line       *line `gorm:"foreignKey:LineAuthor,LineNumber;references:AuthorID,LineNo"`
	}
	mockDS, sent := answering(t, dbCore.DataSourcePolicy{}, nil)
	db := mockDS.session
	there := int64(1)
	db.executor.countRawFunc = func(context.Context, string, ...any) (int64, error) { return there, nil }
	pages := New[*page](db)
	held := read(t, db, &page{ID: 1, LineAuthor: 3, Line: read(t, db, &line{AuthorID: 3})})
	require.NoError(t, pages.Save(held))
	assert.Len(t, *sent, 1)
	*sent = nil
	there = 0
	for _, page := range []*page{held, {}} { // a zero that was not read, over a key and over a zero
		page.Line = read(t, db, &line{LineNo: 4})
		assert.ErrorContains(t, pages.Save(page), "read without its key")
		assert.Empty(t, *sent)
	}
}

// TestWhatIsLinkedIsLeftAsItIs: the second save of the same thing replaced the relations of a row
// that the first had only linked.
func TestWhatIsLinkedIsLeftAsItIs(t *testing.T) {
	mockDS, sent := answering(t, dbCore.DataSourcePolicy{}, nil)
	db := mockDS.session
	db.executor.countRawFunc = func(context.Context, string, ...any) (int64, error) { return 1, nil }
	type loan struct {
		BaseEntity
		ID     int64
		BookID int64
		Book   *savedBook
	}
	held := read(t, db, &loan{ID: 1, Book: &savedBook{ID: 2, Genres: []savedGenre{{ID: 3}}}})
	for range 2 {
		require.NoError(t, New[*loan](db).SaveRelations(held))
	}
	assert.Equal(t, []string{"UPDATE loans SET book_id = ? WHERE id = ?"}, *sent)

	*sent = nil
	held.Book.Title = "two"
	require.NoError(t, New[*loan](db).SaveRelations(held))
	assert.Equal(t, []string{"UPDATE saved_books SET title = ? WHERE id = ?"}, *sent, "the author is not known")
	*sent = nil
	require.NoError(t, New[*loan](db).SaveRelations(held))
	assert.Empty(t, *sent)
	require.NoError(t, New[*savedBook](db).Save(held.Book))
	assert.Contains(t, *sent, "UPDATE saved_books SET author_id = ?, title = ? WHERE id = ?", "saved itself, it is written whole")
}

// hooked has a hook that fills what is empty.
type hooked struct {
	BaseEntity
	ID     int64
	Name   string
	Slug   string
	Status string
}

func (h *hooked) BeforeSave(*gorm.DB) error {
	h.Slug = "slug of " + h.Name
	if h.Status == "" {
		h.Status = "draft"
	}
	return nil
}

func TestAHookFillsNoColumnOfARowThatWasNotRead(t *testing.T) {
	type holder struct {
		BaseEntity
		ID       int64
		HookedID int64
		Hooked   *hooked
	}
	mockDS, sent := answering(t, dbCore.DataSourcePolicy{}, nil)
	db := mockDS.session
	db.executor.countRawFunc = func(context.Context, string, ...any) (int64, error) { return 1, nil }
	held := read(t, db, &holder{ID: 1, HookedID: 2, Hooked: &hooked{ID: 2, Slug: "s"}})
	require.NoError(t, New[*holder](db).SaveRelations(held))
	held.Hooked.Name = "n"
	require.NoError(t, New[*holder](db).SaveRelations(held))
	require.NoError(t, New[*holder](db).SaveRelations(held))
	assert.Equal(t, []string{"UPDATE hookeds SET name = ?, slug = ? WHERE id = ?"}, *sent)
}
