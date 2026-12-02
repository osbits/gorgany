package v2

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	dsconfig "github.com/osbits/gorgany/v2/db/sql/config"
	"github.com/osbits/gorgany/v2/db/sql/gorm/connect"
	"gorm.io/gorm"
)

// attemptTimeout bounds one attempt at the first connection while the constructor retries.
// Without a bound, a connection the network swallows without answering waits for the
// operating system's TCP timeout, which is minutes and longer than any budget.
const attemptTimeout = 5 * time.Second

// transientSQLStates are the errors by which a Postgres server that was reached says "not
// now": it is starting up or in recovery (57P03), it is being shut down or restarted (57P01,
// 57P02), or it has no connection slot left (53300), which a rollout that starts new instances
// before the old ones have let go of theirs runs into for a moment.
var transientSQLStates = map[string]bool{
	"57P03": true, "57P01": true, "57P02": true, "53300": true,
}

// isTransient reports whether a failed first connection is worth another attempt.
//
// An error the server sent is judged by its SQLSTATE alone: transientSQLStates and class 08,
// connection exceptions, may pass, and everything else — a wrong password (28P01), a role or
// database that does not exist (28000, 3D000) — fails the same way every time. pgx tries each
// address a host resolves to, and each TLS fallback, and reports them together, so a server
// error among them means a server was reached and its answer is the one that counts. Any other
// error is the network's (see connect.TransientNetworkError).
func isTransient(err error) bool {
	var serverErr *pgconn.PgError
	if errors.As(err, &serverErr) {
		return transientSQLStates[serverErr.Code] || strings.HasPrefix(serverErr.Code, "08")
	}
	return connect.TransientNetworkError(err)
}

// connectFirst makes the datasource's first connection on db, within the budget cfg's
// `connect` block sets (see dsconfig.Connect).
//
// It is gorm's automatic ping, which the constructor now leaves off, done here so that it can
// be bounded and repeated. With retry_for: 0 it is that ping exactly: one attempt, no bound.
func connectFirst(db *gorm.DB, cfg dsconfig.DataSource) error {
	sqlDB, err := db.DB()
	if err != nil {
		return fmt.Errorf("cannot reach underlying *sql.DB: %w", err)
	}
	target := fmt.Sprintf("%s:%d/%s", cfg.Host, cfg.Port, cfg.Database)
	return connect.PolicyFor(cfg, target, attemptTimeout, 0, isTransient).Do(context.Background(), sqlDB.PingContext)
}
