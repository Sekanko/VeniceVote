package store

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/Sekanko/VeniceVote/internal/store/db"
)

const ghostName = "Dawny gracz"

// EraseUser usuwa wszystkie dane konta i zwraca id ankiet, które się przez to zmieniły.
//
// Ankiety, szablony i wiadomości tej osoby znikają. W cudzych zakończonych ankietach zostaje anonimowy
// „Dawny gracz” (osobny w każdej ankiecie), żeby historia właściciela dalej zgadzała się z kołem i frekwencją.
// Powtórzone powiadomienie (to samo jti) nic nie robi.
func (s *Store) EraseUser(ctx context.Context, userID, jti string, now time.Time) ([]string, error) {
	// Najpierw lista: jeśli zapis się nie uda, SekankoAuth ponowi powiadomienie, a dwa wpisy nie szkodzą.
	if err := s.logErasure(erasure{UserID: userID, JTI: jti, At: now}); err != nil {
		return nil, err
	}
	return s.erase(ctx, userID, jti, now)
}

func (s *Store) erase(ctx context.Context, userID, jti string, now time.Time) ([]string, error) {
	var changed []string
	err := s.Tx(ctx, func(q *db.Queries) error {
		fresh, err := q.MarkEventProcessed(ctx, db.MarkEventProcessedParams{Jti: jti, ProcessedAt: now.UnixMilli()})
		if err != nil || fresh == 0 {
			return err
		}
		if changed, err = q.ListOwnedPollIds(ctx, userID); err != nil {
			return err
		}
		declines, err := q.ListFinishedDeclines(ctx, userID)
		if err != nil {
			return err
		}
		for _, pollID := range declines {
			changed = append(changed, pollID)
			ghost, err := newGhost(ctx, q)
			if err != nil {
				return err
			}
			if err := q.InsertDecline(ctx, db.InsertDeclineParams{PollID: pollID, UserID: ghost}); err != nil {
				return err
			}
		}
		participations, err := q.ListParticipations(ctx, userID)
		if err != nil {
			return err
		}
		for _, p := range participations {
			changed = append(changed, p.ID)
			if p.Status != "finished" {
				continue // zniknie razem z kontem
			}
			ghost, err := newGhost(ctx, q)
			if err != nil {
				return err
			}
			if err := q.ReassignParticipant(ctx, db.ReassignParticipantParams{NewID: ghost, PollID: p.ID, OldID: userID}); err != nil {
				return err
			}
		}
		if err := forgetInTemplates(ctx, q, userID); err != nil {
			return err
		}
		return q.DeleteUser(ctx, userID)
	})
	if err != nil {
		return nil, err
	}
	s.truncateWAL(ctx)
	return changed, nil
}

func newGhost(ctx context.Context, q *db.Queries) (string, error) {
	id := uuid.NewString()
	return id, q.InsertGhost(ctx, db.InsertGhostParams{ID: id, DisplayName: ghostName})
}

// truncateWAL: secure_delete zeruje dane w bazie, ale stare strony zostają w pliku WAL do jego skrócenia.
// Trwający odczyt może na to nie pozwolić, dlatego KeepBackups ponawia próbę co godzinę.
func (s *Store) truncateWAL(ctx context.Context) {
	var busy, pages, moved int
	err := s.DB.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &pages, &moved)
	if err != nil || busy != 0 {
		slog.Warn("nie udało się skrócić WAL, ponowię w ciągu godziny", "err", err)
	}
}

// forgetInTemplates wykreśla osobę z cudzych szablonów.
func forgetInTemplates(ctx context.Context, q *db.Queries, userID string) error {
	templates, err := q.ListTemplatesMentioning(ctx, userID)
	if err != nil {
		return err
	}
	for _, t := range templates {
		var config map[string]json.RawMessage
		if err := json.Unmarshal([]byte(t.Config), &config); err != nil {
			return err
		}
		var people []json.RawMessage
		if err := json.Unmarshal(config["participants"], &people); err != nil {
			return err
		}
		kept := []json.RawMessage{}
		for _, person := range people {
			var p struct {
				UserID string `json:"userId"`
			}
			if err := json.Unmarshal(person, &p); err != nil {
				return err
			}
			if p.UserID != userID {
				kept = append(kept, person)
			}
		}
		if config["participants"], err = json.Marshal(kept); err != nil {
			return err
		}
		updated, err := json.Marshal(config)
		if err != nil {
			return err
		}
		if err := q.SetTemplateConfig(ctx, db.SetTemplateConfigParams{Config: string(updated), ID: t.ID}); err != nil {
			return err
		}
	}
	return nil
}
