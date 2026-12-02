package connect

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"syscall"
	"testing"
	"time"

	dsconfig "github.com/osbits/gorgany/v2/db/sql/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeTime is a clock that moves only when the policy sleeps, or when an attempt says it took
// time, so a test of thirty seconds of retrying takes none.
type fakeTime struct {
	at     time.Time
	paused []time.Duration
	warned []string
}

func (f *fakeTime) policy(budget time.Duration) Policy {
	return Policy{
		Name:   "default",
		Target: "db.internal:5432/app",
		Budget: budget,
		Now:    func() time.Time { return f.at },
		Sleep: func(_ context.Context, d time.Duration) error {
			f.paused = append(f.paused, d)
			f.at = f.at.Add(d)
			return nil
		},
		Warn: func(msg string) { f.warned = append(f.warned, msg) },
	}
}

var refused = &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}

// failing returns an attempt that fails with each of errs in turn and then succeeds, and a
// counter of the attempts made.
func failing(errs ...error) (func(context.Context) error, *int) {
	attempts := 0
	return func(context.Context) error {
		attempts++
		if attempts <= len(errs) {
			return errs[attempts-1]
		}
		return nil
	}, &attempts
}

// TestAServerThatComesUpWithinTheBudgetIsConnectedTo is the rollout that used to fail: the
// first attempts are refused and the database is fine.
func TestAServerThatComesUpWithinTheBudgetIsConnectedTo(t *testing.T) {
	clock := &fakeTime{at: time.Unix(0, 0)}
	attempt, attempts := failing(refused, refused, refused)

	require.NoError(t, clock.policy(30*time.Second).Do(context.Background(), attempt))

	assert.Equal(t, 4, *attempts)
	assert.Equal(t, []time.Duration{time.Second, 2 * time.Second, 4 * time.Second}, clock.paused)
	require.Len(t, clock.warned, 3, "one warning per failed attempt")
	assert.Contains(t, clock.warned[0], `datasource "default" (db.internal:5432/app)`)
	assert.Contains(t, clock.warned[0], "connection refused")
	assert.Contains(t, clock.warned[0], "giving up in 30s")
	assert.Contains(t, clock.warned[1], "giving up in 29s", "the time left, not the budget")
	assert.Contains(t, clock.warned[2], "giving up in 27s")
}

// TestAServerThatStaysDownFailsWhenTheBudgetIsSpent, with the last error still findable.
func TestAServerThatStaysDownFailsWhenTheBudgetIsSpent(t *testing.T) {
	clock := &fakeTime{at: time.Unix(0, 0)}
	attempts := 0
	attempt := func(context.Context) error { attempts++; return refused }

	err := clock.policy(30*time.Second).Do(context.Background(), attempt)

	require.Error(t, err)
	assert.ErrorIs(t, err, syscall.ECONNREFUSED, "the last error is wrapped, not replaced")
	assert.Contains(t, err.Error(), "still failing after 7 attempts over 30s")
	assert.Contains(t, err.Error(), "connect.retry_for")
	// 1 + 2 + 4 + 8 + 8 = 23 seconds of the growing pauses, and the last pause is cut to the
	// seven that are left, so the final attempt is made at the budget and not short of it.
	assert.Equal(t, []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second,
		8 * time.Second, 7 * time.Second}, clock.paused)
	assert.Equal(t, 7, attempts)
	assert.Len(t, clock.warned, 6, "the attempt that gives up is reported by the error, not a warning")
}

// TestAnErrorThatWillNotPassFailsOnTheFirstAttempt: a wrong password is wrong every time, and
// thirty seconds of retrying it would only delay the message.
func TestAnErrorThatWillNotPassFailsOnTheFirstAttempt(t *testing.T) {
	clock := &fakeTime{at: time.Unix(0, 0)}
	wrongPassword := errors.New("password authentication failed")
	attempt, attempts := failing(wrongPassword, nil)

	err := clock.policy(30*time.Second).Do(context.Background(), attempt)

	assert.Same(t, wrongPassword, err, "the attempt's own error, unchanged")
	assert.Equal(t, 1, *attempts)
	assert.Empty(t, clock.paused)
	assert.Empty(t, clock.warned)
}

// TestTheEnginesOwnTestDecides: what a server's error means is not this package's to say.
func TestTheEnginesOwnTestDecides(t *testing.T) {
	clock := &fakeTime{at: time.Unix(0, 0)}
	startingUp := errors.New("the database system is starting up")
	attempt, attempts := failing(startingUp)
	policy := clock.policy(30 * time.Second)
	policy.Transient = func(err error) bool { return err == startingUp }

	require.NoError(t, policy.Do(context.Background(), attempt))
	assert.Equal(t, 2, *attempts)
}

// TestNoBudgetIsOneAttempt is retry_for: 0, which is every version before v2.7.0.
func TestNoBudgetIsOneAttempt(t *testing.T) {
	clock := &fakeTime{at: time.Unix(0, 0)}
	attempt, attempts := failing(refused, nil)

	err := clock.policy(0).Do(context.Background(), attempt)

	assert.Same(t, error(refused), err)
	assert.Equal(t, 1, *attempts)
	assert.Empty(t, clock.warned)
}

// TestAnAttemptIsBoundedByItsTimeout: a connection the network swallows without answering
// would otherwise wait for the operating system's own timeout, which is minutes.
func TestAnAttemptIsBoundedByItsTimeout(t *testing.T) {
	clock := &fakeTime{at: time.Unix(0, 0)}
	policy := clock.policy(30 * time.Second)
	policy.AttemptTimeout = 20 * time.Millisecond

	attempts := 0
	attempt := func(ctx context.Context) error {
		attempts++
		if attempts == 1 {
			<-ctx.Done()
			return fmt.Errorf("dial: %w", ctx.Err())
		}
		_, bounded := ctx.Deadline()
		assert.True(t, bounded)
		return nil
	}

	require.NoError(t, policy.Do(context.Background(), attempt))
	assert.Equal(t, 2, attempts, "an attempt that ran out of time is worth another")
}

// TestWithoutAnAttemptTimeoutTheAttemptHasNoDeadline, as a single attempt never had on
// Postgres and MySQL.
func TestWithoutAnAttemptTimeoutTheAttemptHasNoDeadline(t *testing.T) {
	clock := &fakeTime{at: time.Unix(0, 0)}
	require.NoError(t, clock.policy(0).Do(context.Background(), func(ctx context.Context) error {
		_, bounded := ctx.Deadline()
		assert.False(t, bounded)
		return nil
	}))
}

// TestACancelledContextStopsTheRetrying, in the pause and after an attempt.
func TestACancelledContextStopsTheRetrying(t *testing.T) {
	clock := &fakeTime{at: time.Unix(0, 0)}
	ctx, cancel := context.WithCancel(context.Background())
	policy := clock.policy(30 * time.Second)
	policy.Sleep = func(context.Context, time.Duration) error {
		cancel()
		return context.Canceled
	}
	attempt, attempts := failing(refused, refused, refused)

	require.Error(t, policy.Do(ctx, attempt))
	assert.Equal(t, 1, *attempts)

	cancelled, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	attempt, attempts = failing(refused, refused)
	require.Error(t, clock.policy(30*time.Second).Do(cancelled, attempt))
	assert.Equal(t, 1, *attempts)
}

// TestTheBudgetCountsTheTimeAttemptsTake, not only the pauses.
func TestTheBudgetCountsTheTimeAttemptsTake(t *testing.T) {
	clock := &fakeTime{at: time.Unix(0, 0)}
	attempts := 0
	attempt := func(context.Context) error {
		attempts++
		clock.at = clock.at.Add(5 * time.Second)
		return refused
	}

	err := clock.policy(10*time.Second).Do(context.Background(), attempt)

	require.Error(t, err)
	// Attempt, 5s; pause 1s; attempt, 11s: past the budget, so no third.
	assert.Equal(t, 2, attempts)
	assert.Equal(t, []time.Duration{time.Second}, clock.paused)
}

type timeoutError struct{}

func (timeoutError) Error() string   { return "i/o timeout" }
func (timeoutError) Timeout() bool   { return true }
func (timeoutError) Temporary() bool { return true }

func TestTransientNetworkError(t *testing.T) {
	for _, err := range []error{
		refused,
		fmt.Errorf("failed to connect: %w", refused),
		&net.OpError{Op: "read", Err: os.NewSyscallError("read", syscall.ECONNRESET)},
		&net.OpError{Op: "write", Err: syscall.ECONNABORTED},
		&net.OpError{Op: "dial", Err: syscall.EHOSTUNREACH},
		&net.OpError{Op: "dial", Err: syscall.ENETUNREACH},
		&net.OpError{Op: "dial", Err: syscall.ETIMEDOUT},
		&net.OpError{Op: "dial", Err: timeoutError{}},
		&net.DNSError{Err: "no such host", Name: "db.internal", IsNotFound: true},
		&net.DNSError{Err: "server misbehaving", Name: "db.internal", IsTemporary: true},
		context.DeadlineExceeded,
		fmt.Errorf("handshake: %w", io.EOF),
		fmt.Errorf("handshake: %w", io.ErrUnexpectedEOF),
		errors.Join(errors.New("ipv6 route"), refused),
	} {
		assert.Truef(t, TransientNetworkError(err), "%v", err)
	}

	for _, err := range []error{
		nil,
		errors.New("password authentication failed"),
		context.Canceled,
		x509.UnknownAuthorityError{},
		&net.OpError{Op: "dial", Err: syscall.EACCES},
		&net.AddrError{Err: "missing port in address", Addr: "db"},
	} {
		assert.Falsef(t, TransientNetworkError(err), "%v", err)
	}
}

// TestPolicyForReadsTheConnectBlock, and keeps each engine's own bounds where the block says
// nothing.
func TestPolicyForReadsTheConnectBlock(t *testing.T) {
	cfg := dsconfig.DataSource{Name: "reports"}

	unset := PolicyFor(cfg, "db:5432/app", 5*time.Second, 0, nil)
	assert.Equal(t, "reports", unset.Name)
	assert.Equal(t, "db:5432/app", unset.Target)
	assert.Equal(t, dsconfig.DefaultConnectRetryFor, unset.Budget, "retrying is the default")
	assert.Equal(t, 5*time.Second, unset.AttemptTimeout)

	cfg.Connect = dsconfig.Connect{RetryFor: dsconfig.NoConnectRetry}
	single := PolicyFor(cfg, "db:5432/app", 5*time.Second, 0, nil)
	assert.Zero(t, single.Budget)
	assert.Zero(t, single.AttemptTimeout, "one attempt is not bounded where it never was")

	single = PolicyFor(cfg, "db:1433/app", 30*time.Second, 30*time.Second, nil)
	assert.Equal(t, 30*time.Second, single.AttemptTimeout, "and is where it always was")

	cfg.Connect = dsconfig.Connect{RetryFor: time.Minute, AttemptTimeout: 2 * time.Second}
	set := PolicyFor(cfg, "db:5432/app", 5*time.Second, 0, nil)
	assert.Equal(t, time.Minute, set.Budget)
	assert.Equal(t, 2*time.Second, set.AttemptTimeout)

	cfg.Connect = dsconfig.Connect{RetryFor: dsconfig.NoConnectRetry, AttemptTimeout: 2 * time.Second}
	assert.Equal(t, 2*time.Second, PolicyFor(cfg, "db:5432/app", 5*time.Second, 0, nil).AttemptTimeout,
		"a timeout the config sets bounds a single attempt too")
}

func TestSleepContextHonoursItsContext(t *testing.T) {
	require.NoError(t, SleepContext(context.Background(), time.Millisecond))

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	require.ErrorIs(t, SleepContext(cancelled, time.Hour), context.Canceled)
	assert.Less(t, time.Since(start), time.Second)
}
