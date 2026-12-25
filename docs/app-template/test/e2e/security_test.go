//go:build e2e

package e2e

import (
	"fmt"
	"net/http"
	"strconv"
	"testing"
)

func TestMutatingWithoutACsrfTokenIsForbidden(t *testing.T) {
	base := live(t)

	r := call(t, http.MethodPost, base+"/api/v1/notes", map[string]string{"title": "forged"}, nil)
	if r.status != http.StatusForbidden {
		t.Fatalf("POST without a CSRF token = %d, want 403", r.status)
	}
}

func TestCrossOriginMutationIsForbidden(t *testing.T) {
	base := live(t)
	b := newBrowser(t, base)

	header := b.header()
	header.Set("Origin", "https://attacker.example")
	r := call(t, http.MethodPost, base+"/api/v1/notes", map[string]string{"title": "forged"}, header)
	if r.status != http.StatusForbidden {
		t.Fatalf("cross-origin POST = %d, want 403", r.status)
	}
}

func TestCreatingANoteRequiresSignIn(t *testing.T) {
	base := live(t)
	b := newBrowser(t, base)

	// A valid session and token, but nobody signed in: the CSRF check passes and the
	// route's AuthMiddleware refuses.
	r := call(t, http.MethodPost, base+"/api/v1/notes", map[string]string{"title": "anonymous"}, b.header())
	if r.status != http.StatusUnauthorized {
		t.Fatalf("signed-out POST = %d, want 401", r.status)
	}
}

// The stack lists no proxy, so a client that makes up a new X-Forwarded-For for every
// request still spends one budget. If the header were believed, each request would have a
// full budget of its own and the remaining count would never fall.
func TestAForgedClientAddressDoesNotResetTheRateLimit(t *testing.T) {
	base := live(t)

	const requests = 20
	lowest := -1
	limit := 0
	for i := range requests {
		r := call(t, http.MethodGet, base+"/csrf", nil,
			http.Header{"X-Forwarded-For": {fmt.Sprintf("203.0.113.%d", i+1)}})
		if r.status != http.StatusOK {
			t.Fatalf("GET /csrf = %d, want 200", r.status)
		}
		var err error
		if limit, err = strconv.Atoi(r.header.Get("X-RateLimit-Limit")); err != nil {
			t.Fatalf("X-RateLimit-Limit: %v", err)
		}
		remaining, err := strconv.Atoi(r.header.Get("X-RateLimit-Remaining"))
		if err != nil {
			t.Fatalf("X-RateLimit-Remaining: %v", err)
		}
		if lowest < 0 || remaining < lowest {
			lowest = remaining
		}
	}
	// Tokens refill as the loop runs, so ask only for clearly more than one spent.
	if lowest > limit-5 {
		t.Fatalf("after %d requests %d of %d are left: the forged header is believed", requests, lowest, limit)
	}
}
