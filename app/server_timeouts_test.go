package app

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The server used to set a read and a write timeout and nothing else, so net/http gave a
// client the whole read timeout to send its headers and kept an idle connection for as long.
// These tests serve on what ServerApp.Run builds and watch the connection from outside.

// serveForTest serves handler on a loopback port with the given timeouts, as Run would, and
// returns the address.
func serveForTest(t *testing.T, timeouts ServerTimeouts) string {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	server := newHTTPServer(listener.Addr().String(), http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "ok")
	}), timeouts)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })

	return listener.Addr().String()
}

// closedWithin reports how long the server took to close conn, failing the test if it is
// still open after limit.
func closedWithin(t *testing.T, conn net.Conn, limit time.Duration) time.Duration {
	t.Helper()

	started := time.Now()
	require.NoError(t, conn.SetReadDeadline(started.Add(limit)))
	_, err := io.Copy(io.Discard, conn)
	if netErr, ok := err.(net.Error); ok && netErr.Timeout() {
		t.Fatalf("the server had not closed the connection after %s", limit)
	}
	return time.Since(started)
}

// TestAClientThatSendsItsHeadersTooSlowlyIsDisconnected is the slowloris case: the headers
// never finish, and the read timeout is nowhere near.
func TestAClientThatSendsItsHeadersTooSlowlyIsDisconnected(t *testing.T) {
	addr := serveForTest(t, ServerTimeouts{
		Read: time.Minute, ReadHeader: 150 * time.Millisecond, Write: time.Minute, Idle: time.Minute,
	})

	conn, err := net.Dial("tcp", addr)
	require.NoError(t, err)
	defer conn.Close()

	_, err = io.WriteString(conn, "GET / HTTP/1.1\r\nHost: example.test\r\n")
	require.NoError(t, err)

	elapsed := closedWithin(t, conn, 5*time.Second)
	assert.GreaterOrEqual(t, elapsed, 100*time.Millisecond, "not before the header timeout")
}

// TestAClientThatSendsItsHeadersInTimeIsServed fences the other side: a timeout that cut
// ordinary requests off would pass the test above.
func TestAClientThatSendsItsHeadersInTimeIsServed(t *testing.T) {
	addr := serveForTest(t, ServerTimeouts{
		Read: time.Minute, ReadHeader: 2 * time.Second, Write: time.Minute, Idle: time.Minute,
	})

	conn, err := net.Dial("tcp", addr)
	require.NoError(t, err)
	defer conn.Close()

	_, err = io.WriteString(conn, "GET / HTTP/1.1\r\nHost: example.test\r\n")
	require.NoError(t, err)
	time.Sleep(100 * time.Millisecond)
	_, err = io.WriteString(conn, "Connection: close\r\n\r\n")
	require.NoError(t, err)

	response, err := http.ReadResponse(bufio.NewReader(conn), nil)
	require.NoError(t, err)
	defer response.Body.Close()
	assert.Equal(t, http.StatusOK, response.StatusCode)
}

// TestAnIdleKeepAliveConnectionIsClosedAtTheIdleTimeout: the idle limit is its own, not the
// read timeout's.
func TestAnIdleKeepAliveConnectionIsClosedAtTheIdleTimeout(t *testing.T) {
	addr := serveForTest(t, ServerTimeouts{
		Read: time.Minute, ReadHeader: time.Minute, Write: time.Minute, Idle: 150 * time.Millisecond,
	})

	conn, err := net.Dial("tcp", addr)
	require.NoError(t, err)
	defer conn.Close()

	_, err = io.WriteString(conn, "GET / HTTP/1.1\r\nHost: example.test\r\n\r\n")
	require.NoError(t, err)
	reader := bufio.NewReader(conn)
	response, err := http.ReadResponse(reader, nil)
	require.NoError(t, err)
	_, err = io.Copy(io.Discard, response.Body)
	require.NoError(t, err)
	require.NoError(t, response.Body.Close())
	require.False(t, response.Close, "the connection is kept alive after the response")

	elapsed := closedWithin(t, conn, 5*time.Second)
	assert.GreaterOrEqual(t, elapsed, 100*time.Millisecond, "not before the idle timeout")
}

// TestServerTimeoutsDefaultWhenUnset pins the four defaults: read and write are what they
// always were, and the two new ones are set rather than left to fall back to the read timeout.
func TestServerTimeoutsDefaultWhenUnset(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)

	assert.Equal(t, ServerTimeouts{
		Read:       60 * time.Second,
		ReadHeader: 10 * time.Second,
		Write:      60 * time.Second,
		Idle:       120 * time.Second,
	}, ConfiguredServerTimeouts())
}

// TestServerTimeoutsComeFromConfig, with a negative value handed to net/http as it is.
func TestServerTimeoutsComeFromConfig(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	viper.Set(ConfigReadTimeout, "5m")
	viper.Set(ConfigReadHeaderTimeout, "3s")
	viper.Set(ConfigWriteTimeout, "90s")
	viper.Set(ConfigIdleTimeout, "-1s")

	timeouts := ConfiguredServerTimeouts()
	assert.Equal(t, ServerTimeouts{
		Read: 5 * time.Minute, ReadHeader: 3 * time.Second, Write: 90 * time.Second, Idle: -time.Second,
	}, timeouts)

	server := newHTTPServer(":0", http.NotFoundHandler(), timeouts)
	assert.Equal(t, 5*time.Minute, server.ReadTimeout)
	assert.Equal(t, 3*time.Second, server.ReadHeaderTimeout)
	assert.Equal(t, 90*time.Second, server.WriteTimeout)
	assert.Equal(t, -time.Second, server.IdleTimeout)
	assert.Equal(t, 1<<20, server.MaxHeaderBytes)
}
