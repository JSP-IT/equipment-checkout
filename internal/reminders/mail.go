// Package reminders sends reminder emails about loans that are due or overdue, once per reminder step and
// recipient.
package reminders

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"strconv"
	"strings"
	"time"

	"github.com/JSP-IT/equipment-checkout/internal/outbound"
)

// Message is a plain-text email.
type Message struct {
	To      string
	Subject string
	Text    string
}

// Mailer sends email.
type Mailer interface {
	Send(ctx context.Context, m Message) error
}

// Security of the SMTP connection.
const (
	SecurityStartTLS = "starttls" // plain connection upgraded with STARTTLS (port 587); required, not optional
	SecurityTLS      = "tls"      // TLS from the start (port 465)
	SecurityNone     = "none"     // no encryption: only for a relay on the same host or network
)

// SMTPConfig configures the SMTP mailer.
type SMTPConfig struct {
	Host     string
	Port     int
	Username string
	Password string
	From     string
	Security string
	Timeout  time.Duration
}

// Enabled reports whether SMTP is configured.
func (c SMTPConfig) Enabled() bool { return c.Host != "" }

// Validate checks the configuration.
func (c SMTPConfig) Validate() error {
	if !c.Enabled() {
		return nil
	}
	if c.Port <= 0 || c.Port > 65535 {
		return errors.New("SMTP_PORT is not a valid port")
	}
	if _, err := mail.ParseAddress(c.From); err != nil {
		return errors.New("SMTP_FROM must be an email address, for example \"Equipment Checkout <lending@example.com>\"")
	}
	switch c.Security {
	case SecurityStartTLS, SecurityTLS, SecurityNone:
	default:
		return errors.New("SMTP_SECURITY must be starttls, tls or none")
	}
	if c.Username != "" && c.Security == SecurityNone {
		return errors.New("SMTP credentials need SMTP_SECURITY starttls or tls, so that the password is not sent in clear text")
	}
	return nil
}

// SMTPMailer sends email through an SMTP server.
type SMTPMailer struct {
	Config SMTPConfig
	Out    outbound.Gate // the connection to the server goes through it
	Now    func() time.Time
}

// ValidAddress checks a recipient address: a plain address without a display name or line breaks.
func ValidAddress(s string) bool {
	if s == "" || len(s) > 254 || strings.ContainsAny(s, "\r\n<>,;\"") {
		return false
	}
	a, err := mail.ParseAddress(s)
	return err == nil && a.Address == s && a.Name == ""
}

// Build returns the message in RFC 5322 form, with the subject encoded and the body quoted-printable.
func Build(from string, m Message, now time.Time) ([]byte, error) {
	if !ValidAddress(m.To) {
		return nil, fmt.Errorf("invalid recipient %q", m.To)
	}
	sender, err := mail.ParseAddress(from)
	if err != nil {
		return nil, err
	}
	subject := strings.Join(strings.Fields(m.Subject), " ") // no line breaks: no header injection
	id := make([]byte, 12)
	rand.Read(id)
	domain := sender.Address[strings.LastIndex(sender.Address, "@")+1:]
	var b bytes.Buffer
	fmt.Fprintf(&b, "From: %s\r\n", sender.String())
	fmt.Fprintf(&b, "To: %s\r\n", m.To)
	fmt.Fprintf(&b, "Subject: %s\r\n", mime.QEncoding.Encode("utf-8", subject))
	fmt.Fprintf(&b, "Date: %s\r\n", now.Format(time.RFC1123Z))
	fmt.Fprintf(&b, "Message-ID: <%s@%s>\r\n", hex.EncodeToString(id), domain)
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: text/plain; charset=utf-8\r\n")
	b.WriteString("Content-Transfer-Encoding: quoted-printable\r\n")
	b.WriteString("Auto-Submitted: auto-generated\r\n")
	b.WriteString("\r\n")
	qp := quotedprintable.NewWriter(&b)
	text := strings.ReplaceAll(strings.ReplaceAll(m.Text, "\r\n", "\n"), "\n", "\r\n")
	if _, err := qp.Write([]byte(text)); err != nil {
		return nil, err
	}
	if err := qp.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// Send delivers one message.
func (s *SMTPMailer) Send(ctx context.Context, m Message) error {
	c := s.Config
	now := time.Now
	if s.Now != nil {
		now = s.Now
	}
	body, err := Build(c.From, m, now())
	if err != nil {
		return err
	}
	timeout := c.Timeout
	if timeout == 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	addr := net.JoinHostPort(c.Host, strconv.Itoa(c.Port))
	tlsConfig := &tls.Config{ServerName: c.Host, MinVersion: tls.VersionTLS12}
	var fromStart *tls.Config // nil: a plain connection, upgraded below with STARTTLS
	if c.Security == SecurityTLS {
		fromStart = tlsConfig
	}
	conn, err := s.Out.Dial(ctx, addr, fromStart)
	if err != nil {
		return err
	}
	if deadline, ok := ctx.Deadline(); ok {
		conn.SetDeadline(deadline)
	}
	client, err := smtp.NewClient(conn, c.Host)
	if err != nil {
		conn.Close()
		return err
	}
	defer client.Close()
	if err := client.Hello("localhost"); err != nil {
		return err
	}
	if c.Security == SecurityStartTLS {
		if ok, _ := client.Extension("STARTTLS"); !ok {
			return errors.New("the SMTP server does not offer STARTTLS")
		}
		if err := client.StartTLS(tlsConfig); err != nil {
			return err
		}
	}
	if c.Username != "" {
		if err := client.Auth(smtp.PlainAuth("", c.Username, c.Password, c.Host)); err != nil {
			return err
		}
	}
	sender, _ := mail.ParseAddress(c.From)
	if err := client.Mail(sender.Address); err != nil {
		return err
	}
	if err := client.Rcpt(m.To); err != nil {
		return err
	}
	w, err := client.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(body); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return client.Quit()
}
