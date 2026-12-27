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

// Sign writes into header that it belongs to a request of the batch, which came from client, and
// that this counts until the given time. It replaces what the header had, and leaves none if one of
// the addresses is not an IP address, as on a Unix socket.
//
// A batch in a batch came from where the outer one did, and does not count longer than that one.
func Sign(header http.Header, batch *http.Request, client string, until time.Time) {
	header.Del(Header)

	origin := Origin{until: until.UnixMilli()}
	if outer, ok := From(batch.Header); ok {
		origin.Peer, origin.until = outer.Peer, min(outer.until, origin.until)
	} else if peer, err := netip.ParseAddrPort(batch.RemoteAddr); err == nil {
		origin.Peer = canonical(peer.Addr())
	} else {
		return
	}

	addr, err := netip.ParseAddr(client)
	if err != nil {
		return
	}
	origin.Client = canonical(addr)

	claim := origin.Client.String() + " " + origin.Peer.String() + " " + strconv.FormatInt(origin.until, 10)
	header.Set(Header, claim+" "+signature(claim))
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
