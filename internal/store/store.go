// Package store to baza SQLite: otwarcie, migracje i transakcje. Zapytania generuje sqlc (katalog db).
package store

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"sync"

	"github.com/pressly/goose/v3"
	_ "modernc.org/sqlite"

	"github.com/Sekanko/VeniceVote/internal/store/db"
)

//go:embed migrations/*.sql
var migrations embed.FS

type Store struct {
	*db.Queries
	DB *sql.DB

	// ErasedLog to plik z listą usuniętych kont, poza bazą; pusty = bez listy. Zobacz ReplayErasures.
	ErasedLog string
	erasedMu  sync.Mutex
}

func Open(ctx context.Context, path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	params := url.Values{
		"_pragma": {"busy_timeout(5000)", "journal_mode(WAL)", "synchronous(NORMAL)", "foreign_keys(1)",
			"secure_delete(1)"},
		// Transakcja od razu bierze blokadę zapisu, więc to, co odczytała, nie zmieni się do jej końca.
		"_txlock": {"immediate"},
	}
	conn, err := sql.Open("sqlite", "file:"+(&url.URL{Path: path}).EscapedPath()+"?"+params.Encode())
	if err != nil {
		return nil, err
	}
	conn.SetMaxOpenConns(4)
	if err := migrate(ctx, conn); err != nil {
		conn.Close()
		return nil, fmt.Errorf("migracje: %w", err)
	}
	return &Store{Queries: db.New(conn), DB: conn}, nil
}

func migrate(ctx context.Context, conn *sql.DB) error {
	files, err := fs.Sub(migrations, "migrations")
	if err != nil {
		return err
	}
	provider, err := goose.NewProvider(goose.DialectSQLite3, conn, files)
	if err != nil {
		return err
	}
	_, err = provider.Up(ctx)
	return err
}

func (s *Store) Close() error { return s.DB.Close() }

// Tx wykonuje fn w jednej transakcji zapisu. Błąd z fn cofa wszystko.
func (s *Store) Tx(ctx context.Context, fn func(q *db.Queries) error) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(s.WithTx(tx)); err != nil {
		return err
	}
	return tx.Commit()
}
