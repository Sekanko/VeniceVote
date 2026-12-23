package room

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/coder/websocket"

	"github.com/Sekanko/VeniceVote/internal/api"
	"github.com/Sekanko/VeniceVote/internal/apperr"
	"github.com/Sekanko/VeniceVote/internal/auth"
)

const (
	maxListeners        = 1000
	maxListenersPerUser = 10
	// noticePause: najczęściej tyle jedna karta dostaje sygnał. Kto zmienia ankietę raz za razem, nie zmusi
	// wszystkich zaproszonych do ciągłego pobierania list.
	noticePause = time.Second
)

// listener to karta czekająca na zmiany w listach ankiet. W kanale mieści się jeden sygnał, bo kolejne nic nie wnoszą.
type listener chan struct{}

func (l listener) wake() {
	select {
	case l <- struct{}{}:
	default:
	}
}

// Notify mówi otwartym kartom tych osób, że ich listy ankiet się zmieniły, np. przyszło zaproszenie.
func (h *Hub) Notify(userIDs ...string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, id := range userIDs {
		for l := range h.listeners[id] {
			l.wake()
		}
	}
}

func (h *Hub) listen(userID string) (listener, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	mine := h.listeners[userID]
	if len(mine) >= maxListenersPerUser || h.listening >= maxListeners {
		return nil, apperr.TooMany
	}
	if mine == nil {
		mine = map[listener]struct{}{}
		h.listeners[userID] = mine
	}
	l := make(listener, 1)
	mine[l] = struct{}{}
	h.listening++
	return l, nil
}

func (h *Hub) unlisten(userID string, l listener) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.listening--
	delete(h.listeners[userID], l)
	if len(h.listeners[userID]) == 0 {
		delete(h.listeners, userID)
	}
}

// Live obsługuje GET /api/live. Wymaga sesji w kontekście (auth.Require).
func (h *Hub) Live(authService *auth.Service, publicURL string) http.HandlerFunc {
	origins := originsOf(publicURL)
	return func(w http.ResponseWriter, r *http.Request) {
		session := auth.FromContext(r.Context())
		l, err := h.listen(session.User.ID)
		if err != nil {
			apperr.Write(w, err)
			return
		}
		defer h.unlisten(session.User.ID, l)
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: origins})
		if err != nil {
			return
		}
		defer ws.CloseNow()
		ctx := ws.CloseRead(r.Context()) // klient tylko słucha
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		defer context.AfterFunc(h.ctx, cancel)()

		ping, recheck := time.NewTicker(pingEvery), time.NewTicker(h.RecheckEvery)
		defer ping.Stop()
		defer recheck.Stop()
		l.wake() // coś mogło się zmienić, zanim karta zaczęła słuchać
		for {
			select {
			case <-ctx.Done():
				ws.Close(websocket.StatusGoingAway, "")
				return
			case <-l:
				raw, err := encode(api.LiveNotice{Type: api.Polls})
				if err == nil {
					err = timed(ctx, func(ctx context.Context) error { return ws.Write(ctx, websocket.MessageText, raw) })
				}
				if err != nil {
					return
				}
				select {
				case <-ctx.Done():
				case <-time.After(noticePause):
				}
			case <-ping.C:
				if timed(ctx, ws.Ping) != nil {
					return
				}
			case <-recheck.C:
				if errors.Is(authService.Recheck(ctx, session), apperr.Unauthenticated) {
					ws.Close(closeSessionEnded, "Sesja wygasła.")
					return
				}
			}
		}
	}
}
