// Package config czyta ustawienia ze zmiennych środowiskowych.
package config

import (
	"encoding/hex"
	"errors"
	"fmt"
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

	BackupDir  string // pusty = bez kopii zapasowych
	BackupDays int
}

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
