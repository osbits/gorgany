package v2

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"time"

	"github.com/go-sql-driver/mysql"
	dsconfig "github.com/osbits/gorgany/v2/db/sql/config"
	"github.com/osbits/gorgany/v2/db/sql/gorm/connect"
)

// attemptTimeout bounds one attempt at the first connection while the constructor retries.
// Without a bound, a connection the network swallows without answering waits for the
// operating system's TCP timeout, which is minutes and longer than any budget.
const attemptTimeout = 5 * time.Second

// transientErrors are the errors by which a MySQL server that was reached says "not now": it
// has no connection left to give, for the server (1040) or for this user (1203), which a
// rollout that starts new instances before the old ones have let go of theirs runs into for a
// moment, or it is shutting down (1053), as it is between the two starts of a container's
// first boot.
var transientErrors = map[uint16]bool{
	1040: true, 1203: true, 1053: true,
}

// isTransient reports whether a failed first connection is worth another attempt.
//
// An error the server sent is judged by its number alone: transientErrors may pass, and
// everything else — access denied (1045, 1044), a database that does not exist (1049) —
// fails the same way every time. A connection the server closed during the handshake, which
// the driver reports as an invalid or bad connection, is what a server still starting does.
// Any other error is the network's (see connect.TransientNetworkError).
func isTransient(err error) bool {
	var serverErr *mysql.MySQLError
	if errors.As(err, &serverErr) {
		return transientErrors[serverErr.Number]
	}
	if errors.Is(err, mysql.ErrInvalidConn) || errors.Is(err, driver.ErrBadConn) {
		return true
	}
	return connect.TransientNetworkError(err)
}

// connectFirst makes the datasource's first connection on sqlDB, within the budget cfg's
// `connect` block sets (see dsconfig.Connect).
//
// It runs before gorm is opened on sqlDB, because gorm.io/driver/mysql asks the server for
// its version while it initialises, on a context nothing can bound or cancel. Asked on a pool
// whose first connection is already made, that query has a connection to run on. With
// retry_for: 0 this is one attempt with no bound, as the version query was.
func connectFirst(sqlDB *sql.DB, cfg dsconfig.DataSource) error {
	target := fmt.Sprintf("%s:%d/%s", cfg.Host, cfg.Port, cfg.Database)
	return connect.PolicyFor(cfg, target, attemptTimeout, 0, isTransient).Do(context.Background(), sqlDB.PingContext)
}
