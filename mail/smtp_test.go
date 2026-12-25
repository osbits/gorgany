package mail

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"io"
	"mime"
	"mime/multipart"
	"net"
	"net/http/httptest"
	netmail "net/mail"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/osbits/gorgany/v2/app/core"
)

// smtpServer takes one message. It offers AUTH when told to, says nothing at all when silent, and
// refuses every command when closed.
type smtpServer struct {
	auth, silent bool
	closed       bool
	commands     []string
	message      []byte
	done         chan struct{}
	secured      *tls.Config // TLS from the first byte
}

func (s *smtpServer) start(t *testing.T) MailService {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	s.done = make(chan struct{})
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop); _ = listener.Close() })

	go func() {
		defer close(s.done)
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		if s.secured != nil {
			conn = tls.Server(conn, s.secured)
		}
		defer func() { _ = conn.Close() }()
		if s.silent {
			<-stop
			return
		}
		s.serve(conn)
	}()
	host, port, _ := net.SplitHostPort(listener.Addr().String())
	return MailService{sender: "The App <app@example.com>", host: host, port: port}
}

func (s *smtpServer) serve(conn net.Conn) {
	reader := bufio.NewReader(conn)
	answer := func(line string) { _, _ = io.WriteString(conn, line+"\r\n") }
	answer("220 test")
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimSpace(line)
		s.commands = append(s.commands, line)
		if s.closed {
			answer("550 go away")
			continue
		}
		switch strings.ToUpper(strings.Fields(line + " ?")[0]) {
		case "EHLO":
			if s.auth {
				answer("250-test\r\n250 AUTH PLAIN")
			} else {
				answer("250 test")
			}
		case "AUTH":
			answer("235 ok")
		case "MAIL", "RCPT":
			if strings.Count(line, "<") != 1 {
				answer("501 syntax")
				continue
			}
			answer("250 ok")
		case "DATA":
			answer("354 go on")
			for {
				line, err := reader.ReadBytes('\n')
				if err != nil {
					return
				}
				if string(line) == ".\r\n" {
					break
				}
				s.message = append(s.message, line...)
			}
			answer("250 taken")
		case "QUIT":
			return // without an answer: the message was taken all the same
		}
	}
}

// TestSendThroughARelayWithoutAuth: without credentials the service still insisted on AUTH, and
// display names went into the envelope.
func TestSendThroughARelayWithoutAuth(t *testing.T) {
	server := &smtpServer{}
	service := server.start(t)
	m := plainMail()
	m.recipients = []string{"Ann Lee <ann@example.com>"}
	m.cc = []string{"bob@example.com"}
	m.bcc = []string{"Eve <eve@example.com>"}
	m.body = bytes.Repeat([]byte("<p>hello</p>"), 200)
	attached := bytes.Repeat([]byte{0, 1, 2, 250}, 1000)
	m.attachments = []core.IAttachment{&Attachment{Name: "a.bin", Content: attached}}

	require.NoError(t, service.Send(context.Background(), m))
	<-server.done

	var envelope []string
	for _, command := range server.commands {
		assert.NotContains(t, command, "AUTH")
		if strings.HasPrefix(command, "MAIL") || strings.HasPrefix(command, "RCPT") {
			envelope = append(envelope, command)
		}
	}
	assert.Equal(t, []string{"MAIL FROM:<app@example.com>", "RCPT TO:<ann@example.com>",
		"RCPT TO:<bob@example.com>", "RCPT TO:<eve@example.com>"}, envelope)

	for _, line := range strings.Split(string(server.message), "\r\n") {
		assert.LessOrEqual(t, len(line), 200, "a line a server may refuse")
	}
	assert.NotContains(t, string(server.message), "eve@", "a blind copy stays blind")
	assert.Equal(t, [][]byte{m.body, attached}, partsOf(t, server.message))
}

// TestAnAddressCannotCarryACommand: a quoted name may hold any character, and without its quotes
// the rest of it was an SMTP command of the sender's making.
func TestAnAddressCannotCarryACommand(t *testing.T) {
	server := &smtpServer{}
	service := server.start(t)
	m := plainMail()
	m.recipients = []string{`"a@evil.example> ORCPT=rfc822;x"@example.com`, `Jo <"john doe"@example.com>`}
	_ = service.Send(context.Background(), m) // the test server counts brackets, and may refuse
	<-server.done
	for _, command := range server.commands {
		if strings.HasPrefix(command, "RCPT") {
			assert.Regexp(t, `^RCPT TO:<"[^"]*"@example\.com>$`, command)
		}
	}
	for address, want := range map[string]string{
		`"john doe"@example.com`: `"john doe"@example.com`,
		`"john.doe"@example.com`: `john.doe@example.com`,
		`App <app@example.com>`:  `app@example.com`,
		`not an address`:         `not an address`,
	} {
		assert.Equal(t, want, envelopeAddress(address))
	}
}

// TestSendNamesWhatWentWrong: a server that refuses the greeting was said not to support AUTH.
func TestSendNamesWhatWentWrong(t *testing.T) {
	server := &smtpServer{closed: true}
	service := server.start(t)
	service.username, service.password = "app", "secret"
	assert.ErrorContains(t, service.Send(context.Background(), plainMail()), "go away")
}

func TestSendWithoutAContext(t *testing.T) {
	server := &smtpServer{}
	service := server.start(t)
	assert.NotPanics(t, func() {
		require.NoError(t, service.Send(nil, plainMail())) //nolint:staticcheck // it worked before
	})
}

func TestSendSignsInWithCredentials(t *testing.T) {
	server := &smtpServer{auth: true}
	service := server.start(t)
	service.username, service.password = "app", "secret"
	require.NoError(t, service.Send(context.Background(), plainMail()))
	<-server.done
	assert.Contains(t, strings.Join(server.commands, "\n"), "AUTH PLAIN")

	refusing := &smtpServer{}
	service = refusing.start(t)
	service.username, service.password = "app", "secret"
	assert.ErrorContains(t, service.Send(context.Background(), plainMail()), "AUTH")
}

// TestSendDoesNotWaitForeverForASilentServer: Send ignored its context and had no limit.
func TestSendDoesNotWaitForeverForASilentServer(t *testing.T) {
	service := (&smtpServer{silent: true}).start(t)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	started := time.Now()
	assert.Error(t, service.Send(ctx, plainMail()))
	assert.Less(t, time.Since(started), 5*time.Second)

	defer func(before time.Duration) { answerTimeout = before }(answerTimeout)
	answerTimeout = 50 * time.Millisecond
	service = (&smtpServer{silent: true}).start(t)
	assert.Error(t, service.Send(context.Background(), plainMail()), "and without a deadline")
}

// TestSendOutlivesTheRequest: applications send mail in the background with the request's
// context, which ends with the response.
func TestSendOutlivesTheRequest(t *testing.T) {
	server := &smtpServer{}
	service := server.start(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	require.NoError(t, service.Send(ctx, plainMail()))
	<-server.done
	assert.NotEmpty(t, server.message)
}

// partsOf returns the decoded leaves of a message.
func partsOf(t *testing.T, raw []byte) [][]byte {
	t.Helper()
	message, err := netmail.ReadMessage(bytes.NewReader(raw))
	require.NoError(t, err)

	var leaves [][]byte
	var walk func(contentType string, body io.Reader)
	walk = func(contentType string, body io.Reader) {
		mediaType, params, err := mime.ParseMediaType(contentType)
		require.NoError(t, err)
		if !strings.HasPrefix(mediaType, "multipart/") {
			content, err := io.ReadAll(base64.NewDecoder(base64.StdEncoding, body))
			require.NoError(t, err)
			leaves = append(leaves, content)
			return
		}
		for parts := multipart.NewReader(body, params["boundary"]); ; {
			part, err := parts.NextPart()
			if err == io.EOF {
				return
			}
			require.NoError(t, err)
			walk(part.Header.Get("Content-Type"), part)
		}
	}
	walk(message.Header.Get("Content-Type"), message.Body)
	return leaves
}

// TestSendOverTLSFromTheFirstByte: a server on port 465 waits for the client to begin, and the
// service waited for its hello, until the time was up.
func TestSendOverTLSFromTheFirstByte(t *testing.T) {
	web := httptest.NewUnstartedServer(nil)
	web.StartTLS() // for its certificate, which is for 127.0.0.1
	defer web.Close()
	defer func(port string, roots *x509.CertPool) { implicitTlsPort, mailRoots = port, roots }(implicitTlsPort, mailRoots)

	for _, trusted := range []bool{true, false} {
		server := &smtpServer{auth: true, secured: &tls.Config{Certificates: web.TLS.Certificates}}
		service := server.start(t)
		service.username, service.password = "app", "secret"
		implicitTlsPort, mailRoots = service.port, x509.NewCertPool()
		if trusted {
			mailRoots.AddCert(web.Certificate())
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err := service.Send(ctx, plainMail())
		cancel()
		if !trusted {
			var refused *tls.CertificateVerificationError
			require.ErrorAs(t, err, &refused)
			continue
		}
		require.NoError(t, err)
		<-server.done
		assert.Contains(t, string(server.message), "Subject: Monthly report")
	}
}
