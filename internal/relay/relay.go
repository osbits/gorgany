// Package relay says whose request it is that the server sends to itself.
//
// BulkController answers a batch by sending each request in it to the application over HTTP. They
// all come from the server's own address, so whatever counts or checks clients by their address
// saw one client, the server. The address of the client therefore travels with the request, in a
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

// Header has the address of the client, the time until which it counts, in milliseconds, and a
// signature of both.
const Header = "X-Gorgany-Relayed-For"

// key signs the header. It is another one in each process and is stored nowhere, so a request that
// another instance of the application answers counts as the server's, as every one did before.
var key = func() []byte {
	key := make([]byte, 32)
	_, _ = rand.Read(key) // never fails; the program ends if there is no randomness
	return key
}()

// Sign writes into header that client is whose request it is, until the given time. It replaces
// what the header had, and leaves none if client is not an address.
func Sign(header http.Header, client string, until time.Time) {
	header.Del(Header)

	addr, err := netip.ParseAddr(client)
	if err != nil {
		return
	}
	claim := addr.String() + " " + strconv.FormatInt(until.UnixMilli(), 10)
	header.Set(Header, claim+" "+signature(claim))
}

// Client returns whose request it is, if Sign wrote so in this process and the time is not over.
func Client(header http.Header) (string, bool) {
	lines := header.Values(Header)
	if len(lines) != 1 {
		return "", false
	}

	end := strings.LastIndexByte(lines[0], ' ')
	if end < 0 {
		return "", false
	}
	claim := lines[0][:end]
	if !hmac.Equal([]byte(lines[0][end+1:]), []byte(signature(claim))) {
		return "", false
	}

	client, until, _ := strings.Cut(claim, " ")
	millis, err := strconv.ParseInt(until, 10, 64)
	if err != nil || time.Now().UnixMilli() > millis {
		return "", false
	}
	return client, true
}

func signature(claim string) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(claim))
	return hex.EncodeToString(mac.Sum(nil))
}
