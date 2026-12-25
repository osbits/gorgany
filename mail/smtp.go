package mail

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	netmail "net/mail"
	"net/smtp"
	"strings"
	"time"
)

// answerTimeout is how long the mail server may take over one answer when the caller sets no
// deadline. RFC 5321 (4.5.3.2) asks a client to wait this long for most commands.
var answerTimeout = 5 * time.Minute

// implicitTlsPort is the port on which a mail server expects TLS from the first byte (RFC 8314). On
// the others it says hello in plain text and offers STARTTLS.
var implicitTlsPort = "465"

// envelopeAddress returns the bare address of "App <app@example.com>". The SMTP commands take
// nothing else, so a sender or a recipient with a display name was refused by the server. One
// net/mail cannot parse is passed on for the server to judge.
func envelopeAddress(address string) string {
	parsed, err := netmail.ParseAddress(address)
	if err != nil {
		return address
	}
	return bareAddress(parsed)
}

// bareAddress writes the address without a name, and with the quotes it needs. net/mail takes them
// off: "a@evil.com> X"@example.com is one valid address, and without its quotes an SMTP command
// for a@evil.com and something more.
func bareAddress(parsed *netmail.Address) string {
	quoted := (&netmail.Address{Address: parsed.Address}).String()
	return strings.TrimSuffix(strings.TrimPrefix(quoted, "<"), ">")
}

// deliver hands the message to the mail server, as smtp.SendMail does, but does not wait for the
// server without end: a caller's deadline bounds the whole of it, and answerTimeout each answer
// when there is none.
//
// Only the deadline of ctx counts. Mail is often sent in the background with the context of the
// request that caused it, which is cancelled as soon as that request is answered, and a message
// lost for that reason would go unnoticed.
func (thiz MailService) deliver(ctx context.Context, from string, to []string, message []byte) error {
	if ctx == nil { // it was not used before, so nobody noticed
		ctx = context.Background()
	}
	dialer := net.Dialer{Timeout: answerTimeout}
	deadline, limited := ctx.Deadline()
	if limited {
		dialer.Deadline = deadline
	}
	conn, err := dialer.Dial("tcp", thiz.buildSmtpAddress())
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	if !limited {
		conn = answeringConn{conn}
	} else if err := conn.SetDeadline(deadline); err != nil {
		return err
	}

	secured := &tls.Config{ServerName: thiz.host, RootCAs: mailRoots}
	if thiz.port == implicitTlsPort {
		conn = tls.Client(conn, secured)
	}

	client, err := smtp.NewClient(conn, thiz.host)
	if err != nil {
		return err
	}
	// Extension says hello itself, but keeps the answer to itself when that fails.
	if err := client.Hello("localhost"); err != nil {
		return err
	}
	if ok, _ := client.Extension("STARTTLS"); ok && thiz.port != implicitTlsPort {
		if err := client.StartTLS(secured); err != nil {
			return err
		}
	}
	if auth := thiz.buildAuth(); auth != nil {
		if ok, _ := client.Extension("AUTH"); !ok {
			return errors.New("smtp: server doesn't support AUTH")
		}
		if err := client.Auth(auth); err != nil {
			return err
		}
	}

	if err := client.Mail(from); err != nil {
		return err
	}
	for _, recipient := range to {
		if err := client.Rcpt(recipient); err != nil {
			return err
		}
	}
	data, err := client.Data()
	if err != nil {
		return err
	}
	if _, err := data.Write(message); err != nil {
		return err
	}
	if err := data.Close(); err != nil {
		return err
	}

	// The server has taken the message. A caller told of an error now would send it again.
	_ = client.Quit()
	return nil
}

// mailRoots are the authorities a server's certificate is checked against, the system's when nil. A
// test sets its own.
var mailRoots *x509.CertPool

// answeringConn gives every read and write answerTimeout to finish.
type answeringConn struct{ net.Conn }

func (c answeringConn) Read(p []byte) (int, error) {
	if err := c.SetReadDeadline(time.Now().Add(answerTimeout)); err != nil {
		return 0, err
	}
	return c.Conn.Read(p)
}

func (c answeringConn) Write(p []byte) (int, error) {
	if err := c.SetWriteDeadline(time.Now().Add(answerTimeout)); err != nil {
		return 0, err
	}
	return c.Conn.Write(p)
}
