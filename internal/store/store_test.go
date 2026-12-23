package store

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/Sekanko/VeniceVote/internal/store/db"
)

func TestOpenMigratesAndReopens(t *testing.T) {
	path := filepath.Join(t.TempDir(), "zażółć 1", "test.db")
	for range 2 { // drugie otwarcie nie może powtórzyć migracji
		s, err := Open(t.Context(), path)
		if err != nil {
			t.Fatal(err)
		}
		var mode string
		var fk int
		if err := s.DB.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil || mode != "wal" {
			t.Fatalf("journal_mode = %q, %v", mode, err)
		}
		if err := s.DB.QueryRow("PRAGMA foreign_keys").Scan(&fk); err != nil || fk != 1 {
			t.Fatalf("foreign_keys = %d, %v", fk, err)
		}
		s.Close()
	}
}

func TestTxRollsBackOnError(t *testing.T) {
	s, err := Open(t.Context(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	boom := errors.New("boom")
	err = s.Tx(t.Context(), func(q *db.Queries) error {
		if err := q.UpsertUser(t.Context(), db.UpsertUserParams{ID: "u", DisplayName: "U"}); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if users, err := s.ListUsers(t.Context(), []string{"u"}); err != nil || len(users) != 0 {
		t.Fatal("transakcja nie została cofnięta")
	}
}
