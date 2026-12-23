package store

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"time"
)

// erasure to wpis na liście usuniętych kont. Lista leży poza bazą, obok kopii zapasowych: odtworzenie
// kopii przywróciłoby konta usunięte po jej wykonaniu, a SekankoAuth nie powtórzy przyjętego powiadomienia.
type erasure struct {
	UserID string    `json:"userId"`
	JTI    string    `json:"jti"`
	At     time.Time `json:"at"`
}

func (s *Store) logErasure(e erasure) error {
	if s.ErasedLog == "" {
		return nil
	}
	s.erasedMu.Lock()
	defer s.erasedMu.Unlock()
	line, err := json.Marshal(e)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(s.ErasedLog, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = file.Write(append(line, '\n'))
	return errors.Join(err, file.Sync(), file.Close())
}

// ReplayErasures usuwa ponownie konta z listy. Przy zwykłym starcie nic nie zmienia, bo baza pamięta jti.
func (s *Store) ReplayErasures(ctx context.Context) error {
	erasures, err := s.readErasures()
	if err != nil {
		return err
	}
	for _, e := range erasures {
		if _, err := s.erase(ctx, e.UserID, e.JTI, e.At); err != nil {
			return err
		}
	}
	return nil
}

// pruneErasures wykreśla wpisy starsze od najstarszej kopii.
func (s *Store) pruneErasures(oldest time.Time) error {
	if s.ErasedLog == "" {
		return nil
	}
	s.erasedMu.Lock()
	defer s.erasedMu.Unlock()
	erasures, err := s.readErasures()
	if err != nil {
		return err
	}
	var kept bytes.Buffer
	dropped := false
	for _, e := range erasures {
		if e.At.Before(oldest) {
			dropped = true
			continue
		}
		if err := json.NewEncoder(&kept).Encode(e); err != nil {
			return err
		}
	}
	if !dropped {
		return nil
	}
	tmp := s.ErasedLog + ".tmp"
	if err := os.WriteFile(tmp, kept.Bytes(), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.ErasedLog)
}

func (s *Store) readErasures() ([]erasure, error) {
	if s.ErasedLog == "" {
		return nil, nil
	}
	raw, err := os.ReadFile(s.ErasedLog)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var erasures []erasure
	lines := bufio.NewScanner(bytes.NewReader(raw))
	for lines.Scan() {
		var e erasure
		if err := json.Unmarshal(lines.Bytes(), &e); err != nil {
			return nil, fmt.Errorf("lista usuniętych kont %s: %w", s.ErasedLog, err)
		}
		erasures = append(erasures, e)
	}
	return erasures, lines.Err()
}
