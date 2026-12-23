// Package config czyta ustawienia ze zmiennych środowiskowych.
package config

import (
	"encoding/hex"
	"errors"
	"fmt"
	"net/mail"
	"net/url"
	"os"
	"strconv"
	"strings"
)

type Config struct {
	Addr      string // adres nasłuchu, np. ":8082"
	PublicURL string // adres widoczny w przeglądarce, bez ukośnika na końcu
	DBPath    string

	Issuer       string // adres SekankoAuth
	ClientID     string
	ClientSecret string
	SecretKey    []byte // 32 bajty: szyfruje tokeny w bazie i ciasteczko logowania

	Discord Discord
	Mail    Mail

	BackupDir  string // pusty = bez kopii zapasowych
	BackupDays int
}

// Discord to bot, który wysyła wyniki. Bez tych danych aplikacja działa, tylko nie oferuje wysyłania.
type Discord struct {
	URL          string // https://discord.com; lokalnie zastępczy serwer z cmd/devauth
	ClientID     string
	ClientSecret string
	BotToken     string
}

// Mail to serwer SMTP. Bez niego (tylko lokalnie) e-maile trafiają do logu.
type Mail struct {
	Host, Port, Username, Password string

	From    string // nadawca, np. "VeniceVote <no-reply@sekankodev.pl>"
	Contact string // punkt kontaktowy z regulaminu; tu przychodzą zgłoszenia i odpowiedzi
}

func (d Discord) Enabled() bool { return d.BotToken != "" }

// Secure mówi, czy ciasteczka mają działać tylko po HTTPS. Lokalnie używamy http.
func (c Config) Secure() bool { return strings.HasPrefix(c.PublicURL, "https://") }

func FromEnv() (Config, error) {
	var errs []error
	required := func(name string) string {
		v := os.Getenv(name)
		if v == "" {
			errs = append(errs, fmt.Errorf("ustaw zmienną %s", name))
		}
		return v
	}
	c := Config{
		Addr:         or(os.Getenv("ADDR"), ":8082"),
		PublicURL:    strings.TrimRight(required("PUBLIC_URL"), "/"),
		DBPath:       or(os.Getenv("DB_PATH"), "data/venicevote.db"),
		Issuer:       required("AUTH_ISSUER"),
		ClientID:     required("AUTH_CLIENT_ID"),
		ClientSecret: required("AUTH_CLIENT_SECRET"),
		BackupDir:    os.Getenv("BACKUP_DIR"),
		Discord: Discord{
			URL:          strings.TrimRight(or(os.Getenv("DISCORD_URL"), "https://discord.com"), "/"),
			ClientID:     os.Getenv("DISCORD_CLIENT_ID"),
			ClientSecret: os.Getenv("DISCORD_CLIENT_SECRET"),
			BotToken:     os.Getenv("DISCORD_BOT_TOKEN"),
		},
	}
	c.Mail = Mail{
		Host: os.Getenv("SMTP_HOST"), Port: or(os.Getenv("SMTP_PORT"), "587"),
		Username: os.Getenv("SMTP_USERNAME"), Password: os.Getenv("SMTP_PASSWORD"),
		From:    or(os.Getenv("MAIL_FROM"), "VeniceVote <no-reply@sekankodev.pl>"),
		Contact: or(os.Getenv("CONTACT_EMAIL"), "kontakt@sekankodev.pl"),
	}
	if c.Secure() {
		required("SMTP_HOST") // regulamin obiecuje potwierdzenia i decyzje e-mailem
	}
	for _, address := range []string{c.Mail.From, c.Mail.Contact} {
		if _, err := mail.ParseAddress(address); err != nil {
			errs = append(errs, fmt.Errorf("nieprawidłowy adres e-mail %q: %w", address, err))
		}
	}
	if d := c.Discord; (d.ClientID == "") != (d.BotToken == "") || (d.ClientSecret == "") != (d.BotToken == "") {
		errs = append(errs, errors.New("ustaw wszystkie trzy albo żadną: DISCORD_CLIENT_ID, DISCORD_CLIENT_SECRET, DISCORD_BOT_TOKEN"))
	}
	if u, err := url.Parse(c.PublicURL); err != nil || u.Host == "" || u.Path != "" {
		errs = append(errs, errors.New("PUBLIC_URL musi mieć postać https://host, bez ścieżki"))
	}
	key, err := hex.DecodeString(required("SECRET_KEY"))
	if err != nil || len(key) != 32 {
		errs = append(errs, errors.New("SECRET_KEY musi mieć 64 znaki szesnastkowe (openssl rand -hex 32)"))
	}
	c.SecretKey = key
	c.BackupDays, err = strconv.Atoi(or(os.Getenv("BACKUP_RETENTION_DAYS"), "14"))
	if err != nil || c.BackupDays < 1 {
		errs = append(errs, errors.New("BACKUP_RETENTION_DAYS musi być liczbą dodatnią"))
	}
	return c, errors.Join(errs...)
}

func or(v, fallback string) string {
	if v == "" {
		return fallback
	}
	return v
}
