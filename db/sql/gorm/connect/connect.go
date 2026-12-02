// Package connect makes a datasource's first connection, patiently.
//
// Every engine's constructor connects before it returns, unless lazy_connect says otherwise,
// and the provider panics when a constructor fails. Until v2.7.0 Postgres and MySQL tried
// once: a network that was a few seconds late, which is ordinary when a container starts,
// failed the boot of an application whose database was healthy. This package is the loop that
// keeps trying within the budget the datasource's `connect` block sets, and the classification
// of the network errors worth another attempt. What a server's own error means is the
// engine's to say, so each engine passes its own test for that.
package connect

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"syscall"
	"time"

	dsconfig "github.com/osbits/gorgany/v2/db/sql/config"
	"github.com/osbits/gorgany/v2/log"
)

// pauses are the waits after the first failed attempts; later ones repeat the last. They grow
// so a gap of a second costs a second, and stop growing so a server that takes a while is
// still asked every few seconds.
var pauses = []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second}

// Policy is how one datasource makes its first connection.
type Policy struct {
	// Name is the datasource's registered name and Target its server as messages name it,
	// host:port/db. Neither holds a credential.
	Name   string
	Target string

	// Budget is how long to keep trying: no attempt starts once this long has passed since
	// the first began. Zero means one attempt.
	Budget time.Duration

	// AttemptTimeout bounds one attempt. Zero means no bound.
	AttemptTimeout time.Duration

	// Transient reports whether an attempt's error may pass on its own, so that another
	// attempt is worth making. Nil means TransientNetworkError.
	Transient func(error) bool

	// Sleep, Now and Warn are for tests; nil means the real ones.
	Sleep func(ctx context.Context, d time.Duration) error
	Now   func() time.Time
	Warn  func(msg string)
}

// PolicyFor is the policy cfg asks for.
//
// retryingTimeout is the engine's bound on one attempt while it retries, and singleTimeout
// its bound when it makes one attempt only; cfg's own attempt_timeout replaces either. They
// differ because an engine that never bounded its single attempt must not start to when an
// application asks for exactly the old behaviour with retry_for: 0.
func PolicyFor(cfg dsconfig.DataSource, target string, retryingTimeout, singleTimeout time.Duration, transient func(error) bool) Policy {
	policy := Policy{
		Name:           cfg.Name,
		Target:         target,
		Budget:         cfg.Connect.Budget(),
		AttemptTimeout: cfg.Connect.AttemptTimeout,
		Transient:      transient,
	}
	if policy.AttemptTimeout == 0 {
		policy.AttemptTimeout = singleTimeout
		if policy.Budget > 0 {
			policy.AttemptTimeout = retryingTimeout
		}
	}
	return policy
}

// Do runs attempt until it succeeds, fails with an error that will not pass, or the budget is
// spent, and returns nil or the last attempt's error.
//
// Each failed attempt that is followed by another logs one warning, naming the datasource,
// the error and the time left. An error returned after more than one attempt says how many
// were made and wraps the last one, so errors.As still finds the driver's error in it. One
// returned from the first attempt is the attempt's own, unchanged.
//
// The last pause is cut to what is left of the budget, so a server that comes up at any point
// within it is found. An attempt in flight when the budget runs out is not cut short: it ends
// by its own timeout, so the whole takes at most the budget and one attempt more.
func (p Policy) Do(ctx context.Context, attempt func(ctx context.Context) error) error {
	now := p.Now
	if now == nil {
		now = time.Now
	}
	transient := p.Transient
	if transient == nil {
		transient = TransientNetworkError
	}

	started := now()
	for attempts := 1; ; attempts++ {
		err := p.once(ctx, attempt)
		if err == nil {
			return nil
		}
		if p.Budget <= 0 || ctx.Err() != nil || !transient(err) {
			return describe(err, attempts, now().Sub(started), "")
		}

		remaining := p.Budget - now().Sub(started)
		if remaining <= 0 {
			return describe(err, attempts, now().Sub(started), ", which is all connect.retry_for allows")
		}

		pause := pauses[min(attempts, len(pauses))-1]
		if pause > remaining {
			pause = remaining
		}
		p.warn(fmt.Sprintf("db: cannot connect to %s yet (attempt %d): %v. Trying again in %s; "+
			"giving up in %s (connect.retry_for)",
			p.subject(), attempts, err, pause.Round(time.Millisecond), remaining.Round(time.Millisecond)))

		if p.sleep(ctx, pause) != nil {
			return describe(err, attempts, now().Sub(started), "")
		}
	}
}

// once makes one attempt under the attempt timeout.
func (p Policy) once(ctx context.Context, attempt func(ctx context.Context) error) error {
	if p.AttemptTimeout <= 0 {
		return attempt(ctx)
	}
	attemptCtx, cancel := context.WithTimeout(ctx, p.AttemptTimeout)
	defer cancel()
	return attempt(attemptCtx)
}

// describe says how long a connection was tried for, when it was tried more than once.
func describe(err error, attempts int, elapsed time.Duration, why string) error {
	if attempts == 1 {
		return err
	}
	return fmt.Errorf("still failing after %d attempts over %s%s: %w",
		attempts, elapsed.Round(time.Millisecond), why, err)
}

// subject names the datasource in a warning: by its name and server, or by whichever is known.
func (p Policy) subject() string {
	switch {
	case p.Name != "" && p.Target != "":
		return fmt.Sprintf("datasource %q (%s)", p.Name, p.Target)
	case p.Name != "":
		return fmt.Sprintf("datasource %q", p.Name)
	default:
		return p.Target
	}
}

func (p Policy) warn(msg string) {
	if p.Warn != nil {
		p.Warn(msg)
		return
	}
	log.Log().Warn(msg)
}

func (p Policy) sleep(ctx context.Context, d time.Duration) error {
	if p.Sleep != nil {
		return p.Sleep(ctx, d)
	}
	return SleepContext(ctx, d)
}

// SleepContext pauses for d, or until ctx is done.
func SleepContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// TransientNetworkError reports whether err is the network saying "not now": the failures a
// connection attempt has while a container's network is being attached, a server or a proxy
// beside the application is still starting, or a gateway is failing over.
//
//   - A timeout, including an attempt that ran out of its own time.
//   - A connection refused, reset or aborted, or closed in the middle of the handshake.
//   - A host or network that is unreachable.
//   - A name that does not resolve.
//
// A refused connection and an unresolved name are also what a wrong host or port look like,
// and the network cannot tell which it is. They are retried all the same, because the cost of
// being wrong is small and visible, the budget and a warning for each attempt, and the cost of
// not retrying is a failed rollout of a healthy application.
//
// Nothing else is: a TLS certificate that does not verify, and any error a server sends once
// it has been reached, fail the same way on every attempt. An engine decides about its
// server's errors before it asks here.
func TransientNetworkError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	for _, errno := range []syscall.Errno{
		syscall.ECONNREFUSED, syscall.ECONNRESET, syscall.ECONNABORTED,
		syscall.EHOSTUNREACH, syscall.ENETUNREACH, syscall.ETIMEDOUT, syscall.EPIPE,
	} {
		if errors.Is(err, errno) {
			return true
		}
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}
