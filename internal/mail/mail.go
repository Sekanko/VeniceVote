// Package mail wysyła e-maile z kolejki w bazie, więc awaria serwera pocztowego żadnego nie gubi.
package mail

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/Sekanko/VeniceVote/internal/config"
	"github.com/Sekanko/VeniceVote/internal/store"
	"github.com/Sekanko/VeniceVote/internal/store/db"
)

const (
	maxAttempts = 20 // przy przerwach do 6 godzin to ponad 3 dni
	maxPause    = 6 * time.Hour
	timeout     = 20 * time.Second
)

type Outbox struct {
	cfg  config.Mail
	st   *store.Store
	wake chan struct{}
}

func New(cfg config.Mail, st *store.Store) *Outbox {
	return &Outbox{cfg: cfg, st: st, wake: make(chan struct{}, 1)}
}

// Contact to adres, pod którym odpowiada człowiek.
func (o *Outbox) Contact() string { return o.cfg.Contact }

// Add dopisuje e-mail w tej samej transakcji co zdarzenie, o którym mówi. Po jej zapisaniu wywołaj Wake.
func (o *Outbox) Add(ctx context.Context, q *db.Queries, to, subject, body string) error {
	return q.InsertMail(ctx, db.InsertMailParams{Recipient: to, Subject: subject, Body: body})
}

func (o *Outbox) Wake() {
	select {
	case o.wake <- struct{}{}:
	default:
	}
}

func (o *Outbox) Run(ctx context.Context) {
	for {
		more, err := o.flush(ctx)
		if err != nil && ctx.Err() == nil {
			slog.Error("wysyłanie e-maili", "err", err)
		}
		if more && err == nil {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-o.wake:
		case <-time.After(time.Minute):
		}
	}
}

// flush wysyła jedną porcję. more mówi, że w kolejce mogą czekać następne.
func (o *Outbox) flush(ctx context.Context) (more bool, err error) {
	due, err := o.st.ListDueMails(ctx, time.Now().UnixMilli())
	if err != nil {
		return false, err
	}
	for _, m := range due {
		if ctx.Err() != nil {
			return false, nil
		}
		problem := o.send(ctx, m)
		if problem != nil && m.Attempts+1 < maxAttempts {
			slog.Warn("e-mail nie wyszedł, ponowię", "id", m.ID, "err", problem)
			pause := min(time.Minute<<m.Attempts, maxPause)
			err = o.st.PostponeMail(ctx, db.PostponeMailParams{NextTryAt: time.Now().Add(pause).UnixMilli(), ID: m.ID})
		} else {
			if problem != nil {
				slog.Error("e-mail porzucony po wielu próbach", "id", m.ID, "subject", m.Subject, "err", problem)
			}
			err = o.st.DeleteMail(ctx, m.ID)
		}
		if err != nil {
			return false, err
		}
	}
	return len(due) > 0, nil
}

func (o *Outbox) send(ctx context.Context, m db.Mail) error {
	if o.cfg.Host == "" {
		slog.Info("e-mail (brak SMTP_HOST, tylko w logu)", "to", m.Recipient, "subject", m.Subject, "body", m.Body)
		return nil
	}
	from, err := mail.ParseAddress(o.cfg.From)
	if err != nil {
		return err
	}
	conn, err := (&net.Dialer{Timeout: timeout}).DialContext(ctx, "tcp", net.JoinHostPort(o.cfg.Host, o.cfg.Port))
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(timeout)); err != nil {
		return err
	}
	client, err := smtp.NewClient(conn, o.cfg.Host)
	if err != nil {
		return err
	}
	if ok, _ := client.Extension("STARTTLS"); ok {
		if err := client.StartTLS(&tls.Config{ServerName: o.cfg.Host}); err != nil {
			return err
		}
	} else if ip := net.ParseIP(o.cfg.Host); o.cfg.Host != "localhost" && !ip.IsLoopback() {
		return errors.New("serwer SMTP nie obsługuje STARTTLS")
	}
	if o.cfg.Username != "" {
		if err := client.Auth(smtp.PlainAuth("", o.cfg.Username, o.cfg.Password, o.cfg.Host)); err != nil {
			return err
		}
	}
	if err := client.Mail(from.Address); err != nil {
		return err
	}
	if err := client.Rcpt(m.Recipient); err != nil {
		return err
	}
	w, err := client.Data()
	if err != nil {
		return err
	}
	if err := o.write(w, from, m); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	_ = client.Quit() // list jest już przyjęty
	return nil
}

func (o *Outbox) write(w io.Writer, from *mail.Address, m db.Mail) error {
	_, domain, _ := strings.Cut(from.Address, "@")
	_, err := fmt.Fprintf(w, "From: %s\r\nTo: <%s>\r\nReply-To: <%s>\r\nSubject: %s\r\nDate: %s\r\nMessage-ID: <%s@%s>\r\n"+
		"MIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: quoted-printable\r\n"+
		"Auto-Submitted: auto-generated\r\n\r\n",
		from, m.Recipient, o.cfg.Contact, mime.QEncoding.Encode("utf-8", m.Subject),
		time.Now().Format(time.RFC1123Z), uuid.NewString(), domain)
	if err != nil {
		return err
	}
	body := quotedprintable.NewWriter(w)
	if _, err := io.WriteString(body, m.Body); err != nil {
		return err
	}
	return body.Close()
}
