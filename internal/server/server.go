// Package server składa wszystkie części aplikacji w jeden http.Handler.
package server

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/Sekanko/VeniceVote/internal/announce"
	"github.com/Sekanko/VeniceVote/internal/apperr"
	"github.com/Sekanko/VeniceVote/internal/auth"
	"github.com/Sekanko/VeniceVote/internal/config"
	"github.com/Sekanko/VeniceVote/internal/limit"
	"github.com/Sekanko/VeniceVote/internal/polls"
	"github.com/Sekanko/VeniceVote/internal/room"
	"github.com/Sekanko/VeniceVote/internal/store"
)

// tuneHub skraca w testach czasy oczekiwania w pokoju.
var tuneHub = func(*room.Hub) {}

// tuneAnnounce skraca w testach czekanie na wysłanie wyniku.
var tuneAnnounce = func(*announce.Service) {}

// New buduje aplikację. Zadania w tle kończą się razem z ctx.
func New(ctx context.Context, cfg config.Config, st *store.Store) (http.Handler, error) {
	authService, err := auth.New(cfg, st)
	if err != nil {
		return nil, err
	}

	pollService := polls.New(st)
	hub := room.New(ctx, st, pollService)
	tuneHub(hub)
	pollService.Room = hub
	announcer := announce.New(cfg, st, pollService)
	tuneAnnounce(announcer)
	pollService.Discord = announcer
	authService.OnErased = func(pollIDs []string) {
		for _, id := range pollIDs {
			hub.Changed(id)
		}
	}

	mux := http.NewServeMux()
	authService.Routes(mux)
	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})

	private := http.NewServeMux()
	(&rest{st: st, polls: pollService, announce: announcer, searches: limit.New(5, 15)}).register(private)
	private.HandleFunc("GET /api/polls/{id}/room", hub.Handler(authService, cfg.PublicURL))
	announcer.Routes(private)
	mux.Handle("/api/", authService.Require(limitWrites(http.MaxBytesHandler(private, 256<<10))))

	go cleanUp(ctx, st)
	go announcer.Run(ctx)
	return headers(sameOrigin(mux)), nil
}

// limitWrites ogranicza tempo zmian jednej osoby; odczyty i WebSockety (GET) przepuszcza.
func limitWrites(next http.Handler) http.Handler {
	writes := limit.New(5, 60)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead && !writes.Allow(auth.FromContext(r.Context()).User.ID) {
			apperr.Write(w, apperr.TooMany)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// sameOrigin odrzuca mutacje z innych stron, także z sąsiednich subdomen, przed którymi SameSite nie chroni.
func sameOrigin(next http.Handler) http.Handler {
	protection := http.NewCrossOriginProtection()
	protection.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apperr.Write(w, &apperr.Error{Status: http.StatusForbidden, Code: "cross_origin", Message: "Żądanie z innej strony."})
	}))
	return protection.Handler(next)
}

func headers(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		next.ServeHTTP(w, r)
	})
}

func cleanUp(ctx context.Context, st *store.Store) {
	for {
		now := time.Now()
		if err := st.DeleteExpiredSessions(ctx, now.UnixMilli()); err != nil && ctx.Err() == nil {
			slog.Error("sprzątanie sesji", "err", err)
		}
		// SekankoAuth ponawia powiadomienia przez 7 dni.
		if err := st.DeleteOldEvents(ctx, now.AddDate(0, 0, -30).UnixMilli()); err != nil && ctx.Err() == nil {
			slog.Error("sprzątanie zdarzeń", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Hour):
		}
	}
}
