// Package discordtest udaje Discorda w testach i przy pracy lokalnej (cmd/devauth): dodawanie bota do
// serwera, kanały i wiadomości. Wysłane wiadomości pokazuje na stronie głównej.
package discordtest

import (
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"sync"

	"github.com/google/uuid"
)

// Kanał, na którym bot nie ma prawa pisać; do sprawdzania komunikatu o błędzie.
const ReadOnlyChannel = "203"

type Channel struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Type     int    `json:"type"`
	Position int    `json:"position"`
}

type Guild struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	Channels []Channel `json:"-"`
}

type Message struct {
	Channel string `json:"channel"` // nazwa kanału
	Content string `json:"content"`
	Nonce   string `json:"-"`
}

type Server struct {
	ClientID, ClientSecret, BotToken string
	Guilds                           []Guild

	mu       sync.Mutex
	codes    map[string]Guild
	joined   map[string]bool
	messages []Message
	fail     []int // statusy najbliższych odpowiedzi na wysłanie wiadomości
	mux      *http.ServeMux
}

func New(clientID, clientSecret, botToken string) *Server {
	s := &Server{
		ClientID: clientID, ClientSecret: clientSecret, BotToken: botToken,
		Guilds: []Guild{
			{ID: "101", Name: "Rada Dziesięciu", Channels: []Channel{
				{ID: "202", Name: "wyniki", Position: 2}, {ID: "201", Name: "ogólny", Position: 1},
				{ID: ReadOnlyChannel, Name: "tylko-do-odczytu", Position: 3}, {ID: "204", Name: "Głosowy", Type: 2},
			}},
			{ID: "102", Name: "Gildia Gondolierów", Channels: []Channel{{ID: "211", Name: "ogłoszenia", Type: 5}}},
		},
		codes: map[string]Guild{}, joined: map[string]bool{}, mux: http.NewServeMux(),
	}
	s.mux.HandleFunc("GET /{$}", s.home)
	s.mux.HandleFunc("GET /messages", func(w http.ResponseWriter, r *http.Request) { reply(w, http.StatusOK, s.Messages()) })
	s.mux.HandleFunc("GET /oauth2/authorize", s.authorize)
	s.mux.HandleFunc("POST /api/oauth2/token", s.token)
	s.mux.HandleFunc("GET /api/v10/guilds/{id}/channels", s.bot(s.channels))
	s.mux.HandleFunc("POST /api/v10/channels/{id}/messages", s.bot(s.post))
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.mux.ServeHTTP(w, r) }

// Messages zwraca wysłane wiadomości od najstarszej.
func (s *Server) Messages() []Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Message{}, s.messages...)
}

// Fail sprawia, że najbliższe próby wysłania skończą się podanymi statusami.
func (s *Server) Fail(statuses ...int) { s.mu.Lock(); s.fail = statuses; s.mu.Unlock() }

// Kick wyrzuca bota z serwera.
func (s *Server) Kick(guildID string) { s.mu.Lock(); delete(s.joined, guildID); s.mu.Unlock() }

func (s *Server) guild(id string) (Guild, bool) {
	i := slices.IndexFunc(s.Guilds, func(g Guild) bool { return g.ID == id })
	if i < 0 {
		return Guild{}, false
	}
	return s.Guilds[i], true
}

var page = template.Must(template.New("").Parse(`<!doctype html><html lang="pl"><meta charset="utf-8">
<meta name="viewport" content="width=device-width"><title>Zastępczy Discord</title>
<body style="font:18px system-ui;max-width:40rem;margin:3rem auto;padding:0 1rem">
<h1>Zastępczy Discord</h1>
{{if .Links}}<p>Do którego serwera dodać bota?</p>
{{range .Links}}<p><a href="{{.URL}}">{{.Name}}</a></p>{{end}}<p><a href="{{.Cancel}}">Anuluj</a></p>
{{else}}{{range .Messages}}<h2>#{{.Channel}}</h2><pre style="white-space:pre-wrap">{{.Content}}</pre>
{{else}}<p>Bot nic jeszcze nie wysłał.</p>{{end}}{{end}}`))

func (s *Server) home(w http.ResponseWriter, _ *http.Request) {
	_ = page.Execute(w, map[string]any{"Messages": s.Messages()})
}

func (s *Server) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("client_id") != s.ClientID || q.Get("scope") != "bot identify" || q.Get("response_type") != "code" {
		http.Error(w, "nieprawidłowe żądanie", http.StatusBadRequest)
		return
	}
	back := func(extra url.Values) string {
		extra.Set("state", q.Get("state"))
		return q.Get("redirect_uri") + "?" + extra.Encode()
	}
	if g, ok := s.guild(q.Get("guild_id")); ok {
		code := uuid.NewString()
		s.mu.Lock()
		s.codes[code], s.joined[g.ID] = g, true
		s.mu.Unlock()
		http.Redirect(w, r, back(url.Values{"code": {code}, "guild_id": {g.ID}}), http.StatusFound)
		return
	}
	type link struct{ URL, Name string }
	var links []link
	for _, g := range s.Guilds {
		q.Set("guild_id", g.ID)
		links = append(links, link{"?" + q.Encode(), g.Name})
	}
	_ = page.Execute(w, map[string]any{"Links": links, "Cancel": back(url.Values{"error": {"access_denied"}})})
}

func (s *Server) token(w http.ResponseWriter, r *http.Request) {
	id, secret, _ := r.BasicAuth()
	s.mu.Lock()
	defer s.mu.Unlock()
	g, ok := s.codes[r.FormValue("code")]
	delete(s.codes, r.FormValue("code"))
	if !ok || id != s.ClientID || secret != s.ClientSecret || r.FormValue("grant_type") != "authorization_code" {
		reply(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
		return
	}
	reply(w, http.StatusOK, map[string]any{"access_token": "nieużywany", "token_type": "Bearer", "guild": g})
}

func (s *Server) bot(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bot "+s.BotToken {
			reply(w, http.StatusUnauthorized, map[string]string{"message": "401: Unauthorized"})
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		next(w, r)
	}
}

func (s *Server) channels(w http.ResponseWriter, r *http.Request) {
	g, ok := s.guild(r.PathValue("id"))
	if !ok || !s.joined[g.ID] {
		reply(w, http.StatusNotFound, map[string]string{"message": "Unknown Guild"})
		return
	}
	reply(w, http.StatusOK, g.Channels)
}

func (s *Server) post(w http.ResponseWriter, r *http.Request) {
	if len(s.fail) > 0 {
		status := s.fail[0]
		s.fail = s.fail[1:]
		reply(w, status, map[string]any{"message": "błąd na życzenie testu", "retry_after": 0.05})
		return
	}
	var in struct {
		Content         string `json:"content"`
		Nonce           string `json:"nonce"`
		AllowedMentions *struct {
			Parse []string `json:"parse"`
		} `json:"allowed_mentions"`
	}
	err := json.NewDecoder(r.Body).Decode(&in)
	if err != nil || in.Content == "" || len(in.Nonce) > 25 || in.AllowedMentions == nil || len(in.AllowedMentions.Parse) > 0 {
		reply(w, http.StatusBadRequest, map[string]string{"message": fmt.Sprintf("Invalid Form Body: %v", err)})
		return
	}
	for _, g := range s.Guilds {
		for _, c := range g.Channels {
			if c.ID != r.PathValue("id") || !s.joined[g.ID] {
				continue
			}
			if c.ID == ReadOnlyChannel {
				reply(w, http.StatusForbidden, map[string]string{"message": "Missing Permissions"})
				return
			}
			if !slices.ContainsFunc(s.messages, func(m Message) bool { return m.Nonce == in.Nonce }) {
				s.messages = append(s.messages, Message{Channel: c.Name, Content: in.Content, Nonce: in.Nonce})
			}
			reply(w, http.StatusOK, map[string]string{"id": "1"})
			return
		}
	}
	reply(w, http.StatusNotFound, map[string]string{"message": "Unknown Channel"})
}

func reply(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
