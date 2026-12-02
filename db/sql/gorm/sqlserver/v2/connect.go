package v2

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"time"

	mssql "github.com/microsoft/go-mssqldb"
	dsconfig "github.com/osbits/gorgany/v2/db/sql/config"
	"github.com/osbits/gorgany/v2/db/sql/gorm/connect"
)

// sessionInitSQL runs on every connection before it is used, the first time and each time the
// pool hands it out again, after the server has reset the session.
//
// XACT_ABORT ON makes an error in any statement roll the whole transaction back on the
// server, as a failed statement dooms a transaction on Postgres. SQL Server's default is to
// roll back only the failed statement and carry on, so a migration or seeder that swallowed an
// error would commit the statements around it: half a schema change, recorded as done.
// go-mssqldb notices a transaction the server has ended and refuses to commit it.
const sessionInitSQL = "SET XACT_ABORT ON"

// The pool a SQL Server datasource gets for each setting its config leaves at zero.
//
// database/sql's own defaults are an unlimited pool whose connections live for ever. Against
// Azure SQL that is a pool that can exhaust the tier's session and worker limits, and with an
// Entra ID sign-in every connection it opens fetches a token. Ten open, five idle, idle ones
// closed after five minutes and every one replaced after thirty keeps a busy app within any
// tier and recycles connections across a gateway failover. There is no way to ask for an
// unlimited pool here, on purpose; set maxOpenConnections to the number you mean.
const (
	defaultMaxOpenConnections  = 10
	defaultMaxIdleConnections  = 5
	defaultConnMaxIdleLifetime = 5 * time.Minute
	defaultConnMaxLifetime     = 30 * time.Minute
)

// effectivePool fills in the defaults for the pool settings p leaves at zero, and never lets
// more connections sit idle than may be open.
func effectivePool(p dsconfig.Pool) dsconfig.Pool {
	if p.MaxOpenConnections == 0 {
		p.MaxOpenConnections = defaultMaxOpenConnections
	}
	if p.MaxIdleConnections == 0 {
		p.MaxIdleConnections = defaultMaxIdleConnections
	}
	p.MaxIdleConnections = min(p.MaxIdleConnections, p.MaxOpenConnections)
	if p.ConnectionMaxIdleLifetime == 0 {
		p.ConnectionMaxIdleLifetime = defaultConnMaxIdleLifetime
	}
	if p.ConnectionMaxLifetime == 0 {
		p.ConnectionMaxLifetime = defaultConnMaxLifetime
	}
	return p
}

func applyPool(db *sql.DB, p dsconfig.Pool) {
	db.SetMaxOpenConns(p.MaxOpenConnections)
	db.SetMaxIdleConns(p.MaxIdleConnections)
	db.SetConnMaxIdleTime(p.ConnectionMaxIdleLifetime)
	db.SetConnMaxLifetime(p.ConnectionMaxLifetime)
}

// newConnector returns the connector for dsn: go-mssqldb's for a SQL login when tokens is nil,
// and otherwise one that takes a token from tokens before each dial (see tokenFirstConnector).
// Either runs sessionInitSQL on every connection.
func newConnector(dsn string, tokens *datasourceTokens) (driver.Connector, error) {
	if tokens == nil {
		connector, err := mssql.NewConnector(dsn)
		if err != nil {
			return nil, err
		}
		connector.SessionInitSQL = sessionInitSQL
		return connector, nil
	}

	connector, err := mssql.NewConnectorWithAccessTokenProvider(dsn, tokens.loginToken)
	if err != nil {
		return nil, err
	}
	connector.SessionInitSQL = sessionInitSQL
	return &tokenFirstConnector{connector: connector, tokens: tokens}, nil
}

// tokenFirstConnector is go-mssqldb's connector for an Entra ID sign-in, asking for the token
// before it dials.
//
// go-mssqldb itself dials, completes TLS and exchanges prelogin, and only then asks for the
// token, just before it sends the login. A token that takes a while leaves that connection idle
// for as long: the first under lazy_connect with interactive or device_code waits on a person,
// MFA included, and the Azure SQL gateway closes an idle connection long before they are done.
// The login is then written to a closed socket, and the query fails with "write: broken pipe"
// though the sign-in worked. Taken first, the token is in hand when the connection opens, and
// the login follows the prelogin at once.
//
// The token rides the context go-mssqldb connects under to the login (see loginToken), so the
// connection signs in with the token taken for it, and the source is not asked again in the
// middle of the handshake, where a slow answer would strand the connection as before. The one
// exception is a token that has expired by the time the login is sent, which the server would
// refuse: that is asked for again (see ExpiringTokenSource). The context also carries it to a
// routing redirect's login and a failover partner's, which send the same token, or the one
// asked for in its place.
type tokenFirstConnector struct {
	connector *mssql.Connector
	tokens    *datasourceTokens
}

func (c *tokenFirstConnector) Connect(ctx context.Context) (driver.Conn, error) {
	token, err := c.tokens.token(ctx)
	if err != nil {
		return nil, err
	}
	return c.connector.Connect(context.WithValue(ctx, takenTokenKey{}, &token))
}

func (c *tokenFirstConnector) Driver() driver.Driver { return c.connector.Driver() }

// takenTokenKey is the context key under which tokenFirstConnector hands its token to the
// login, as a *accessToken.
type takenTokenKey struct{}

// tokenTaken returns the token tokenFirstConnector took for the connection ctx opens.
func tokenTaken(ctx context.Context) (*accessToken, bool) {
	taken, ok := ctx.Value(takenTokenKey{}).(*accessToken)
	return taken, ok
}

// loginToken is the token go-mssqldb's login asks for: the one tokenFirstConnector took before
// the dial. The source is asked again only when that token has expired by now, and the answer
// takes its place, so that a later login of the same connection, after a routing redirect or
// on a failover partner, sends it without asking again. go-mssqldb logs a connection in once
// at a time, so nothing else touches the token meanwhile. A connection that arrives without a
// token, which none that database/sql opens does, is given one from the source.
func (t *datasourceTokens) loginToken(ctx context.Context) (string, error) {
	taken, ok := tokenTaken(ctx)
	if ok && !taken.expired(time.Now()) {
		return taken.value(), nil
	}
	token, err := t.token(ctx)
	if err != nil {
		return "", err
	}
	if ok {
		*taken = token
	}
	return token.value(), nil
}

// accessToken is a token a connection signs in with, and when it expires: zero when its source
// does not say.
//
// It holds the token behind a func, which fmt prints as an address whatever the verb, where a
// string field is printed as it is by every verb that is not a Stringer's. The login's token
// rides a context, which prints the values it carries, and go-mssqldb hands that context to its
// logger and its dialer.
type accessToken struct {
	token     func() string
	expiresOn time.Time
}

func newAccessToken(token string, expiresOn time.Time) accessToken {
	return accessToken{token: func() string { return token }, expiresOn: expiresOn}
}

// value is the token itself, empty for the zero accessToken.
func (a accessToken) value() string {
	if a.token == nil {
		return ""
	}
	return a.token()
}

// expired reports whether the token has expired at now. One whose expiry is unknown never has.
func (a accessToken) expired(now time.Time) bool {
	return !a.expiresOn.IsZero() && !now.Before(a.expiresOn)
}

// attemptTimeout bounds one attempt at the first connection, whether or not the constructor
// retries. It is long because one attempt here is a TLS handshake and a login, to a server
// that may be resuming.
const attemptTimeout = 30 * time.Second

// firstConnection is how the datasource makes its first connection: within the budget cfg's
// `connect` block sets (see dsconfig.Connect), retrying what isTransient says may pass.
//
// Until v2.7.0 this engine had a budget of its own that nothing could set, five attempts
// with fifteen seconds of pauses between them, and retried only what Azure SQL says while it
// resumes or fails over. It now shares the other engines' budget, thirty seconds by default,
// and their reading of the network. With retry_for: 0 it makes one attempt, so that covers
// Azure SQL's errors too.
func firstConnection(cfg dsconfig.DataSource, target string) connect.Policy {
	policy := connect.PolicyFor(cfg, target, attemptTimeout, attemptTimeout, isTransient)
	policy.Warn = func(msg string) { warn(msg) }
	return policy
}

// pingWithRetry opens a connection and checks it, retrying under policy an error that says
// the server is briefly unavailable, and returning any other at once. A login that fails, or
// a database that does not exist, fails the same way on every attempt, so retrying them would
// only delay the boot error.
func pingWithRetry(ctx context.Context, db *sql.DB, policy connect.Policy) error {
	return policy.Do(ctx, db.PingContext)
}

// transientErrors are the SQL Server and Azure SQL error numbers that mean "try again
// shortly": a database resuming or being moved (40613, 40197, 49918–49920, 4221), and a
// service busy or at its limits (40501, 10928, 10929, 10936).
//
// They are numbers the server sends, the only ones go-mssqldb reports as an mssql.Error. The
// transport numbers the .NET client lists beside them (233, 64, 20, 121, 10053, 10054, 10060)
// are its own and Winsock's, and never arrive here; a connection the network drops arrives as
// the connection error itself (see droppedConnection).
var transientErrors = map[int32]bool{
	40613: true, 40501: true, 40197: true, 49918: true, 49919: true, 49920: true, 4221: true,
	10928: true, 10929: true, 10936: true,
}

// isTransient reports whether err says the server is briefly unavailable.
//
// An error the server sent is judged by its number alone: one of transientErrors may pass,
// and anything else — a failed login (18456), a database the login cannot open (4060, or 4063
// when the server says so while falling back to the login's default database) — fails the
// same way every time. Any other error is the network's (see connect.TransientNetworkError):
// a timeout, a connection dropped while it was being opened, which is what an Azure SQL
// gateway failing over does to one in flight, and since v2.7.0 a refused connection and a name
// that does not resolve. Those two used to fail at once here, as a wrong host or port as often
// as a server still starting; they are also what a container sees while its network is being
// attached, and every engine now gives them the budget.
func isTransient(err error) bool {
	var serverErr mssql.Error
	if errors.As(err, &serverErr) {
		return transientErrors[serverErr.Number]
	}
	return connect.TransientNetworkError(err)
}

// warmUpGrace is how much longer than the login timeout the warm-up waits. A token source that
// bounds its own sign-in by the same timeout, as the Entra ID package's does, then fails with
// its own error, which says which setting to raise, instead of the warm-up's bare "context
// deadline exceeded".
const warmUpGrace = time.Second

// warmUp asks tokens for the first token, bounded by timeout, so that a sign-in that needs a
// person — a browser, a device code — happens at boot and once, not on whichever request
// opens the first connection. A SQL login has nothing to warm up.
func warmUp(tokens *datasourceTokens, timeout time.Duration) error {
	if tokens == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(tokens.root, timeout+warmUpGrace)
	defer cancel()
	_, err := tokens.token(ctx)
	return err
}

// errClosed is what a token request abandoned by Close reports.
var errClosed = errors.New("sqlserver: the datasource was closed")

// datasourceTokens is a datasource's TokenSource and the lifetime Close ends.
type datasourceTokens struct {
	source TokenSource
	root   context.Context
	cancel context.CancelFunc
}

// token asks the source for a token, with its expiry when the source says (see
// ExpiringTokenSource), under ctx and the datasource's lifetime both: a request is abandoned
// when the dial that made it gives up, and when the datasource is closed, even by a source
// that watches only the context it is handed.
func (t *datasourceTokens) token(ctx context.Context) (accessToken, error) {
	ctx, cancel := context.WithCancelCause(ctx)
	stop := context.AfterFunc(t.root, func() { cancel(errClosed) })
	defer func() {
		stop()
		cancel(nil)
	}()

	var (
		token     string
		expiresOn time.Time
		err       error
	)
	if expiring, ok := t.source.(ExpiringTokenSource); ok {
		token, expiresOn, err = expiring.ExpiringToken(ctx)
	} else {
		token, err = t.source.Token(ctx)
	}
	if err != nil {
		if errors.Is(context.Cause(ctx), errClosed) {
			return accessToken{}, errClosed
		}
		return accessToken{}, err
	}
	if token == "" {
		return accessToken{}, errors.New("sqlserver: the token source returned an empty token")
	}
	return newAccessToken(token, expiresOn), nil
}

// connectError is the error a datasource that cannot connect fails with. It names the server
// and the sign-in method, and never the DSN, which carries the password.
func connectError(target, method string, err error) error {
	return fmt.Errorf("sqlserver: cannot connect to %s (auth: %s): %w", target, method, err)
}
