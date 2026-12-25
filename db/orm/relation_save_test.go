package orm

import (
	"context"
	"testing"
	"time"

	dbCore "github.com/osbits/gorgany/v2/db/sql/core"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

// What saving and loading relations sends, statement by statement. e2e/tests/live_orm_relations_test.go
// runs the same against the engines.

type savedAuthor struct {
	BaseEntity
	ID    int64
	Name  string
	Books []*savedBook `gorm:"foreignKey:AuthorID"`
}

type savedBook struct {
	BaseEntity
	ID       int64
	AuthorID int64
	Author   *savedAuthor
	Title    string
	Genres   []savedGenre `gorm:"many2many:saved_book_genres;"`
}

type savedGenre struct {
	BaseEntity
	ID        int64
	Name      string
	DeletedAt gorm.DeletedAt
}

// savedLine's key holds the key of what it belongs to.
type savedLine struct {
	BaseEntity
	BookID int64      `gorm:"primaryKey;autoIncrement:false"`
	No     int64      `gorm:"primaryKey;autoIncrement:false"`
	Book   *savedBook `gorm:"foreignKey:BookID"`
}

// answering returns a session that records what it is sent, hands out keys from 100, and answers
// reads with what rows puts into the destination.
func answering(t *testing.T, policy dbCore.DataSourcePolicy, rows func(dest any)) (*MockDataSource, *[]string) {
	t.Helper()
	mockDS, sent := cascadeSession(t, policy)
	next := 99
	mockDS.session.executor.queryOneFunc = func(_ context.Context, q dbCore.IQueryBuilder, dest any) dbCore.QueryResult {
		sql, _, err := q.ToSQL()
		require.NoError(t, err)
		*sent = append(*sent, sql)
		if generated, ok := dest.(*map[string]any); ok {
			next++
			*generated = map[string]any{"id": next}
		} else if rows != nil {
			rows(dest)
		}
		return dbCore.QueryResult{Found: true, RowsAffected: 1}
	}
	return mockDS, sent
}

func loadedEntity[T EntityWithMeta](entity T) T {
	entity.GetMeta().IsLoaded = true
	return entity
}

func TestSaveWritesWhatAnEntityBelongsToFirst(t *testing.T) {
	mockDS, sent := answering(t, dbCore.DataSourcePolicy{}, nil)
	book := &savedBook{Title: "t", Author: &savedAuthor{Name: "a"}}
	require.NoError(t, New[*savedBook](mockDS.session).Save(book))
	assert.Equal(t, []string{
		"INSERT INTO saved_authors (name) VALUES (?) RETURNING id",
		"INSERT INTO saved_books (author_id, title) VALUES (?, ?) RETURNING id",
	}, *sent)
	assert.EqualValues(t, 100, book.AuthorID)
}

func TestACascadeSkipsWhatHasNotChanged(t *testing.T) {
	mockDS, sent := answering(t, dbCore.DataSourcePolicy{}, func(dest any) {
		*dest.(*[]*savedBook) = []*savedBook{{ID: 1, AuthorID: 7, Title: "one"}, {ID: 2, AuthorID: 7, Title: "two"}}
	})
	authors := New[*savedAuthor](mockDS.session)
	author := loadedEntity(&savedAuthor{ID: 7, Name: "a"})
	require.NoError(t, authors.LoadRelation(author, "Books"))
	*sent = nil

	author.Books[1].Title = "changed"
	author.Books = append(author.Books, &savedBook{Title: "three"})
	require.NoError(t, authors.Save(author))
	assert.Equal(t, []string{
		"UPDATE saved_authors SET name = ? WHERE id = ?",
		"UPDATE saved_books SET author_id = ?, title = ? WHERE id = ?",
		"INSERT INTO saved_books (author_id, title) VALUES (?, ?) RETURNING id",
	}, *sent)

	*sent = nil
	require.NoError(t, authors.Save(author))
	assert.Len(t, *sent, 1, "all three hold what their rows do now")

	*sent = nil
	require.NoError(t, New[*savedAuthor](mockDS.session).Save(loadedEntity(&savedAuthor{ID: 8, Books: author.Books[:1]})))
	assert.Equal(t, "UPDATE saved_books SET author_id = ?, title = ? WHERE id = ?", (*sent)[1], "a book moved to another author")
}

func TestALoadedManyToManyWritesTheDifference(t *testing.T) {
	load := func(t *testing.T, policy dbCore.DataSourcePolicy) (*MockDataSource, *[]string, *savedBook) {
		mockDS, sent := answering(t, policy, func(dest any) {
			*dest.(*[]*savedGenre) = []*savedGenre{{ID: 1, Name: "one"}, {ID: 2, Name: "two"}}
		})
		book := loadedEntity(&savedBook{ID: 5})
		require.NoError(t, New[*savedBook](mockDS.session).LoadRelation(book, "Genres"))
		require.Len(t, book.Genres, 2)
		*sent = nil
		return mockDS, sent, book
	}

	mockDS, sent, book := load(t, dbCore.DataSourcePolicy{})
	books := New[*savedBook](mockDS.session)
	require.NoError(t, books.SaveRelations(book))
	assert.Empty(t, *sent, "nothing gained or lost")

	book.Genres = []savedGenre{book.Genres[1], {Name: "three"}}
	require.NoError(t, books.SaveRelations(book))
	assert.Equal(t, []string{
		"INSERT INTO saved_genres (name, deleted_at) VALUES (?, ?) RETURNING id",
		"INSERT INTO saved_book_genres (saved_book_id, saved_genre_id) VALUES (?, ?) ON CONFLICT (saved_book_id, saved_genre_id) DO NOTHING",
		"DELETE FROM saved_book_genres WHERE saved_book_id = ? AND saved_genre_id IN (?)",
	}, *sent)
	assert.EqualValues(t, 100, book.Genres[1].ID, "a genre held by value gets its key")

	*sent = nil
	book.Genres = nil
	require.NoError(t, books.SaveRelations(book))
	assert.Equal(t, []string{"DELETE FROM saved_book_genres WHERE saved_book_id = ? AND saved_genre_id IN (?, ?)"}, *sent)

	t.Run("external schema", func(t *testing.T) {
		mockDS, sent, book := load(t, externalSchema)
		require.NoError(t, New[*savedBook](mockDS.session).SaveRelations(book), "a relation that was only read is no cascade")
		assert.Empty(t, *sent)
		book.Genres = book.Genres[:1]
		assert.ErrorIs(t, New[*savedBook](mockDS.session).SaveRelations(book), dbCore.ErrExternalSchema)
	})
}

func TestALinkDoesNotChangeTheKeyOfARow(t *testing.T) {
	mockDS, sent := answering(t, dbCore.DataSourcePolicy{}, nil)
	line := loadedEntity(&savedLine{BookID: 1, No: 1, Book: loadedEntity(&savedBook{ID: 2})})
	line.Book.GetMeta().snapshot = takeSnapshot(context.Background(), mustSchema(t, line.Book), structOf(line.Book))
	err := New[*savedLine](mockDS.session).Save(line)
	assert.ErrorContains(t, err, `primary key column "book_id"`)
	assert.Empty(t, *sent)

	require.NoError(t, New[*savedLine](mockDS.session).Save(&savedLine{No: 1, Book: line.Book}), "a new row takes its key")
	assert.Equal(t, []string{"INSERT INTO saved_lines (book_id, no) VALUES (?, ?) RETURNING book_id, no"}, *sent)
}

func TestALoadedEntityIsNotCalledLoadedWithAParent(t *testing.T) {
	mockDS, sent := answering(t, dbCore.DataSourcePolicy{}, func(any) {})
	book := loadedEntity(&savedBook{ID: 1})
	require.NoError(t, New[*savedBook](mockDS.session).LoadRelation(book, "Author"))
	assert.Nil(t, book.Author, "no row, no author")
	assert.Equal(t, []string{"SELECT * FROM saved_authors WHERE id = ?"}, *sent)
	assert.True(t, book.GetMeta().IsRelationLoaded("Author"))
}

// TestAKeyThatIsSpelledDifferentlyIsReadByItself: a database whose collation ignores case returns
// one row for "ABC" and "abc", and it does not say which of the two it is for.
func TestAKeyThatIsSpelledDifferentlyIsReadByItself(t *testing.T) {
	type coded struct {
		BaseEntity
		Code string `gorm:"primaryKey"`
	}
	type holder struct {
		BaseEntity
		ID       int64
		ItemCode string
		Item     *coded `gorm:"foreignKey:ItemCode"`
	}
	for name, codes := range map[string][2]string{"two spellings": {"ABC", "abc"}, "the row's own": {"abc ", "x"}} {
		t.Run(name, func(t *testing.T) {
			mockDS := NewMockDataSource()
			recorder := recordFinds(t, mockDS, func(args []any, dest any) {
				*dest.(*[]*coded) = []*coded{{Code: "abc"}}
			})
			holders := []*holder{{ID: 1, ItemCode: codes[0]}, {ID: 2, ItemCode: codes[1]}}
			preload(t, mockDS, holders, "Item", nil)
			for _, held := range holders {
				require.NotNil(t, held.Item)
			}
			assert.Equal(t, []any{codes[1]}, recorder.args[len(recorder.args)-1], "each in a query of its own")
		})
	}
}

func TestDeleteMarksARowThatCanBeMarked(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	defer func(old func() time.Time) { clock = old }(clock)
	clock = func() time.Time { return at }

	mockDS, sent := answering(t, dbCore.DataSourcePolicy{}, nil)
	genres := New[*savedGenre](mockDS.session)
	genre := loadedEntity(&savedGenre{ID: 3})
	require.NoError(t, genres.Delete(genre))
	assert.Equal(t, at, genre.DeletedAt.Time)
	genre.DeletedAt = gorm.DeletedAt{}
	require.NoError(t, genres.Unscoped().Save(genre))
	require.NoError(t, genres.Unscoped().Delete(genre))
	assert.Equal(t, []string{
		"UPDATE saved_genres SET deleted_at = ? WHERE id = ? AND deleted_at IS NULL",
		"UPDATE saved_genres SET deleted_at = ?, name = ? WHERE id = ?",
		"DELETE FROM saved_genres WHERE id = ?",
	}, *sent)
}

func TestDigestIsTheSameWhateverTypeHoldsAValue(t *testing.T) {
	type named string
	five, text := int64(5), "a"
	for _, same := range [][]any{
		{5, five, &five, uint8(5), int32(5)},
		{"a", &text, named("a"), []byte("a")},
		{nil, (*int64)(nil), gorm.DeletedAt{}, []byte(nil)},
	} {
		want, ok := digest(same[0])
		require.True(t, ok)
		for _, value := range same[1:] {
			got, ok := digest(value)
			assert.True(t, ok)
			assert.Equal(t, want, got, "%T", value)
		}
	}
	one, _ := digestAll([]any{"a", "bc"})
	other, _ := digestAll([]any{"ab", "c"})
	assert.NotEqual(t, one, other)
	_, ok := digest(struct{ A int }{1})
	assert.False(t, ok)
}

func mustSchema(t *testing.T, entity any) *schema.Schema {
	t.Helper()
	s, err := keySchema(entity)
	require.NoError(t, err)
	return s
}
