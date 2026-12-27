// Package relay says whose request it is that the server sends to itself.
//
// BulkController answers a batch by sending each request in it to the application over HTTP. They
// all come from the server's own address, so whatever counts or checks clients by their address
// saw one client, the server. Where the batch came from therefore travels with the request, in a
// header that only this process can write.
package relay

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"
)

// Header has the addresses of an Origin, the time until which it counts, in milliseconds, and a
// signature of these.
const Header = "X-Gorgany-Relayed-For"

// maxLength is more than Sign writes: two IPv6 addresses, a time, a signature and the spaces.
const maxLength = 200

// Origin is where a batch came from.
type Origin struct {
	// Client is the client's address under the framework's trusted-proxy policy.
	Client netip.Addr
	// Peer is the other end of the connection on which the batch came, which may be a proxy. A
	// limiter with a policy of its own starts from it.
	Peer netip.Addr

	until int64
}

// key signs the header. It is another one in each process and is stored nowhere, so another
// instance of the application does not accept what this one signs.
var key = func() []byte {
	key := make([]byte, 32)
	_, _ = rand.Read(key) // never fails; the program ends if there is no randomness
	return key
}()

// Sign returns the value of Header for the requests of a batch that came from client, over a
// connection from peer, which counts until the given time. It is empty if one of the addresses is
// not an IP address, as on a Unix socket.
//
// Sign once for a batch, not for each request in it: what a header says when the batch begins may
// not hold later (see Until).
func Sign(client, peer string, until time.Time) string {
	clientAddr, clientErr := netip.ParseAddr(client)
	peerAddr, peerErr := netip.ParseAddr(peer)
	if clientErr != nil || peerErr != nil {
		return ""
	}

	claim := canonical(clientAddr).String() + " " + canonical(peerAddr).String() + " " +
		strconv.FormatInt(until.UnixMilli(), 10)
	return claim + " " + signature(claim)
}

// Until returns the time until which a batch with this header may sign, which is the given one or,
// for a batch in a batch, the end of the outer one if that is sooner. Otherwise whoever finds a
// header could renew it for ever.
//
// Ask before the client's address is: if the outer header ends in between, that is no longer the
// client it names.
func Until(header http.Header, until time.Time) time.Time {
	if outer, ok := From(header); ok && outer.until < until.UnixMilli() {
		return time.UnixMilli(outer.until)
	}
	return until
}

// canonical gives one client one spelling, the one that TrustedProxies has for it.
func canonical(addr netip.Addr) netip.Addr { return addr.Unmap().WithZone("") }

// From returns where the batch came from that a request with this header belongs to, if Sign wrote
// so in this process and the time is not over.
func From(header http.Header) (Origin, bool) {
	lines := header.Values(Header)
	if len(lines) != 1 || len(lines[0]) > maxLength {
		return Origin{}, false
	}

	parts := strings.Split(lines[0], " ")
	if len(parts) != 4 || !hmac.Equal([]byte(parts[3]), []byte(signature(strings.Join(parts[:3], " ")))) {
		return Origin{}, false
	}

	client, clientErr := netip.ParseAddr(parts[0])
	peer, peerErr := netip.ParseAddr(parts[1])
	until, untilErr := strconv.ParseInt(parts[2], 10, 64)
	if clientErr != nil || peerErr != nil || untilErr != nil || time.Now().UnixMilli() > until {
		return Origin{}, false
	}
	return Origin{Client: client, Peer: peer, until: until}, true
}

func signature(claim string) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(claim))
	return hex.EncodeToString(mac.Sum(nil))
}
