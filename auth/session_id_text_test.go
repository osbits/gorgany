package auth

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/osbits/gorgany/v2/app/core"
	"github.com/osbits/gorgany/v2/db/orm"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var cookieValue = strings.Repeat("0123456789abcdef", 4)

func TestShortId(t *testing.T) {
	for id, want := range map[string]string{
		cookieValue:       "01234567...",
		cookieValue[:32]:  "01234567...",
		cookieValue[:31]:  "(id not shown)",
		"":                "(id not shown)",
		"token-of-an-app": "(id not shown)",
	} {
		assert.Equal(t, want, shortId(id))
	}
}

func TestWithoutId(t *testing.T) {
	assert.NoError(t, withoutId(nil, cookieValue))

	other := errors.New("connection refused")
	assert.Same(t, other, withoutId(other, cookieValue))
	assert.Same(t, other, withoutId(other, ""))
	assert.Same(t, other, withoutId(other, "e"), "a short one may be anything in the text")

	err := withoutId(fmt.Errorf("%w: sessions where id = %s, twice %s", orm.ErrRowGone, cookieValue, cookieValue), cookieValue)
	assert.Equal(t, orm.ErrRowGone.Error()+": sessions where id = 01234567..., twice 01234567...", err.Error())
	assert.ErrorIs(t, err, orm.ErrRowGone)

	assert.EqualError(t, withoutId(errors.New("id = token-of-an-app"), "token-of-an-app"), "id = (id not shown)")

	long := cookieValue + cookieValue
	assert.EqualError(t, withoutId(errors.New("Duplicate entry '"+long[:64]+"' for key"), long),
		"Duplicate entry '01234567...' for key", "MySQL shows 64 characters of it")
}

// TestNoErrorHasTheCookieOfTheUser, whatever the store says of the row it could not write or delete.
func TestNoErrorHasTheCookieOfTheUser(t *testing.T) {
	fromTheDatabase := fmt.Errorf("orm: gone: sessions where id = %s", cookieValue)
	expiry := time.Now().Add(time.Hour)

	repo := newFakeSessionRepo()
	mediator := NewDbSessionMediator(repo)
	factory := NewDbSessionFactory()
	factory.SetMediator(mediator)
	storage := &DbSessionStorage{sessionLifetime: time.Hour, mediator: mediator}
	session := factory.CreateSession(cookieValue, expiry)

	said := map[string]error{}
	repo.saveErr = fromTheDatabase
	said["create"] = storage.AddSession(session)
	repo.saveErr = nil
	require.NoError(t, storage.AddSession(session))
	repo.saveErr = fromTheDatabase
	said["update"] = storage.AddSession(session)
	session.SetItem("k", "v")
	said["write-through"] = core.PendingWriteError(session)
	repo.saveErr, repo.deleteErr = nil, fromTheDatabase
	said["delete"] = storage.DeleteSessionById(cookieValue)
	_, said["revoke"] = storage.RevokeSession(cookieValue)
	repo.deleteErr = nil
	require.NoError(t, storage.DeleteSessionById(cookieValue))
	said["revoked"] = storage.AddSession(session)

	memory := NewMemorySession(time.Hour)
	inMemory := NewSession(cookieValue, expiry)
	require.NoError(t, memory.AddSession(inMemory))
	require.NoError(t, memory.DeleteSessionById(cookieValue))
	said["revoked in memory"] = memory.AddSession(inMemory)

	for operation, err := range said {
		require.Error(t, err, operation)
		assert.NotContains(t, err.Error(), cookieValue, operation)
		assert.Contains(t, err.Error(), "session 01234567...", operation)
	}
}

// mayBePrinted is what the messages of this package have besides text and shortId. It lists what is allowed, and
// not what an identifier is called: that list was incomplete once, and the identifier was in the log.
var mayBePrinted = map[string]bool{
	// errors
	"err": true, "findErr": true, "passErr": true, "refusal": true, "revokeErr": true,
	"errAlreadyRevoked": true, "ErrRevocationPending": true, "orm.ErrRowGone": true,
	// numbers, and names from the configuration
	"MinJwtSecretLength": true, "SessionIdMaxLength": true, "SessionSweepMaxBatches": true, "batch": true,
	"lateCheckLimit": true, "len(distinct)": true, "len(secret)": true, "sessionConflictRetries + 1": true,
	"stillOwed": true, "ConfigSessionCookieSecure": true, "core.DefaultKeyInRegistrar": true, "name": true,
	"reason": true, "sessionCookieFormReason()": true, "value": true,
	// the user, whose identifier opens nothing
	"user.GetId()": true,
	// printed with %T
	"claims[\"username\"]": true, "session": true, "t.Claims": true, "token.Claims": true,
	// a placeholder that nothing was put in for, "${JWT_SECRET}"
	"secret": true,
}

// TestEveryMessageShortensTheId reads the source: a message of a rare failure has no other test.
func TestEveryMessageShortensTheId(t *testing.T) {
	files, err := filepath.Glob("*.go")
	require.NoError(t, err)
	messages := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		set := token.NewFileSet()
		file, err := parser.ParseFile(set, name, nil, 0)
		require.NoError(t, err)
		ast.Inspect(file, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok || !writesText(call) {
				return true
			}
			messages++
			for _, argument := range call.Args {
				for _, part := range partsOf(argument) {
					printed := types.ExprString(part)
					if !strings.HasPrefix(printed, "shortId(") && !strings.HasPrefix(printed, "withoutId(") && !mayBePrinted[printed] {
						t.Errorf("%s: may %s be in a log? If it is the id of a session, the value of its cookie, "+
							"pass shortId of it. If not, add it to mayBePrinted", set.Position(part.Pos()), printed)
					}
				}
			}
			return true
		})
	}
	assert.Greater(t, messages, 30, "nothing was checked")
}

// writesText is true for errors and for the methods of the logger, but not for fmt.Sprintf, which also makes
// values that are stored.
func writesText(call *ast.CallExpr) bool {
	function, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	switch function.Sel.Name {
	case "Errorf", "Warnf", "Infof", "Debugf", "Panicf", "Warn", "Info", "Debug", "Panic":
		return true
	case "Error":
		return len(call.Args) > 0
	case "New":
		return types.ExprString(function.X) == "errors"
	}
	return false
}

// partsOf returns what a text is put together from, without the literals.
func partsOf(argument ast.Expr) []ast.Expr {
	switch e := argument.(type) {
	case *ast.BasicLit:
		return nil
	case *ast.BinaryExpr:
		if left, right := partsOf(e.X), partsOf(e.Y); len(left) == 0 || len(right) == 0 {
			if number, ok := e.Y.(*ast.BasicLit); ok && number.Kind != token.STRING {
				return []ast.Expr{e}
			}
			return append(left, right...)
		}
	}
	return []ast.Expr{argument}
}
