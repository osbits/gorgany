package v2

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"syscall"
	"testing"
	"time"

	mssql "github.com/microsoft/go-mssqldb"
	dsconfig "github.com/osbits/gorgany/v2/db/sql/config"
	"github.com/osbits/gorgany/v2/db/sql/gorm/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPoolDefaultsApplyOnlyWhenUnset(t *testing.T) {
	assert.Equal(t, dsconfig.Pool{
		MaxOpenConnections:        10,
		MaxIdleConnections:        5,
		ConnectionMaxIdleLifetime: 5 * time.Minute,
		ConnectionMaxLifetime:     30 * time.Minute,
	}, effectivePool(dsconfig.Pool{}))

	set := dsconfig.Pool{
		MaxOpenConnections:        40,
		MaxIdleConnections:        20,
		ConnectionMaxIdleLifetime: time.Minute,
		ConnectionMaxLifetime:     time.Hour,
	}
	assert.Equal(t, set, effectivePool(set))
}

func TestMaxIdleNeverExceedsMaxOpen(t *testing.T) {
	assert.Equal(t, 2, effectivePool(dsconfig.Pool{MaxOpenConnections: 2}).MaxIdleConnections)
	assert.Equal(t, 3, effectivePool(dsconfig.Pool{MaxOpenConnections: 3, MaxIdleConnections: 8}).MaxIdleConnections)
	assert.Equal(t, 8, effectivePool(dsconfig.Pool{MaxIdleConnections: 8}).MaxIdleConnections,
		"an idle count within the default ten open is kept")
	assert.Equal(t, 10, effectivePool(dsconfig.Pool{MaxIdleConnections: 12}).MaxIdleConnections,
		"and one above it is cut to the ten")
}

func TestApplyPoolSetsEverySetting(t *testing.T) {
	db := sql.OpenDB(&fakeServer{})
	t.Cleanup(func() { assert.NoError(t, db.Close()) })

	applyPool(db, effectivePool(dsconfig.Pool{}))
	assert.Equal(t, 10, db.Stats().MaxOpenConnections)
}

// TestSessionInitSQLSetsXactAbort: every connection, SQL login or token, starts with
// XACT_ABORT ON, so an error dooms the transaction as it does on Postgres.
func TestSessionInitSQLSetsXactAbort(t *testing.T) {
	dsn, err := BuildDSN(sqlLogin())
	require.NoError(t, err)

	connector, err := newConnector(dsn, nil)
	require.NoError(t, err)
	require.IsType(t, &mssql.Connector{}, connector, "a SQL login gets go-mssqldb's connector as it is")
	assert.Equal(t, "SET XACT_ABORT ON", connector.(*mssql.Connector).SessionInitSQL)

	tokens := &datasourceTokens{source: staticTokens("t"), root: context.Background(), cancel: func() {}}
	connector, err = newConnector(dsn, tokens)
	require.NoError(t, err)
	assert.Equal(t, "SET XACT_ABORT ON", connector.(*tokenFirstConnector).connector.SessionInitSQL)
	assert.IsType(t, &mssql.Driver{}, connector.Driver(), "the driver is go-mssqldb's either way")
}

// connectSteps is a token source and a go-mssqldb Dialer that record, in order, each token
// request and each dial, with the token the dial's context carries to the login, its expiry, and
// what that context prints. It refuses every dial.
type connectSteps struct {
	mu      sync.Mutex
	steps   []string
	expiry  time.Time
	printed string
}

// Token hands out token-<n>, n counting the steps so far.
func (s *connectSteps) Token(context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.steps = append(s.steps, "token")
	return fmt.Sprintf("token-%d", len(s.steps)), nil
}

func (s *connectSteps) DialContext(ctx context.Context, _, _ string) (net.Conn, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var token accessToken
	if taken, ok := tokenTaken(ctx); ok {
		token = *taken
	}
	s.steps = append(s.steps, "dial with "+token.value())
	s.expiry = token.expiresOn
	s.printed = fmt.Sprintf("%v %+v %#v %s", ctx, ctx, ctx, ctx)
	return nil, &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}
}

func (s *connectSteps) seen() ([]string, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.steps, s.printed
}

func (s *connectSteps) dialledExpiry() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.expiry
}

// expiringTokens is source, saying that every token it hands out expires at expiresOn.
type expiringTokens struct {
	TokenSource
	expiresOn time.Time
}

func (e expiringTokens) ExpiringToken(ctx context.Context) (string, time.Time, error) {
	token, err := e.Token(ctx)
	return token, e.expiresOn, err
}

// recordedConnector is the connector newConnector makes over tokens, dialling through steps to
// the unreachable server's IP, which go-mssqldb dials without a DNS lookup.
func recordedConnector(t *testing.T, tokens *datasourceTokens, steps *connectSteps) driver.Connector {
	t.Helper()
	dsn, err := BuildDSN(unreachable())
	require.NoError(t, err)
	connector, err := newConnector(dsn, tokens)
	require.NoError(t, err)
	connector.(*tokenFirstConnector).connector.Dialer = steps
	return connector
}

// TestAConnectionTakesItsTokenBeforeItDials: go-mssqldb asks for the token only after it has
// dialled and exchanged prelogin, so a sign-in that waits on a person would leave the connection
// idle until the gateway closed it. The connector asks first, and the token rides the context
// go-mssqldb dials under, which is the one its login asks with, so the login sends that token.
func TestAConnectionTakesItsTokenBeforeItDials(t *testing.T) {
	steps := &connectSteps{}
	tokens := &datasourceTokens{source: steps, root: context.Background(), cancel: func() {}}

	_, err := recordedConnector(t, tokens, steps).Connect(ctx)
	require.ErrorIs(t, err, syscall.ECONNREFUSED)
	seen, printed := steps.seen()
	assert.Equal(t, []string{"token", "dial with token-1"}, seen)
	assert.Zero(t, steps.dialledExpiry(), "a source that does not say when its token expires")
	assert.NotEmpty(t, printed)
	assert.NotContains(t, printed, "token-1", "a logger that prints the context, with any verb, does not print the token")

	steps = &connectSteps{}
	expiresOn := time.Now().Add(time.Hour)
	expiring := &datasourceTokens{source: expiringTokens{steps, expiresOn}, root: context.Background(), cancel: func() {}}
	_, err = recordedConnector(t, expiring, steps).Connect(ctx)
	require.ErrorIs(t, err, syscall.ECONNREFUSED)
	seen, _ = steps.seen()
	assert.Equal(t, []string{"token", "dial with token-1"}, seen)
	assert.True(t, expiresOn.Equal(steps.dialledExpiry()), "the expiry the source gave rides with the token")

	steps = &connectSteps{}
	failing := &datasourceTokens{source: failingTokens{errors.New("no browser to open")}, root: context.Background(), cancel: func() {}}
	_, err = recordedConnector(t, failing, steps).Connect(ctx)
	require.EqualError(t, err, "no browser to open")
	seen, _ = steps.seen()
	assert.Empty(t, seen, "a connection without a token is never dialled")
}

// TestAConnectionsTokenRequestEndsWithItsDial: the token a connection takes before it dials is
// asked for under the context database/sql connects with, so a query that gives up is not left
// waiting on a sign-in, and nothing is dialled. So is the one a login asks for in place of a
// token that expired during the handshake, from either kind of source.
func TestAConnectionsTokenRequestEndsWithItsDial(t *testing.T) {
	for name, source := range map[string]TokenSource{
		"a source":                           newBlockingTokens(),
		"a source that says when it expires": expiringTokens{TokenSource: newBlockingTokens()},
	} {
		t.Run(name, func(t *testing.T) {
			steps := &connectSteps{}
			tokens := &datasourceTokens{source: source, root: context.Background(), cancel: func() {}}
			connector := recordedConnector(t, tokens, steps)
			requireDeadline(t, "the token request before the dial", func(dial context.Context) error {
				_, err := connector.Connect(dial)
				return err
			})
			seen, _ := steps.seen()
			assert.Empty(t, seen, "nothing was dialled")

			expired := newAccessToken("taken", time.Now().Add(-time.Second))
			requireDeadline(t, "the token request at the login", func(login context.Context) error {
				_, err := tokens.loginToken(context.WithValue(login, takenTokenKey{}, &expired))
				return err
			})
		})
	}
}

// requireDeadline runs request under a context that times out at once, and requires it to
// return promptly with that deadline.
func requireDeadline(t *testing.T, what string, request func(context.Context) error) {
	t.Helper()
	bounded, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- request(bounded) }()
	select {
	case err := <-done:
		require.ErrorIs(t, err, context.DeadlineExceeded, what)
	case <-time.After(5 * time.Second):
		t.Fatalf("%s outlived its context", what)
	}
}

// TestTheLoginPrefersTheTokenTakenForIt: loginToken, which go-mssqldb's login calls, answers
// with the token the connector took without asking the source again, whether or not the source
// caches. It asks the source only when that token has expired by the time of the login, or when
// the context carries none.
func TestTheLoginPrefersTheTokenTakenForIt(t *testing.T) {
	steps := &connectSteps{}
	tokens := &datasourceTokens{source: steps, root: context.Background(), cancel: func() {}}
	taken := func(expiresOn time.Time) context.Context {
		token := newAccessToken("taken", expiresOn)
		return context.WithValue(ctx, takenTokenKey{}, &token)
	}

	for what, expiresOn := range map[string]time.Time{
		"valid for a minute":     time.Now().Add(time.Minute),
		"valid for five seconds": time.Now().Add(5 * time.Second),
		"of unknown life":        {},
	} {
		token, err := tokens.loginToken(taken(expiresOn))
		require.NoError(t, err)
		assert.Equal(t, "taken", token, what)
	}
	seen, _ := steps.seen()
	assert.Empty(t, seen, "the source was not asked again")

	// A redirect's login, or a failover partner's, asks under the same context as the first.
	login := taken(time.Now().Add(-time.Second))
	for range 2 {
		token, err := tokens.loginToken(login)
		require.NoError(t, err)
		assert.Equal(t, "token-1", token, "a token that expired before the login is asked for again, once")
	}

	token, err := tokens.loginToken(ctx)
	require.NoError(t, err)
	assert.Equal(t, "token-2", token, "a login without one asks the source")
}

func TestATokenExpiresAtItsExpiry(t *testing.T) {
	at := time.Now()
	assert.True(t, newAccessToken("t", at).expired(at))
	assert.False(t, newAccessToken("t", at).expired(at.Add(-time.Nanosecond)))
	assert.False(t, newAccessToken("t", time.Time{}).expired(at), "an expiry nobody gave never comes")
	assert.Empty(t, accessToken{}.value())
}

// TestAnAccessTokenPrintsRedacted: the token a login takes rides a context, which go-mssqldb
// hands to its logger, so neither the token nor that context prints it, with any verb.
func TestAnAccessTokenPrintsRedacted(t *testing.T) {
	token := newAccessToken("eyJ0eXAi", time.Now())
	carried := context.WithValue(ctx, takenTokenKey{}, &token)
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%X", "%d", "%t", "%p", "%o", "%b",
		"%e", "%g", "%c", "%U"} {
		for _, printed := range []any{token, &token, carried} {
			assert.NotContains(t, fmt.Sprintf(verb, printed), "eyJ0eXAi", "%s of %T", verb, printed)
		}
	}
}

type timeoutError struct{}

func (timeoutError) Error() string   { return "i/o timeout" }
func (timeoutError) Timeout() bool   { return true }
func (timeoutError) Temporary() bool { return true }

func TestIsTransientLoginError(t *testing.T) {
	for _, number := range []int32{40613, 40501, 40197, 49918, 49919, 49920, 4221, 10928, 10929, 10936} {
		assert.Truef(t, isTransient(mssql.Error{Number: number}), "Msg %d", number)
		assert.Truef(t, isTransient(fmt.Errorf("login: %w", mssql.Error{Number: number})), "wrapped Msg %d", number)
	}
	for _, number := range []int32{18456, 4060, 4063, 2627, 0} {
		assert.Falsef(t, isTransient(mssql.Error{Number: number}), "Msg %d fails the same way every time", number)
	}

	var timeout net.Error = timeoutError{}
	assert.True(t, isTransient(&net.OpError{Op: "dial", Err: timeout}))
	assert.True(t, isTransient(context.DeadlineExceeded), "an attempt that ran out of time")
	assert.True(t, isTransient(&net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}),
		"nothing is listening yet: what a container sees while its network is attached")
	assert.True(t, isTransient(&net.DNSError{Err: "no such host", Name: "db.internal", IsNotFound: true}))
	assert.False(t, isTransient(errors.New("plain")))
}

// TestADroppedConnectionIsTransient: go-mssqldb reports a connection the network dropped as
// the connection's own error, never as a numbered mssql.Error — the .NET client's transport
// numbers (233, 10054, …) are not ones it sends — so a reset during an Azure gateway failover
// is recognised by the error itself, and retried.
func TestADroppedConnectionIsTransient(t *testing.T) {
	for _, err := range []error{
		&net.OpError{Op: "read", Err: os.NewSyscallError("read", syscall.ECONNRESET)},
		&net.OpError{Op: "write", Err: syscall.ECONNABORTED},
		fmt.Errorf("login error: %w", io.EOF),
		fmt.Errorf("reading prelogin: %w", io.ErrUnexpectedEOF),
	} {
		assert.Truef(t, isTransient(err), "%v", err)
	}
	for _, number := range []int32{233, 64, 20, 121, 10053, 10054, 10060} {
		assert.Falsef(t, isTransient(mssql.Error{Number: number}), "Msg %d is the .NET client's, never the server's", number)
	}

	reset := &net.OpError{Op: "read", Err: syscall.ECONNRESET}
	server := &pingServer{errs: []error{reset, fmt.Errorf("login: %w", io.EOF)}}
	var paused []time.Duration
	require.NoError(t, pingWithRetry(ctx, openPing(t, server), instantRetry(&paused)))
	assert.Equal(t, 3, server.attempts, "each dropped connection is retried")
	assert.Equal(t, []time.Duration{time.Second, 2 * time.Second}, paused)
}

// pingServer is a driver whose connections fail with errs, in turn, and then succeed.
type pingServer struct {
	mu       sync.Mutex
	errs     []error
	attempts int
}

func (p *pingServer) Connect(context.Context) (driver.Conn, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.attempts++
	if len(p.errs) > 0 {
		err := p.errs[0]
		p.errs = p.errs[1:]
		return nil, err
	}
	return &fakeConn{server: &fakeServer{}}, nil
}

func (p *pingServer) Driver() driver.Driver            { return p }
func (p *pingServer) Open(string) (driver.Conn, error) { return p.Connect(context.Background()) }

// instantRetry is the datasource's own policy under the default budget, without the waiting:
// its clock moves only by the pauses it would take, each of which is recorded.
func instantRetry(paused *[]time.Duration) connect.Policy {
	at := time.Unix(0, 0)
	policy := firstConnection(dsconfig.DataSource{Name: "default"}, "db.example:1433/app")
	policy.AttemptTimeout = time.Second
	policy.Now = func() time.Time { return at }
	policy.Sleep = func(_ context.Context, d time.Duration) error {
		*paused = append(*paused, d)
		at = at.Add(d)
		return nil
	}
	policy.Warn = func(string) {}
	return policy
}

func openPing(t *testing.T, server *pingServer) *sql.DB {
	t.Helper()
	db := sql.OpenDB(server)
	t.Cleanup(func() { assert.NoError(t, db.Close()) })
	return db
}

func TestPingRetriesOnlyTransientErrors(t *testing.T) {
	resuming := mssql.Error{Number: 40613, Message: "Database is not currently available"}
	server := &pingServer{errs: []error{resuming, resuming}}
	var paused []time.Duration

	require.NoError(t, pingWithRetry(ctx, openPing(t, server), instantRetry(&paused)))
	assert.Equal(t, 3, server.attempts)
	assert.Equal(t, []time.Duration{time.Second, 2 * time.Second}, paused)

	loginFailed := mssql.Error{Number: 18456, Message: "Login failed"}
	server = &pingServer{errs: []error{loginFailed}}
	paused = nil
	err := pingWithRetry(ctx, openPing(t, server), instantRetry(&paused))
	require.ErrorAs(t, err, new(mssql.Error))
	assert.Equal(t, 1, server.attempts, "a failed login fails the same way every time")
	assert.Empty(t, paused)
}

// TestPingRetryIsBounded: the budget is the datasource's connect.retry_for, thirty seconds by
// default, and the last pause is cut to what is left of it.
func TestPingRetryIsBounded(t *testing.T) {
	busy := mssql.Error{Number: 40501, Message: "The service is currently busy"}
	server := &pingServer{errs: []error{busy, busy, busy, busy, busy, busy, busy, busy, busy}}
	var paused []time.Duration

	err := pingWithRetry(ctx, openPing(t, server), instantRetry(&paused))
	require.ErrorAs(t, err, new(mssql.Error), "the last error is still the server's")
	assert.Contains(t, err.Error(), "connect.retry_for")
	assert.Equal(t, 7, server.attempts)
	assert.Equal(t, []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second,
		8 * time.Second, 7 * time.Second}, paused)
}

// TestRetryForZeroIsOneAttempt: connect.retry_for: 0 switches the retrying off, Azure SQL's
// errors included.
func TestRetryForZeroIsOneAttempt(t *testing.T) {
	resuming := mssql.Error{Number: 40613, Message: "Database is not currently available"}
	server := &pingServer{errs: []error{resuming}}
	cfg := dsconfig.DataSource{Connect: dsconfig.Connect{RetryFor: dsconfig.NoConnectRetry}}

	policy := firstConnection(cfg, "db.example:1433/app")
	assert.Equal(t, 30*time.Second, policy.AttemptTimeout, "one attempt is bounded as it always was")

	err := pingWithRetry(ctx, openPing(t, server), policy)
	require.ErrorAs(t, err, new(mssql.Error))
	assert.Equal(t, 1, server.attempts)
}

func TestPingStopsWhenTheContextIsDone(t *testing.T) {
	busy := mssql.Error{Number: 40501}
	server := &pingServer{errs: []error{busy, busy, busy}}
	cancelled, cancel := context.WithCancel(ctx)
	var paused []time.Duration
	policy := instantRetry(&paused)
	policy.Sleep = func(context.Context, time.Duration) error {
		cancel()
		return context.Canceled
	}

	require.Error(t, pingWithRetry(cancelled, openPing(t, server), policy))
	assert.Equal(t, 1, server.attempts)
}

// blockingTokens blocks every request until its context is done, and says so on entered.
type blockingTokens struct {
	entered chan struct{}
	once    sync.Once
}

func newBlockingTokens() *blockingTokens { return &blockingTokens{entered: make(chan struct{})} }

func (b *blockingTokens) Token(ctx context.Context) (string, error) {
	b.once.Do(func() { close(b.entered) })
	<-ctx.Done()
	return "", ctx.Err()
}

// TestATokenRequestEndsWithTheDatasource: a source that watches only the context it is handed
// is still abandoned when the datasource closes.
func TestATokenRequestEndsWithTheDatasource(t *testing.T) {
	source := newBlockingTokens()
	root, cancel := context.WithCancel(ctx)
	tokens := &datasourceTokens{source: source, root: root, cancel: cancel}

	done := make(chan error, 1)
	go func() {
		_, err := tokens.token(context.Background())
		done <- err
	}()
	<-source.entered
	cancel()

	select {
	case err := <-done:
		require.ErrorIs(t, err, errClosed)
	case <-time.After(5 * time.Second):
		t.Fatal("the token request outlived the datasource")
	}
}

func TestATokenRequestEndsWithItsDial(t *testing.T) {
	tokens := &datasourceTokens{source: newBlockingTokens(), root: context.Background(), cancel: func() {}}
	dial, cancel := context.WithTimeout(ctx, 10*time.Millisecond)
	defer cancel()

	_, err := tokens.token(dial)
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestAnEmptyTokenIsAnError(t *testing.T) {
	tokens := &datasourceTokens{source: staticTokens(""), root: context.Background(), cancel: func() {}}
	_, err := tokens.token(ctx)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "empty token")

	tokens.source = expiringTokens{TokenSource: staticTokens("")}
	_, err = tokens.token(ctx)
	require.Error(t, err, "from a source that says when it expires too")
	assert.Contains(t, err.Error(), "empty token")

	tokens.source = staticTokens("eyJ0eXAi")
	token, err := tokens.token(ctx)
	require.NoError(t, err)
	assert.Equal(t, "eyJ0eXAi", token.value())
}

func TestWarmUpIsBoundedByTheLoginTimeout(t *testing.T) {
	tokens := &datasourceTokens{source: newBlockingTokens(), root: context.Background(), cancel: func() {}}

	start := time.Now()
	require.ErrorIs(t, warmUp(tokens, 20*time.Millisecond), context.DeadlineExceeded)
	assert.Less(t, time.Since(start), 5*time.Second)
	assert.NoError(t, warmUp(nil, time.Millisecond), "a SQL login has nothing to warm up")
}
