package relay

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTheClientTravelsWithTheRequest(t *testing.T) {
	for _, client := range []string{"203.0.113.7", "2001:db8::7", "fe80::1%eth0"} {
		header := http.Header{}
		Sign(header, client, time.Now().Add(time.Minute))
		got, ok := Client(header)
		assert.True(t, ok)
		assert.Equal(t, client, got)
	}
}

func TestOnlyWhatThisProcessSignedCounts(t *testing.T) {
	signed := func(client string, until time.Time) string {
		header := http.Header{}
		Sign(header, client, until)
		return header.Get(Header)
	}
	later := time.Now().Add(time.Minute)
	valid := signed("203.0.113.7", later)
	parts := strings.Split(valid, " ")
	require.Len(t, parts, 3)

	for name, lines := range map[string][]string{
		"none":                {},
		"empty":               {""},
		"no signature":        {parts[0] + " " + parts[1]},
		"empty signature":     {parts[0] + " " + parts[1] + " "},
		"another address":     {"198.51.100.9 " + parts[1] + " " + parts[2]},
		"a later end":         {parts[0] + " 99999999999999 " + parts[2]},
		"an end that is over": {signed("203.0.113.7", time.Now().Add(-time.Second))},
		"two lines":           {valid, valid},
	} {
		_, ok := Client(http.Header{Header: lines})
		assert.False(t, ok, name)
	}

	old := key
	t.Cleanup(func() { key = old })
	key = []byte("the key of another process")
	_, ok := Client(http.Header{Header: {valid}})
	assert.False(t, ok, "another process")
}

func TestSignReplacesWhatWasThere(t *testing.T) {
	header := http.Header{Header: {"a", "b"}}
	Sign(header, "@", time.Now().Add(time.Minute)) // the peer of a Unix socket
	assert.Empty(t, header.Values(Header))

	header = http.Header{Header: {"a", "b"}}
	Sign(header, "203.0.113.7", time.Now().Add(time.Minute))
	client, ok := Client(header)
	assert.True(t, ok)
	assert.Equal(t, "203.0.113.7", client)
}
