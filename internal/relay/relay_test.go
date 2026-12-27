package relay

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func signedHeader(value string) http.Header { return http.Header{Header: {value}} }

func TestTheOriginTravelsWithTheRequest(t *testing.T) {
	for _, c := range []struct{ client, peer, wantClient, wantPeer string }{
		{"203.0.113.7", "203.0.113.7", "203.0.113.7", "203.0.113.7"},
		{"2001:db8::7", "10.0.0.1", "2001:db8::7", "10.0.0.1"},
		// One spelling for one client, the one that ClientIP has for it.
		{"fe80::1%eth0", "fe80::1%eth0", "fe80::1", "fe80::1"},
		{"::ffff:203.0.113.7", "::ffff:203.0.113.7", "203.0.113.7", "203.0.113.7"},
	} {
		origin, ok := From(signedHeader(Sign(c.client, c.peer, time.Now().Add(time.Minute))))
		require.True(t, ok, c.peer)
		assert.Equal(t, c.wantClient, origin.Client.String())
		assert.Equal(t, c.wantPeer, origin.Peer.String())
	}
}

func TestTheLongestHeaderIsAccepted(t *testing.T) {
	long := "2001:db80:1111:2222:3333:4444:5555:6666"
	value := Sign(long, long, time.Now().Add(time.Minute))
	assert.Less(t, len(value), maxLength)
	_, ok := From(signedHeader(value))
	assert.True(t, ok)
}

func TestOnlyWhatThisProcessSignedCounts(t *testing.T) {
	valid := Sign("203.0.113.7", "10.0.0.1", time.Now().Add(time.Minute))
	parts := strings.Split(valid, " ")
	require.Len(t, parts, 4)
	long := "203.0.113.7 10.0.0.1 " + strings.Repeat("0", maxLength) + "99999999999999"

	for name, lines := range map[string][]string{
		"none":                   {},
		"empty":                  {""},
		"no signature":           {strings.Join(parts[:3], " ")},
		"empty signature":        {strings.Join(parts[:3], " ") + " "},
		"another client":         {"198.51.100.9 " + strings.Join(parts[1:], " ")},
		"another peer":           {parts[0] + " 198.51.100.9 " + strings.Join(parts[2:], " ")},
		"a later end":            {parts[0] + " " + parts[1] + " 99999999999999 " + parts[3]},
		"an end that is over":    {Sign("203.0.113.7", "10.0.0.1", time.Now().Add(-time.Second))},
		"two lines":              {valid, valid},
		"longer than one can be": {long + " " + signature(long)},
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

func TestNothingIsSignedWithoutAddresses(t *testing.T) {
	later := time.Now().Add(time.Minute)
	assert.Empty(t, Sign("@", "203.0.113.7", later), "a Unix socket has no address")
	assert.Empty(t, Sign("203.0.113.7", "", later))
}

func TestABatchInABatchCountsNoLongerThanTheOuterOne(t *testing.T) {
	now := time.Now().Truncate(time.Millisecond)
	outer := signedHeader(Sign("203.0.113.7", "10.0.0.1", now.Add(time.Minute)))

	assert.True(t, now.Add(time.Minute).Equal(Until(outer, now.Add(time.Hour))))
	assert.True(t, now.Add(time.Second).Equal(Until(outer, now.Add(time.Second))))
	assert.True(t, now.Add(time.Hour).Equal(Until(http.Header{}, now.Add(time.Hour))))
}
