package v2

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"net"
	"os"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
	dsconfig "github.com/osbits/gorgany/v2/db/sql/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The constructor used to make one attempt at its first connection, and the provider panics
// when a constructor fails, so a network a few seconds late failed the boot of an application
// whose database was healthy. These tests pin which failures get another attempt, and that
// the constructor keeps to the budget its `connect` block sets.

func TestIsTransientConnectError(t *testing.T) {
	for _, number := range []uint16{1040, 1203, 1053} {
		err := fmt.Errorf("connect: %w", &mysql.MySQLError{Number: number})
		assert.Truef(t, isTransient(err), "error %d says not now", number)
	}
	for _, number := range []uint16{1045, 1044, 1049, 1130, 0} {
		err := fmt.Errorf("connect: %w", &mysql.MySQLError{Number: number})
		assert.Falsef(t, isTransient(err), "error %d fails the same way every time", number)
	}

	refused := &net.OpError{Op: "dial", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}
	assert.True(t, isTransient(refused))
	assert.True(t, isTransient(context.DeadlineExceeded))
	assert.True(t, isTransient(&net.DNSError{Err: "no such host", Name: "db.internal", IsNotFound: true}))
	assert.True(t, isTransient(mysql.ErrInvalidConn), "a server still starting closes the handshake")
	assert.True(t, isTransient(driver.ErrBadConn))
	assert.False(t, isTransient(errors.New("x509: certificate signed by unknown authority")))
}

// closedPort is a loopback port nothing listens on: one that was just open, and closed.
func closedPort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port := listener.Addr().(*net.TCPAddr).Port
	require.NoError(t, listener.Close())
	return port
}

// silentPort is a loopback port that accepts a connection and then says nothing, which is
// what a network that swallows packets looks like from the client: no refusal, no reset.
func silentPort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	var held []net.Conn
	var mu sync.Mutex
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			held = append(held, conn)
			mu.Unlock()
		}
	}()
	t.Cleanup(func() {
		_ = listener.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, conn := range held {
			_ = conn.Close()
		}
	})
	return listener.Addr().(*net.TCPAddr).Port
}

func connectConfig(port int, connect dsconfig.Connect) dsconfig.DataSource {
	return dsconfig.DataSource{
		Name: "default", Host: "127.0.0.1", Port: port, Username: "app", Password: "not-a-real-password",
		Database: "app", SSL: "", Connect: connect,
	}
}

// TestARefusedConnectionIsRetriedWithinTheBudget: nothing listening is what a container sees
// while its network is being attached, and it used to fail the constructor at once.
func TestARefusedConnectionIsRetriedWithinTheBudget(t *testing.T) {
	cfg := connectConfig(closedPort(t), dsconfig.Connect{RetryFor: 1500 * time.Millisecond})

	start := time.Now()
	_, err := NewDataSourceWithConfig(cfg)

	require.Error(t, err)
	assert.GreaterOrEqual(t, time.Since(start), 1500*time.Millisecond, "it kept trying for the budget")
	assert.Less(t, time.Since(start), 10*time.Second, "and no longer")
	assert.Contains(t, err.Error(), fmt.Sprintf("mysql: cannot open connection to 127.0.0.1:%d/app", cfg.Port))
	assert.Contains(t, err.Error(), "still failing after 3 attempts")
	assert.Contains(t, err.Error(), "connect.retry_for")
	assert.ErrorIs(t, err, syscall.ECONNREFUSED, "the last error is wrapped")
	assert.NotContains(t, err.Error(), "not-a-real-password")
}

// TestRetryForZeroIsOneAttempt is every version before v2.7.0: one attempt, and its error as
// it was.
func TestRetryForZeroIsOneAttempt(t *testing.T) {
	cfg := connectConfig(closedPort(t), dsconfig.Connect{RetryFor: dsconfig.NoConnectRetry})

	start := time.Now()
	_, err := NewDataSourceWithConfig(cfg)

	require.Error(t, err)
	assert.Less(t, time.Since(start), time.Second)
	assert.ErrorIs(t, err, syscall.ECONNREFUSED)
	assert.NotContains(t, err.Error(), "still failing")
	assert.Contains(t, err.Error(), fmt.Sprintf("mysql: cannot open connection to 127.0.0.1:%d/app", cfg.Port))
}

// TestAnAttemptThatGetsNoAnswerIsCutShortAndRetried: without a bound of its own, an attempt
// against a network that answers nothing waits for the operating system's timeout, which is
// longer than any budget.
func TestAnAttemptThatGetsNoAnswerIsCutShortAndRetried(t *testing.T) {
	cfg := connectConfig(silentPort(t), dsconfig.Connect{RetryFor: time.Second, AttemptTimeout: 200 * time.Millisecond})

	start := time.Now()
	_, err := NewDataSourceWithConfig(cfg)

	require.Error(t, err)
	assert.Less(t, time.Since(start), 10*time.Second)
	assert.Contains(t, err.Error(), "still failing after", "an attempt that timed out is worth another")
}

// TestLazyConnectDoesNotWaitForTheServer: lazy_connect connects on the first query, so the
// constructor has nothing to retry and returns at once.
func TestLazyConnectDoesNotWaitForTheServer(t *testing.T) {
	cfg := connectConfig(closedPort(t), dsconfig.Connect{RetryFor: time.Minute})
	cfg.LazyConnect = true

	start := time.Now()
	ds, err := NewDataSourceWithConfig(cfg)

	require.NoError(t, err)
	t.Cleanup(func() { _ = ds.Close() })
	assert.Less(t, time.Since(start), 2*time.Second)
}
