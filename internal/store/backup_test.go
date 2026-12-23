package store

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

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
