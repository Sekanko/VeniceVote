// Package server składa wszystkie części aplikacji w jeden http.Handler.
package server

import (
	"context"
	"net/http"

	"github.com/Sekanko/VeniceVote/internal/config"
	"github.com/Sekanko/VeniceVote/internal/store"
)

// New buduje aplikację. Zadania w tle kończą się razem z ctx.
func New(ctx context.Context, cfg config.Config, st *store.Store) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	return mux
}
