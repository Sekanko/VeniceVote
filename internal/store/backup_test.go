package store

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Sekanko/VeniceVote/internal/store/db"
)

func TestErasedAccountsStayErasedAfterRestore(t *testing.T) {
	dir := t.TempDir()
	open := func(path string) *Store {
		s, err := Open(t.Context(), path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		s.ErasedLog = filepath.Join(dir, "usuniete.jsonl")
		return s
	}
	count := func(s *Store) (n int) {
		if err := s.DB.QueryRow("SELECT count(*) FROM users").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	live := open(filepath.Join(dir, "live.db"))
	for _, id := range []string{"anna", "bartek"} {
		if err := live.UpsertUser(t.Context(), db.UpsertUserParams{ID: id, DisplayName: "Tajna nazwa " + id, SearchName: id}); err != nil {
			t.Fatal(err)
		}
	}
	if err := live.Backup(t.Context(), dir, 14, now); err != nil {
		t.Fatal(err)
	}
	if _, err := live.EraseUser(t.Context(), "bartek", "j1", now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"live.db", "live.db-wal"} {
		if raw, _ := os.ReadFile(filepath.Join(dir, file)); bytes.Contains(raw, []byte("Tajna nazwa bartek")) {
			t.Fatalf("dane usuniętego konta zostały w pliku %s", file)
		}
	}

	// Urwany wpis nie może przeszkodzić ani w następnym zapisie, ani w odczycie.
	torn, err := os.OpenFile(live.ErasedLog, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := torn.WriteString(`{"userId":"cel`); err != nil {
		t.Fatal(err)
	}
	torn.Close()
	if _, err := live.EraseUser(t.Context(), "celina", "j2", now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if list, err := live.readErasures(); err != nil || len(list) != 2 || list[1].UserID != "celina" {
		t.Fatalf("lista po urwanym wpisie: %+v, %v", list, err)
	}

	restored := open(filepath.Join(dir, "venicevote-2026-12-10.db"))
	if n := count(restored); n != 2 {
		t.Fatalf("kopia ma %d osób", n)
	}
	if err := restored.ReplayErasures(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n := count(restored); n != 1 {
		t.Fatalf("po ponownym usunięciu zostało %d osób", n)
	}

	if err := live.Backup(t.Context(), dir, 14, now.AddDate(0, 0, 16)); err != nil {
		t.Fatal(err)
	}
	if left, err := live.readErasures(); err != nil || len(left) != 0 {
		t.Fatalf("stare wpisy zostały na liście: %v, %v", left, err)
	}
}

func TestBackupRestoresAndExpires(t *testing.T) {
	s, err := Open(t.Context(), filepath.Join(t.TempDir(), "live.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.DB.Exec("CREATE TABLE probe (n INTEGER); INSERT INTO probe VALUES (42)"); err != nil {
		t.Fatal(err)
	}

	dir := filepath.Join(t.TempDir(), "kopie")
	day := func(n int) time.Time { return time.Date(2026, 12, 1+n, 12, 0, 0, 0, time.UTC) }
	for n := range 20 {
		for range 2 { // druga próba tego samego dnia nic nie zmienia
			if err := s.Backup(t.Context(), dir, 14, day(n)); err != nil {
				t.Fatal(err)
			}
		}
	}
	files, _ := os.ReadDir(dir)
	if len(files) != 14 || files[0].Name() != "venicevote-2026-12-07.db" {
		t.Fatalf("zostało %d plików, pierwszy %v", len(files), files[0])
	}

	restored, err := Open(t.Context(), filepath.Join(dir, "venicevote-2026-12-20.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	var n int
	if err := restored.DB.QueryRow("SELECT n FROM probe").Scan(&n); err != nil || n != 42 {
		t.Fatalf("po odtworzeniu n = %d, %v", n, err)
	}
	var check string
	if err := restored.DB.QueryRow("PRAGMA integrity_check").Scan(&check); err != nil || check != "ok" {
		t.Fatalf("integrity_check = %q, %v", check, err)
	}
}
