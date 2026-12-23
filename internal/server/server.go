// Package server składa wszystkie części aplikacji w jeden http.Handler.
package server

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"time"

	"github.com/Sekanko/VeniceVote/internal/api"
	"github.com/Sekanko/VeniceVote/internal/apperr"
	"github.com/Sekanko/VeniceVote/internal/auth"
	"github.com/Sekanko/VeniceVote/internal/config"
	"github.com/Sekanko/VeniceVote/internal/store"
)

// New buduje aplikację. Zadania w tle kończą się razem z ctx.
func New(ctx context.Context, cfg config.Config, st *store.Store) (http.Handler, error) {
	authService, err := auth.New(cfg, st)
	if err != nil {
		return nil, err
	}

	mux := http.NewServeMux()
	authService.Routes(mux)
	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(api.Health{Status: "ok"})
	})
	mux.Handle("GET /api/me", authService.Require(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user := auth.FromContext(r.Context()).User
		_ = json.NewEncoder(w).Encode(api.User{Id: user.ID, Name: user.DisplayName})
	})))

	go cleanUp(ctx, st)
	return headers(sameOrigin(mux)), nil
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
