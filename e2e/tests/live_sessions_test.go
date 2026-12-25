//go:build livedb

package e2e

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/osbits/gorgany/v2/app/core"
	"github.com/osbits/gorgany/v2/auth"
	"github.com/osbits/gorgany/v2/db/migration"
	"github.com/osbits/gorgany/v2/db/orm"
	dbCore "github.com/osbits/gorgany/v2/db/sql/core"
	mysqlv2 "github.com/osbits/gorgany/v2/db/sql/gorm/mysql/v2"
	pgv2 "github.com/osbits/gorgany/v2/db/sql/gorm/postgres/v2"
	grghttp "github.com/osbits/gorgany/v2/http"
	"github.com/osbits/gorgany/v2/provider"
	"github.com/osbits/gorgany/v2/service"
)

// sessionEngines are the engines with a fresh sessions table. MySQL's clock is five hours ahead
// of the UTC the datasource writes.
func sessionEngines(t *testing.T, run func(t *testing.T, g *gorm.DB)) {
	everyEngine(t, func(t *testing.T, _ string, g *gorm.DB) {
		require.NoError(t, g.Exec(`DROP TABLE IF EXISTS sessions`).Error)
		t.Cleanup(func() { assert.NoError(t, g.Exec(`DROP TABLE IF EXISTS sessions`).Error) })
		require.NoError(t, migration.NewSessionsMigration().Up()(g))
		require.NoError(t, migration.NewSessionsVersionMigration().Up()(g))
		run(t, g)
	})
}

// everyEngine runs a test on each engine, configured as the default datasource.
func everyEngine(t *testing.T, run func(t *testing.T, engine string, g *gorm.DB)) {
	eastern := func() map[string]any {
		cfg := mysqlConfig()
		cfg["options"] = map[string]any{"time_zone": "'+05:00'"}
		return cfg
	}
	for _, engine := range []struct {
		name   string
		config func() map[string]any
		open   func(*testing.T, map[string]any) dbCore.IDataSource
	}{
		{"postgres", pgConfig, func(t *testing.T, cfg map[string]any) dbCore.IDataSource {
			return waitForDatasource(t, func() (dbCore.IDataSource, error) { return pgv2.NewDataSource(cfg) })
		}},
		{"mysql", eastern, func(t *testing.T, cfg map[string]any) dbCore.IDataSource {
			requireMySQL(t)
			return waitForDatasource(t, func() (dbCore.IDataSource, error) { return mysqlv2.NewDataSource(cfg) })
		}},
		{"sqlserver", mssqlConfig, mssqlDataSource},
	} {
		t.Run(engine.name, func(t *testing.T) {
			g := gormOf(t, engine.open(t, engine.config()))

			previous := viper.Get("databases")
			viper.Set("databases", map[string]any{"default": engine.config()})
			t.Cleanup(func() { viper.Set("databases", previous) })

			run(t, engine.name, g)
		})
	}
}

type sessionServer struct {
	repository *auth.DbSessionRepository
	storage    *auth.DbSessionStorage
	strategy   *auth.StandardAuthStrategy
}

// newSessionServer is an application server with its own container and connections.
func newSessionServer(t *testing.T) sessionServer {
	t.Helper()
	c := service.NewContainer()
	provider.NewDbProvider().Register(c)
	var dbContext core.IDBContext
	require.NoError(t, c.Make(&dbContext))
	t.Cleanup(func() { assert.NoError(t, dbContext.GetDataSource(core.DefaultKeyInRegistrar).Close()) })

	repository := &auth.DbSessionRepository{}
	require.NoError(t, c.Make(repository))
	mediator := auth.NewDbSessionMediator(repository)
	storage := auth.NewDbSessionStorage(time.Hour)
	factory := auth.NewDbSessionFactory()
	factory.SetMediator(mediator)
	require.NoError(t, c.SingletonLazy(func() *auth.DbSessionMediator { return mediator }))
	require.NoError(t, c.Make(storage))
	require.NoError(t, c.SingletonLazy(func() core.ISessionStorage { return storage }))
	require.NoError(t, c.SingletonLazy(func() auth.ISessionFactory { return factory }))
	require.NoError(t, c.SingletonLazy(func() *auth.CsrfService { return &auth.CsrfService{} }))
	require.NoError(t, c.SingletonLazy(func() core.IUserService { return nil }))

	strategy := &auth.StandardAuthStrategy{}
	require.NoError(t, c.Make(strategy))
	return sessionServer{repository, storage, strategy}
}

type sessionRequest struct {
	core.IMessageContext
	cookies core.ICookieManager
}

func (r *sessionRequest) GetCookieManager() core.ICookieManager { return r.cookies }
func (r *sessionRequest) GetSession() core.ISession             { return nil }

func requestWithSession(id string) context.Context {
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	request.AddCookie(&http.Cookie{Name: auth.SessionCookieName(), Value: id})
	return context.WithValue(context.Background(), core.MessageContextKey,
		&sessionRequest{cookies: grghttp.NewCookieManager(httptest.NewRecorder(), request)})
}

func insertSession(t *testing.T, g *gorm.DB, id string, active, expiry time.Time) {
	t.Helper()
	require.NoError(t, g.Exec(
		"INSERT INTO sessions (id, user_id, expiry, created_at, last_activity) VALUES (?, 'u-1', ?, ?, ?)",
		id, expiry, active, active).Error)
}

// TestTheSweepLeavesLiveSessionsInAnyTimeZone: NOW() is the local time of the MySQL server, and
// expiry was written in UTC. At UTC+5 the sweep deleted every session with less than five hours
// to live, which is every session of an application that keeps them for one.
func TestTheSweepLeavesLiveSessionsInAnyTimeZone(t *testing.T) {
	sessionEngines(t, func(t *testing.T, g *gorm.DB) {
		now := time.Now()
		insertSession(t, g, "live", now, now.Add(time.Minute))
		insertSession(t, g, "live-east", now, now.Add(time.Minute).In(time.FixedZone("", 5*3600)))
		insertSession(t, g, "over", now, now.Add(-time.Minute))
		insertSession(t, g, "over-west", now, now.Add(-time.Minute).In(time.FixedZone("", -8*3600)))

		require.NoError(t, newSessionServer(t).repository.DeleteExpired())

		var left []string
		require.NoError(t, g.Raw("SELECT id FROM sessions ORDER BY id").Scan(&left).Error)
		assert.Equal(t, []string{"live", "live-east"}, left)
	})
}

// TestSessionsMoveOnAcrossServers renews a session from several requests on two servers at once,
// and then once more while another request logs the user out.
func TestSessionsMoveOnAcrossServers(t *testing.T) {
	sessionEngines(t, func(t *testing.T, g *gorm.DB) {
		servers := []sessionServer{newSessionServer(t), newSessionServer(t)}
		idle := time.Now().Add(-40 * time.Minute)

		for round := 0; round < 10; round++ {
			id := fmt.Sprintf("old-%d", round)
			insertSession(t, g, id, idle, time.Now().Add(20*time.Minute))

			sessions := make([]core.ISession, 6)
			var wg sync.WaitGroup
			for i := range sessions {
				wg.Add(1)
				go func() {
					defer wg.Done()
					sessions[i] = servers[i%2].strategy.CurrentSession(requestWithSession(id))
				}()
			}
			wg.Wait()
			for i, session := range sessions {
				require.NotNil(t, session, "request %d lost its session", i)
				require.Equal(t, "u-1", session.GetUserId())
				require.Equal(t, sessions[0].GetId(), session.GetId())
				require.NotEqual(t, id, session.GetId())
			}

			// The old identifier ends the session it leads to, on either server.
			require.NoError(t, servers[round%2].strategy.Logout(requestWithSession(id)))
			requireNoUserSession(t, g, "after the logout")
		}

		for round := 0; round < 30; round++ {
			id := fmt.Sprintf("race-%d", round)
			insertSession(t, g, id, idle, time.Now().Add(20*time.Minute))

			var wg sync.WaitGroup
			var logout error
			wg.Add(2)
			go func() {
				defer wg.Done()
				servers[0].strategy.CurrentSession(requestWithSession(id))
			}()
			go func() {
				defer wg.Done()
				time.Sleep(time.Duration(round) * 300 * time.Microsecond)
				logout = servers[1].strategy.Logout(requestWithSession(id))
			}()
			wg.Wait()
			require.NoError(t, logout)
			requireNoUserSession(t, g, fmt.Sprintf("round %d", round))
		}
	})
}

type liveUser struct{ core.Authenticable }

func (liveUser) GetId() string { return "u-2" }

// TestNoAnswerAfterALoginBringsAnotherCookie: requests of one browser are answered by two servers, some
// before and some after the login that is sent among them. The browser keeps the last cookie it gets.
func TestNoAnswerAfterALoginBringsAnotherCookie(t *testing.T) {
	sessionEngines(t, func(t *testing.T, g *gorm.DB) {
		servers := []sessionServer{newSessionServer(t), newSessionServer(t)}
		idle, taken := time.Now().Add(-40*time.Minute), 0

		for round := 0; round < 40; round++ {
			id := fmt.Sprintf("visitor-%d", round)
			if round%4 != 0 { // or one the store has forgotten
				insertSession(t, g, id, idle, time.Now().Add(20*time.Minute))
				require.NoError(t, g.Exec("UPDATE sessions SET user_id = '' WHERE id = ?", id).Error)
			}

			var mu sync.Mutex // the browser, which gets one answer at a time
			var kept, login string
			send := func(server sessionServer, handle func(context.Context) (string, error), takes time.Duration) {
				request, recorder := httptest.NewRequest(http.MethodGet, "/", nil), httptest.NewRecorder()
				request.AddCookie(&http.Cookie{Name: auth.SessionCookieName(), Value: id})
				writer := &grghttp.ResponseWriterWrapper{ResponseWriter: recorder}
				signedInAs, err := handle(context.WithValue(context.Background(), core.MessageContextKey,
					&sessionRequest{cookies: grghttp.NewCookieManager(writer, request)}))
				if !assert.NoError(t, err) {
					return
				}
				time.Sleep(takes)

				mu.Lock()
				defer mu.Unlock()
				set := len(recorder.Header()["Set-Cookie"])
				writer.WriteHeader(http.StatusOK)
				cookies := recorder.Result().Cookies()
				taken += set - len(cookies)
				if len(cookies) > 0 {
					kept = cookies[len(cookies)-1].Value
				}
				if signedInAs != "" {
					login = signedInAs
				}
			}

			var wg sync.WaitGroup
			for i := range 6 {
				wg.Add(1)
				go func() {
					defer wg.Done()
					time.Sleep(time.Duration(i*round%7) * time.Millisecond)
					server := servers[i%2]
					if i == 5 {
						send(server, func(ctx context.Context) (string, error) {
							session, err := server.strategy.Login(liveUser{}, ctx)
							if err != nil {
								return "", err
							}
							return session.GetId(), nil
						}, 0)
						return
					}
					send(server, func(ctx context.Context) (string, error) {
						if server.strategy.CurrentSession(ctx) != nil {
							return "", nil
						}
						_, err := server.strategy.NewSessionWithoutUser(ctx)
						if errors.Is(err, auth.ErrReplacedByLogin) {
							err = nil
						}
						return "", err
					}, time.Duration(i*10)*time.Millisecond)
				}()
			}
			wg.Wait()
			require.NotEmpty(t, login)
			require.Equal(t, login, kept, "round %d: the browser is signed in", round)
		}
		assert.NotZero(t, taken, "some answers came late")
	})
}

func requireNoUserSession(t *testing.T, g *gorm.DB, message string) {
	t.Helper()
	var alive int64
	require.NoError(t, g.Raw("SELECT count(*) FROM sessions WHERE user_id = 'u-1'").Scan(&alive).Error)
	require.Zero(t, alive, message)
}

// TestAnErrorOfTheDatabaseHasNoCookie: the identifier of a session is what the browser sends, and the ORM and
// some drivers name the key of the row they could not write.
func TestAnErrorOfTheDatabaseHasNoCookie(t *testing.T) {
	sessionEngines(t, func(t *testing.T, g *gorm.DB) {
		id, now := strings.Repeat("0123456789abcdef", 4), time.Now()
		insertSession(t, g, id, now, now.Add(time.Hour))
		server := newSessionServer(t)
		mediator := auth.NewDbSessionMediator(server.repository)

		_, there := mediator.CreateSession(
			&auth.DbSessionEntity{ID: id, Expiry: now.Add(time.Hour), CreatedAt: now, LastActivity: now})
		require.ErrorContains(t, there, "uplicate")

		row, err := server.repository.FindById(id)
		require.NoError(t, err)
		require.NoError(t, g.Exec("DELETE FROM sessions").Error)
		row.SetItem("k", "v")
		gone := mediator.UpdateSession(row)
		require.ErrorIs(t, gone, orm.ErrRowGone)

		for _, err := range []error{there, gone} {
			t.Log(err)
			assert.NotContains(t, err.Error(), id)
		}
		assert.Contains(t, gone.Error(), "01234567...")
	})
}
