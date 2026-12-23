package store

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"time"
)

const (
	backupPrefix = "venicevote-"
	backupSuffix = ".db"
)

// KeepBackups robi jedną kopię dziennie, dopóki ctx żyje. Pierwszą od razu, jeśli dzisiejszej brakuje.
func (s *Store) KeepBackups(ctx context.Context, dir string, days int) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		if err := s.Backup(ctx, dir, days, time.Now()); err != nil && ctx.Err() == nil {
			slog.Error("kopia zapasowa nie powstała", "err", err)
		}
		s.truncateWAL(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Backup zapisuje spójną kopię bazy z dnia now, jeśli jej nie ma, i kasuje kopie starsze niż days dni.
// Stare kopie znikają także wtedy, gdy nowa się nie uda: ten termin obiecuje polityka prywatności.
func (s *Store) Backup(ctx context.Context, dir string, days int, now time.Time) error {
	oldest := now.AddDate(0, 0, -days)
	return errors.Join(s.writeBackup(ctx, dir, now), pruneBackups(dir, oldest), s.pruneErasures(oldest.AddDate(0, 0, -1)))
}

func (s *Store) writeBackup(ctx context.Context, dir string, now time.Time) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	target := filepath.Join(dir, backupPrefix+now.Format(time.DateOnly)+backupSuffix)
	if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
		return err // jest już dzisiejsza kopia albo nie da się tego sprawdzić
	}
	// Pod docelową nazwą pojawia się dopiero gotowy plik, więc przerwana kopia nie udaje dobrej.
	tmp := filepath.Join(dir, "niedokończona.tmp")
	if err := os.Remove(tmp); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if _, err := s.DB.ExecContext(ctx, "VACUUM INTO ?", tmp); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, target); err != nil {
		return err
	}
	slog.Info("zapisano kopię zapasową", "plik", target)
	return nil
}

func pruneBackups(dir string, oldest time.Time) error {
	files, err := filepath.Glob(filepath.Join(dir, backupPrefix+"*"+backupSuffix))
	if err != nil {
		return err
	}
	limit := backupPrefix + oldest.Format(time.DateOnly) + backupSuffix
	for _, file := range files {
		if filepath.Base(file) <= limit { // data w nazwie, więc kolejność nazw to kolejność dni
			err = errors.Join(err, os.Remove(file))
		}
	}
	return err
}
