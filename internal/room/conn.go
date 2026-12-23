package room

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/Sekanko/VeniceVote/internal/api"
	"github.com/Sekanko/VeniceVote/internal/apperr"
	"github.com/Sekanko/VeniceVote/internal/auth"
	"github.com/Sekanko/VeniceVote/internal/polls"
)

const (
	closeSessionEnded websocket.StatusCode = 4401
	closeNoAccess     websocket.StatusCode = 4403

	writeTimeout = 10 * time.Second
	pingEvery    = 25 * time.Second
	maxMessage   = 4 << 10
	outbox       = 64

	// maxPending: tyle bajtów może czekać na jedną kartę. Stan pokoju z pełnym czatem ma do ok. 0,7 MB.
	maxPending = 1 << 20
	// maxAllPending: gdy tyle czeka na wszystkich, rozłączamy tych, którzy mają zaległości. Kontener ma 128 MB.
	maxAllPending = 10 << 20
	// hardAllPending: powyżej tego nikt nie dostaje nowych danych, nawet stanu pokoju po wejściu. Tyle uzbiera
	// tylko atak z wielu kont; przeglądarki łączą się wtedy ponownie same.
	hardAllPending = 2 * maxAllPending
)

// conn to jedna karta przeglądarki.
type conn struct {
	ws     *websocket.Conn
	user   api.User
	out    chan []byte
	cancel context.CancelFunc
	reason chan websocket.CloseError

	pending atomic.Int64  // bajty czekające na tę kartę
	all     *atomic.Int64 // bajty czekające na wszystkie karty
}

func originsOf(publicURL string) []string {
	u, err := url.Parse(publicURL)
	if err != nil {
		return nil
	}
	return []string{u.Host}
}

// Handler obsługuje GET /api/polls/{id}/room. Wymaga sesji w kontekście (auth.Require).
func (h *Hub) Handler(authService *auth.Service, publicURL string) http.HandlerFunc {
	origins := originsOf(publicURL)
	return func(w http.ResponseWriter, r *http.Request) {
		session := auth.FromContext(r.Context())
		pollID := r.PathValue("id")
		poll, err := h.polls.Get(r.Context(), session.User.ID, pollID)
		if err == nil && polls.MustVoteFirst(poll, session.User.ID) {
			err = &apperr.Error{Status: http.StatusForbidden, Code: "vote_first", Message: "Najpierw oddaj głos."}
		}
		if err != nil {
			apperr.Write(w, err)
			return
		}
		full := h.admit(session.User.ID)
		if full == nil {
			defer h.dismiss(session.User.ID)
		} else if !errors.Is(full, errTooManyTabs) {
			apperr.Write(w, full)
			return
		}
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: origins})
		if err != nil {
			return // Accept już odpowiedział, np. 403 dla obcego Origin
		}
		defer ws.CloseNow()
		if full != nil {
			// Przeglądarka nie pokazuje stronie odpowiedzi 429, więc powód trafia do niej w ramce zamknięcia.
			ws.Close(closeNoAccess, errTooManyTabs.Message)
			return
		}
		ws.SetReadLimit(maxMessage)

		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		defer context.AfterFunc(h.ctx, cancel)()

		c := &conn{
			ws: ws, user: polls.User(session.User), out: make(chan []byte, outbox), cancel: cancel,
			reason: make(chan websocket.CloseError, 1), all: &h.pending,
		}
		room := h.enter(pollID, true)
		err = room.join(c)
		room.leave()
		if err != nil {
			ws.Close(closeNoAccess, apperr.From(err).Message)
			return
		}
		written := make(chan struct{})
		defer func() {
			room.mu.Lock()
			room.part(c)
			room.leave()
			// Pamięć zwalnia się dopiero, gdy piszący skończy. Do tego czasu karta liczy się do limitów.
			cancel()
			ws.CloseNow()
			<-written
			c.sent(c.pending.Load())
		}()

		go func() {
			defer close(written)
			c.write(ctx)
		}()
		go c.recheck(ctx, h.RecheckEvery, func() error { return authService.Recheck(ctx, session) })
		c.read(ctx, room)
	}
}

func (c *conn) read(ctx context.Context, r *room) {
	for {
		_, raw, err := c.ws.Read(ctx)
		if err != nil {
			return
		}
		var message struct {
			Type       string  `json:"type"`
			Ready      bool    `json:"ready"`
			Body       string  `json:"body"`
			ClientTime float64 `json:"clientTime"`
		}
		if err := json.Unmarshal(raw, &message); err != nil {
			c.ws.Close(websocket.StatusInvalidFramePayloadData, "Nieprawidłowa wiadomość.")
			return
		}
		if message.Type == "ping" { // bez blokady pokoju: od czasu odpowiedzi zależy dokładność zegara
			c.send(api.ServerPong{Type: api.Pong, ClientTime: message.ClientTime, ServerTime: time.Now().UnixMilli()})
			continue
		}
		r.mu.Lock()
		switch message.Type {
		case "ready":
			err = r.setReady(c.user.Id, message.Ready)
		case "chat":
			err = r.say(c.user, message.Body)
		default:
			err = apperr.Invalid("Nieznany rodzaj wiadomości.")
		}
		r.mu.Unlock() // c nadal siedzi w pokoju, więc nie może on być pusty
		if err != nil {
			e := apperr.From(err)
			c.send(api.ServerError{Type: api.ServerErrorTypeError, Code: e.Code, Message: e.Message})
		}
	}
}

// recheck działa osobno, bo pytanie do SekankoAuth może trwać, a wiadomości nie mogą na nie czekać.
func (c *conn) recheck(ctx context.Context, every time.Duration, valid func() error) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if errors.Is(valid(), apperr.Unauthenticated) {
				c.kick(closeSessionEnded, "Sesja wygasła.")
				return
			}
		}
	}
}

func (c *conn) write(ctx context.Context) {
	defer c.cancel()
	ping := time.NewTicker(pingEvery)
	defer ping.Stop()
	for {
		var err error
		select {
		case <-ctx.Done():
			c.ws.Close(websocket.StatusGoingAway, "")
			return
		case reason := <-c.reason:
			c.ws.Close(reason.Code, reason.Reason)
			return
		case raw := <-c.out:
			err = timed(ctx, func(ctx context.Context) error { return c.ws.Write(ctx, websocket.MessageText, raw) })
			c.sent(int64(len(raw)))
		case <-ping.C:
			err = timed(ctx, c.ws.Ping)
		}
		if err != nil {
			return
		}
	}
}

func timed(ctx context.Context, fn func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(ctx, writeTimeout)
	defer cancel()
	return fn(ctx)
}

func (c *conn) send(message any) {
	raw, err := encode(message)
	if err != nil {
		slog.Error("pokój: zapis wiadomości", "err", err)
		return
	}
	c.enqueue(raw)
}

// encode nie zamienia <, > i & na sześcioznakowe kody: wiadomości nigdy nie trafiają do HTML.
func encode(message any) ([]byte, error) {
	var raw bytes.Buffer
	encoder := json.NewEncoder(&raw)
	encoder.SetEscapeHTML(false)
	err := encoder.Encode(message)
	return raw.Bytes(), err
}

// enqueue nigdy nie czeka: kto nie nadąża, zostaje rozłączony i połączy się od nowa ze świeżym stanem.
func (c *conn) enqueue(raw []byte) {
	size := int64(len(raw))
	mine, all := c.pending.Add(size), c.all.Add(size)
	// Pierwszej czekającej wiadomości nie zatrzymują cudze zaległości, dopóki nie zagrożą całej aplikacji.
	behind := mine > size
	if all > hardAllPending || behind && (mine > maxPending || all > maxAllPending) {
		c.sent(size)
		c.cancel()
		return
	}
	select {
	case c.out <- raw:
	default:
		c.sent(size)
		c.cancel()
	}
}

func (c *conn) sent(size int64) {
	c.pending.Add(-size)
	c.all.Add(-size)
}

// kick zamyka połączenie z kodem, po którym klient nie próbuje wracać.
func (c *conn) kick(code websocket.StatusCode, reason string) {
	select {
	case c.reason <- websocket.CloseError{Code: code, Reason: reason}:
	default:
	}
}
