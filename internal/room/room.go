// Package room to pokoje na żywo: obecność, gotowość, czat i start koła.
//
// Stan trwały (głosy, czat, wynik) jest w bazie. W pamięci żyje tylko to, kto siedzi w pokoju i kto jest
// gotowy, więc restart serwera kosztuje najwyżej ponowne kliknięcie „Gotowy”.
package room

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/Sekanko/VeniceVote/internal/api"
	"github.com/Sekanko/VeniceVote/internal/apperr"
	"github.com/Sekanko/VeniceVote/internal/limit"
	"github.com/Sekanko/VeniceVote/internal/polls"
	"github.com/Sekanko/VeniceVote/internal/store"
	"github.com/Sekanko/VeniceVote/internal/store/db"
)

const (
	maxChat   = 500
	dbTimeout = 10 * time.Second

	maxSockets        = 1000
	maxSocketsPerUser = 10
)

type Hub struct {
	ctx   context.Context
	st    *store.Store
	polls *polls.Service
	chat  *limit.PerUser
	ready *limit.PerUser

	// ReturnGrace: tyle rozłączony gracz ma na powrót, zanim przestanie się liczyć. Bez tego odświeżenie
	// strony przez jedyną niegotową osobę uruchomiłoby koło.
	ReturnGrace time.Duration
	// ArrivalGrace: tyle czekamy na osobę, która właśnie zagłosowała i przechodzi do pokoju.
	ArrivalGrace time.Duration
	// RecheckEvery: co tyle sprawdzamy, czy sesja otwartego połączenia nadal obowiązuje.
	RecheckEvery time.Duration

	mu    sync.Mutex
	rooms map[string]*room
	// sockets liczy otwarte połączenia: łącznie i na osobę.
	sockets map[string]int
	total   int
	// listeners to karty czekające na zmiany w listach ankiet, według osób.
	listeners map[string]map[listener]struct{}
	listening int

	pending atomic.Int64 // bajty czekające na wysłanie do wszystkich kart
}

func New(ctx context.Context, st *store.Store, service *polls.Service) *Hub {
	return &Hub{
		ctx: ctx, st: st, polls: service, chat: limit.New(1, 5), ready: limit.New(2, 10),
		rooms: map[string]*room{}, sockets: map[string]int{}, listeners: map[string]map[listener]struct{}{},
		ReturnGrace: 5 * time.Second, ArrivalGrace: 10 * time.Second, RecheckEvery: time.Minute,
	}
}

var errTooManyTabs = &apperr.Error{Status: 429, Code: "too_many_tabs", Message: "Masz otwartych zbyt wiele kart z pokojami. Zamknij którąś i odśwież stronę."}

// admit rezerwuje połączenie. Po udanej rezerwacji trzeba wywołać dismiss.
func (h *Hub) admit(userID string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.sockets[userID] >= maxSocketsPerUser {
		return errTooManyTabs
	}
	if h.total >= maxSockets {
		return apperr.TooMany
	}
	h.total++
	h.sockets[userID]++
	return nil
}

func (h *Hub) dismiss(userID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.total--
	if h.sockets[userID]--; h.sockets[userID] == 0 {
		delete(h.sockets, userID)
	}
}

type room struct {
	hub *Hub
	id  string

	// mu szereguje wszystkie zdarzenia pokoju, razem z zapisem do bazy.
	mu    sync.Mutex
	gone  bool // usunięty z huba; trzeba wziąć nowy
	seats []*seat
	conns map[*conn]struct{}
}

// seat to miejsce osoby, wspólne dla wszystkich jej kart.
type seat struct {
	user  api.User
	conns int
	ready bool
	wait  *time.Timer // odlicza do zwolnienia miejsca, gdy conns == 0
}

// enter zwraca zablokowany pokój. Bez create zwraca nil, gdy nikogo w nim nie ma.
func (h *Hub) enter(id string, create bool) *room {
	for {
		h.mu.Lock()
		r := h.rooms[id]
		if r == nil && create {
			r = &room{hub: h, id: id, conns: map[*conn]struct{}{}}
			h.rooms[id] = r
		}
		h.mu.Unlock()
		if r == nil {
			return nil
		}
		r.mu.Lock()
		if !r.gone {
			return r
		}
		r.mu.Unlock()
	}
}

// leave odblokowuje pokój, a pusty usuwa.
func (r *room) leave() {
	if len(r.seats) == 0 && len(r.conns) == 0 {
		r.gone = true
		r.hub.mu.Lock()
		delete(r.hub.rooms, r.id)
		r.hub.mu.Unlock()
	}
	r.mu.Unlock()
}

func (r *room) seat(userID string) *seat {
	if i := slices.IndexFunc(r.seats, func(s *seat) bool { return s.user.Id == userID }); i >= 0 {
		return r.seats[i]
	}
	return nil
}

// Expect trzyma miejsce dla osoby, która właśnie głosuje.
func (h *Hub) Expect(pollID string, user api.User) {
	r := h.enter(pollID, false)
	if r == nil {
		return // nikt nie czeka, więc koło nie ruszy bez niej
	}
	defer r.leave()
	if r.seat(user.Id) == nil {
		s := &seat{user: user}
		r.seats = append(r.seats, s)
		r.vacateAfter(s, h.ArrivalGrace)
		r.sendPresence()
	}
}

// Changed rozsyła nowy stan ankiety i sprawdza, czy koło może ruszyć.
func (h *Hub) Changed(pollID string) {
	r := h.enter(pollID, false)
	if r == nil {
		return
	}
	defer r.leave()
	ctx, cancel := context.WithTimeout(h.ctx, dbTimeout)
	defer cancel()
	poll, err := h.polls.Load(ctx, pollID)
	if errors.Is(err, apperr.NotFound) {
		for c := range r.conns {
			c.kick(closeNoAccess, "Ta ankieta już nie istnieje.")
		}
		return
	}
	if err != nil {
		slog.Error("pokój: odczyt ankiety", "err", err)
		return
	}
	r.sendPoll(poll)
	r.trySpin()
}

func (r *room) join(c *conn) error {
	ctx, cancel := context.WithTimeout(r.hub.ctx, dbTimeout)
	defer cancel()
	poll, err := r.hub.polls.Get(ctx, c.user.Id, r.id)
	if err != nil {
		return err
	}
	messages, err := r.messages(ctx)
	if err != nil {
		return err
	}

	s := r.seat(c.user.Id)
	if s == nil {
		s = &seat{}
		r.seats = append(r.seats, s)
	}
	if s.wait != nil {
		s.wait.Stop()
		s.wait = nil
	}
	s.user = c.user
	s.conns++
	r.conns[c] = struct{}{}

	c.send(api.ServerSnapshot{Type: api.Snapshot, Poll: polls.View(poll, c.user.Id), Seats: r.presence(), Messages: messages})
	r.sendPresence()
	// Gotowa osoba mogła wrócić po odświeżeniu, w trakcie którego spełniły się pozostałe warunki.
	r.trySpin()
	return nil
}

func (r *room) messages(ctx context.Context) ([]api.ChatMessage, error) {
	rows, err := r.hub.st.ListMessages(ctx, r.id)
	messages := make([]api.ChatMessage, 0, len(rows))
	for _, row := range slices.Backward(rows) {
		messages = append(messages, api.ChatMessage{
			Id: row.Message.ID, Author: polls.User(row.User), Body: row.Message.Body, CreatedAt: row.Message.CreatedAt,
		})
	}
	return messages, err
}

// Reload wysyła wszystkim cały stan pokoju od nowa, np. gdy z czatu zniknęła wiadomość.
func (h *Hub) Reload(pollID string) {
	r := h.enter(pollID, false)
	if r == nil {
		return
	}
	defer r.leave()
	ctx, cancel := context.WithTimeout(h.ctx, dbTimeout)
	defer cancel()
	poll, err := h.polls.Load(ctx, pollID)
	if err != nil {
		slog.Error("pokój: odczyt ankiety", "err", err)
		return
	}
	messages, err := r.messages(ctx)
	if err != nil {
		slog.Error("pokój: odczyt czatu", "err", err)
		return
	}
	for c := range r.conns {
		c.send(api.ServerSnapshot{Type: api.Snapshot, Poll: polls.View(poll, c.user.Id), Seats: r.presence(), Messages: messages})
	}
}

func (r *room) part(c *conn) {
	if _, ok := r.conns[c]; !ok {
		return
	}
	delete(r.conns, c)
	s := r.seat(c.user.Id)
	if s.conns--; s.conns == 0 {
		r.vacateAfter(s, r.hub.ReturnGrace)
	}
}

func (r *room) vacateAfter(s *seat, grace time.Duration) {
	var timer *time.Timer
	timer = time.AfterFunc(grace, func() {
		r.mu.Lock()
		defer r.leave()
		if s.wait != timer { // wrócił w ostatniej chwili
			return
		}
		r.seats = slices.DeleteFunc(r.seats, func(other *seat) bool { return other == s })
		r.sendPresence()
		r.trySpin()
	})
	s.wait = timer
}

func (r *room) setReady(userID string, ready bool) error {
	s := r.seat(userID)
	if s == nil || s.ready == ready {
		return nil
	}
	if !r.hub.ready.Allow(userID) {
		return &apperr.Error{Status: 429, Code: "too_many_requests", Message: "Za szybko zmieniasz gotowość. Odczekaj chwilę."}
	}
	s.ready = ready
	r.sendPresence()
	if ready {
		r.trySpin()
	}
	return nil
}

// trySpin uruchamia koło, gdy ankieta jest gotowa i gotowi są wszyscy obecni gracze.
func (r *room) trySpin() {
	if r.hub.ctx.Err() != nil || !slices.ContainsFunc(r.seats, func(s *seat) bool { return s.ready }) {
		return
	}
	ctx, cancel := context.WithTimeout(r.hub.ctx, dbTimeout)
	defer cancel()
	poll, spun, err := r.hub.polls.SpinIf(ctx, r.id, r.playersReady)
	if err != nil {
		if !errors.Is(err, apperr.NotFound) {
			slog.Error("pokój: start koła", "err", err)
		}
		return
	}
	if spun {
		r.sendPoll(poll)
	}
}

// playersReady: gracz to obecna osoba, która oddała głos. Widzowie nikogo nie blokują.
func (r *room) playersReady(poll api.Poll) bool {
	anyone := false
	for _, p := range poll.Participants {
		s := r.seat(p.User.Id)
		if !p.HasVoted || s == nil {
			continue
		}
		if !s.ready {
			return false
		}
		anyone = anyone || s.conns > 0
	}
	return anyone
}

func (r *room) say(user api.User, body string) error {
	body = strings.TrimSpace(body)
	if n := utf8.RuneCountInString(body); n == 0 || n > maxChat {
		return apperr.Invalid("Wiadomość może mieć od 1 do 500 znaków.")
	}
	if !r.hub.chat.Allow(user.Id) {
		return &apperr.Error{Status: 429, Code: "too_many_requests", Message: "Piszesz za szybko. Odczekaj chwilę."}
	}
	message := api.ChatMessage{Id: uuid.Must(uuid.NewV7()).String(), Author: user, Body: body, CreatedAt: time.Now().UnixMilli()}
	ctx, cancel := context.WithTimeout(r.hub.ctx, dbTimeout)
	defer cancel()
	err := r.hub.st.Tx(ctx, func(q *db.Queries) error {
		err := q.InsertMessage(ctx, db.InsertMessageParams{
			ID: message.Id, PollID: r.id, UserID: user.Id, Body: body, CreatedAt: message.CreatedAt,
		})
		if err != nil {
			return err
		}
		return q.TrimMessages(ctx, r.id) // pokój pokazuje 300 ostatnich, starszych nie trzymamy
	})
	if err != nil {
		return err
	}
	r.broadcast(api.ServerChat{Type: api.ServerChatTypeChat, Message: message})
	return nil
}

func (r *room) presence() []api.Seat {
	seats := make([]api.Seat, len(r.seats))
	for i, s := range r.seats {
		seats[i] = api.Seat{User: s.user, Ready: s.ready}
	}
	return seats
}

func (r *room) sendPresence() {
	r.broadcast(api.ServerPresence{Type: api.Presence, Seats: r.presence()})
}

func (r *room) sendPoll(poll api.Poll) {
	for c := range r.conns {
		c.send(api.ServerPoll{Type: api.ServerPollTypePoll, Poll: polls.View(poll, c.user.Id)})
	}
}

func (r *room) broadcast(message any) {
	raw, err := encode(message)
	if err != nil {
		slog.Error("pokój: zapis wiadomości", "err", err)
		return
	}
	for c := range r.conns {
		c.enqueue(raw)
	}
}
