package relay

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func batchFrom(peer string) *http.Request {
	return &http.Request{RemoteAddr: peer, Header: http.Header{}}
}

func TestTheOriginTravelsWithTheRequest(t *testing.T) {
	for _, c := range []struct{ peer, client, wantPeer, wantClient string }{
		{"203.0.113.7:50000", "203.0.113.7", "203.0.113.7", "203.0.113.7"},
		{"10.0.0.1:50000", "2001:db8::7", "10.0.0.1", "2001:db8::7"},
		// One spelling for one client, the one that ClientIP has for it.
		{"[fe80::1%eth0]:50000", "fe80::1%eth0", "fe80::1", "fe80::1"},
		{"[::ffff:203.0.113.7]:50000", "::ffff:203.0.113.7", "203.0.113.7", "203.0.113.7"},
	} {
		header := http.Header{}
		Sign(header, batchFrom(c.peer), c.client, time.Now().Add(time.Minute))
		origin, ok := From(header)
		require.True(t, ok, c.peer)
		assert.Equal(t, c.wantPeer, origin.Peer.String())
		assert.Equal(t, c.wantClient, origin.Client.String())
	}
}

func TestTheLongestHeaderIsAccepted(t *testing.T) {
	long := "2001:db80:1111:2222:3333:4444:5555:6666"
	header := http.Header{}
	Sign(header, batchFrom("["+long+"]:50000"), long, time.Now().Add(time.Minute))
	assert.Less(t, len(header.Get(Header)), maxLength)
	_, ok := From(header)
	assert.True(t, ok)
}

func TestOnlyWhatThisProcessSignedCounts(t *testing.T) {
	signed := func(until time.Time) string {
		header := http.Header{}
		Sign(header, batchFrom("10.0.0.1:50000"), "203.0.113.7", until)
		return header.Get(Header)
	}
	valid := signed(time.Now().Add(time.Minute))
	parts := strings.Split(valid, " ")
	require.Len(t, parts, 4)

	for name, lines := range map[string][]string{
		"none":                 {},
		"empty":                {""},
		"no signature":         {strings.Join(parts[:3], " ")},
		"empty signature":      {strings.Join(parts[:3], " ") + " "},
		"another client":       {"198.51.100.9 " + strings.Join(parts[1:], " ")},
		"another peer":         {parts[0] + " 198.51.100.9 " + strings.Join(parts[2:], " ")},
		"a later end":          {parts[0] + " " + parts[1] + " 99999999999999 " + parts[3]},
		"an end that is over":  {signed(time.Now().Add(-time.Second))},
		"two lines":            {valid, valid},
		"more than one can be": {strings.Repeat("x", 1<<20)},
	} {
		_, ok := From(http.Header{Header: lines})
		assert.False(t, ok, name)
	}

	old := key
	t.Cleanup(func() { key = old })
	key = []byte("the key of another process")
	_, ok := From(http.Header{Header: {valid}})
	assert.False(t, ok, "another process")
}

func TestSignReplacesWhatWasThere(t *testing.T) {
	later := time.Now().Add(time.Minute)

	for peer, client := range map[string]string{"@": "203.0.113.7", "203.0.113.7:50000": "@"} {
		header := http.Header{Header: {"a", "b"}}
		Sign(header, batchFrom(peer), client, later)
		assert.Empty(t, header.Values(Header), "a Unix socket has no address")
	}

	header := http.Header{Header: {"a", "b"}}
	Sign(header, batchFrom("203.0.113.7:50000"), "203.0.113.7", later)
	_, ok := From(header)
	assert.True(t, ok)
}

// The inner batch comes from the server. Its origin is the outer one's, and signing it again does not
// make a header count longer, or whoever finds one could renew it for ever.
func TestABatchInABatchHasTheOriginOfTheOuterOne(t *testing.T) {
	inner := batchFrom("127.0.0.1:50000")
	Sign(inner.Header, batchFrom("10.0.0.1:50000"), "203.0.113.7", time.Now().Add(time.Minute))
	outer, ok := From(inner.Header)
	require.True(t, ok)

	header := http.Header{}
	Sign(header, inner, "203.0.113.7", time.Now().Add(time.Hour))
	origin, ok := From(header)
	require.True(t, ok)
	assert.Equal(t, outer, origin)
}
