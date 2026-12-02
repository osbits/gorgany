//go:build livedb

package e2e

import (
	"fmt"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	dbCore "github.com/osbits/gorgany/v2/db/sql/core"
	mysqlv2 "github.com/osbits/gorgany/v2/db/sql/gorm/mysql/v2"
	pgv2 "github.com/osbits/gorgany/v2/db/sql/gorm/postgres/v2"
	sqlserverv2 "github.com/osbits/gorgany/v2/db/sql/gorm/sqlserver/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A datasource used to make one attempt at its first connection, and the provider panics when
// a constructor fails: a rollout failed on a network that was a few seconds late while the
// database was healthy. These cases run the constructor against real engines, reached through
// a proxy that starts late, and with a login the server refuses, which no fake can stand in
// for: whether a failure is retried depends on the error each driver really returns.

// connectCase is one engine's own config and constructor.
type connectCase struct {
	config func() map[string]any
	open   func(map[string]any) (dbCore.IDataSource, error)
}

var connectCases = map[string]connectCase{
	"postgres":  {pgConfig, pgv2.NewDataSource},
	"mysql":     {mysqlConfig, mysqlv2.NewDataSource},
	"sqlserver": {mssqlConfig, sqlserverv2.NewDataSource},
}

// lateProxy is a loopback port that refuses connections until delay has passed and then
// forwards them to target: a server whose network arrives after the application has started.
func lateProxy(t *testing.T, target string, delay time.Duration) int {
	t.Helper()

	reserved, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port := reserved.Addr().(*net.TCPAddr).Port
	require.NoError(t, reserved.Close())

	var (
		mu       sync.Mutex
		listener net.Listener
		conns    []net.Conn
		closed   bool
	)
	track := func(conn net.Conn) bool {
		mu.Lock()
		defer mu.Unlock()
		if closed {
			_ = conn.Close()
			return false
		}
		conns = append(conns, conn)
		return true
	}

	timer := time.AfterFunc(delay, func() {
		l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil {
			t.Errorf("the proxy could not take its port back: %v", err)
			return
		}
		mu.Lock()
		if closed {
			mu.Unlock()
			_ = l.Close()
			return
		}
		listener = l
		mu.Unlock()

		for {
			client, err := l.Accept()
			if err != nil {
				return
			}
			server, err := net.Dial("tcp", target)
			if err != nil {
				_ = client.Close()
				continue
			}
			if !track(client) || !track(server) {
				return
			}
			go func() { _, _ = io.Copy(server, client); _ = server.Close() }()
			go func() { _, _ = io.Copy(client, server); _ = client.Close() }()
		}
	})

	t.Cleanup(func() {
		timer.Stop()
		mu.Lock()
		defer mu.Unlock()
		closed = true
		if listener != nil {
			_ = listener.Close()
		}
		for _, conn := range conns {
			_ = conn.Close()
		}
	})
	return port
}

// TestAServerThatIsLateIsWaitedForOnEveryEngine: the first attempts are refused, the server
// is there a second and a half later, and the constructor returns a datasource that works.
func TestAServerThatIsLateIsWaitedForOnEveryEngine(t *testing.T) {
	for _, engine := range ormEngines(t) {
		t.Run(engine.name, func(t *testing.T) {
			tc := connectCases[engine.name]
			cfg := tc.config()
			target := fmt.Sprintf("%v:%v", cfg["host"], cfg["port"])

			cfg["host"] = "127.0.0.1"
			cfg["port"] = lateProxy(t, target, 1500*time.Millisecond)
			cfg["connect"] = map[string]any{"retry_for": "30s", "attempt_timeout": "5s"}

			start := time.Now()
			ds, err := tc.open(cfg)
			require.NoError(t, err, "a server that comes up within the budget lets the constructor finish")
			t.Cleanup(func() { assert.NoError(t, ds.Close()) })

			assert.GreaterOrEqual(t, time.Since(start), time.Second, "it was not there at the first attempt")
			assert.Less(t, time.Since(start), 20*time.Second)

			var one int
			require.NoError(t, gormOf(t, ds).Raw("SELECT 1").Scan(&one).Error)
			assert.Equal(t, 1, one)
		})
	}
}

// TestRetryForZeroDoesNotWaitForALateServerOnAnyEngine is the same server with the retry
// switched off, which is every version before v2.7.0 on Postgres and MySQL.
func TestRetryForZeroDoesNotWaitForALateServerOnAnyEngine(t *testing.T) {
	for _, engine := range ormEngines(t) {
		t.Run(engine.name, func(t *testing.T) {
			tc := connectCases[engine.name]
			cfg := tc.config()
			target := fmt.Sprintf("%v:%v", cfg["host"], cfg["port"])

			cfg["host"] = "127.0.0.1"
			cfg["port"] = lateProxy(t, target, 1500*time.Millisecond)
			cfg["connect"] = map[string]any{"retry_for": 0}

			start := time.Now()
			ds, err := tc.open(cfg)
			if err == nil {
				_ = ds.Close()
			}
			require.Error(t, err)
			assert.Less(t, time.Since(start), time.Second, "one attempt, refused")
			assert.NotContains(t, err.Error(), "still failing")
		})
	}
}

// TestAWrongPasswordFailsAtOnceOnEveryEngine: the server was reached and said no, and it will
// say no again, so the budget is not spent on it. The password is checked against a live
// server because what "no" looks like is each driver's own error.
func TestAWrongPasswordFailsAtOnceOnEveryEngine(t *testing.T) {
	const wrong = "Definitely-Not-The-Password-1"

	for _, engine := range ormEngines(t) {
		t.Run(engine.name, func(t *testing.T) {
			tc := connectCases[engine.name]
			cfg := tc.config()
			cfg["password"] = wrong
			cfg["connect"] = map[string]any{"retry_for": "30s"}

			start := time.Now()
			ds, err := tc.open(cfg)
			if err == nil {
				_ = ds.Close()
			}
			require.Error(t, err, "the server must refuse the login")
			assert.Less(t, time.Since(start), 10*time.Second, "a refused login is not retried")
			assert.NotContains(t, err.Error(), "still failing", "it failed on the first attempt")
			assert.NotContains(t, err.Error(), wrong)
		})
	}
}
