// Package oidctest udaje SekankoAuth w testach i przy pracy lokalnej (cmd/devauth).
//
// Odtwarza to, na czym polegamy: PKCE, client_secret_basic, jednorazowe refresh tokeny, /userinfo,
// wylogowanie i powiadomienie o usunięciu konta. Hasła nie ma: konto wybiera się z listy.
package oidctest

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"html/template"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/go-jose/go-jose/v4"
)

type User struct {
	ID, Name, Picture string
	Admin             bool
}

type grant struct {
	user                         User
	nonce, challenge, redirectTo string
}

type Server struct {
	Issuer, ClientID, ClientSecret string
	Users                          []User
	AccessTTL                      time.Duration

	key *rsa.PrivateKey

	mu       sync.Mutex
	codes    map[string]grant
	refresh  map[string]User
	access   map[string]User
	blocked  map[string]bool
	down     bool
	refreshN int
}

func New(issuer, clientID, clientSecret string, users ...User) *Server {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return &Server{
		Issuer: issuer, ClientID: clientID, ClientSecret: clientSecret, Users: users, AccessTTL: 15 * time.Minute,
		key: key, codes: map[string]grant{}, refresh: map[string]User{}, access: map[string]User{}, blocked: map[string]bool{},
	}
}

// Block sprawia, że odświeżenie tokenu kończy się odmową, jak dla zablokowanego konta.
func (s *Server) Block(userID string) { s.mu.Lock(); s.blocked[userID] = true; s.mu.Unlock() }

// SetDown udaje awarię całego serwera.
func (s *Server) SetDown(down bool) { s.mu.Lock(); s.down = down; s.mu.Unlock() }

// Hang wstrzymuje odpowiedzi do wywołania zwróconej funkcji.
func (s *Server) Hang() (release func()) { s.mu.Lock(); return s.mu.Unlock }

// Refreshes zwraca liczbę udanych odświeżeń.
func (s *Server) Refreshes() int { s.mu.Lock(); defer s.mu.Unlock(); return s.refreshN }

// Sign podpisuje dowolny token kluczem serwera.
func (s *Server) Sign(typ string, claims map[string]any) string {
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: jose.JSONWebKey{Key: s.key, KeyID: "test"}},
		(&jose.SignerOptions{}).WithType(jose.ContentType(typ)))
	if err != nil {
		panic(err)
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		panic(err)
	}
	signed, err := signer.Sign(payload)
	if err != nil {
		panic(err)
	}
	raw, err := signed.CompactSerialize()
	if err != nil {
		panic(err)
	}
	return raw
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.down {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	switch r.URL.Path {
	case "/.well-known/openid-configuration":
		reply(w, map[string]any{
			"issuer": s.Issuer, "authorization_endpoint": s.Issuer + "/oauth2/authorize",
			"token_endpoint": s.Issuer + "/oauth2/token", "jwks_uri": s.Issuer + "/oauth2/jwks",
			"userinfo_endpoint": s.Issuer + "/userinfo", "end_session_endpoint": s.Issuer + "/connect/logout",
			"id_token_signing_alg_values_supported": []string{"RS256"},
		})
	case "/oauth2/jwks":
		reply(w, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: s.key.Public(), KeyID: "test", Algorithm: "RS256", Use: "sig"}}})
	case "/oauth2/authorize":
		s.authorize(w, r)
	case "/oauth2/token":
		s.token(w, r)
	case "/userinfo":
		user, ok := s.access[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
		if !ok {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		reply(w, map[string]string{"sub": user.ID, "name": user.Name, "preferred_username": user.Name, "picture": user.Picture})
	case "/connect/logout":
		http.Redirect(w, r, r.URL.Query().Get("post_logout_redirect_uri"), http.StatusFound)
	default:
		http.NotFound(w, r)
	}
}

var chooser = template.Must(template.New("").Parse(`<!doctype html><html lang="pl"><meta charset="utf-8">
<title>Zastępcze logowanie</title><body style="font:18px sans-serif;max-width:28rem;margin:4rem auto">
<h1>Zastępcze logowanie</h1><p>Tylko do pracy lokalnej. Wybierz konto:</p>
{{range .}}<p><a href="{{.Link}}">{{.Name}}</a></p>{{end}}`))

func (s *Server) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("client_id") != s.ClientID || q.Get("response_type") != "code" || q.Get("code_challenge_method") != "S256" {
		http.Error(w, "invalid_request", http.StatusBadRequest)
		return
	}
	for _, user := range s.Users {
		if user.ID != q.Get("user") {
			continue
		}
		code := rand.Text()
		s.codes[code] = grant{user, q.Get("nonce"), q.Get("code_challenge"), q.Get("redirect_uri")}
		http.Redirect(w, r, q.Get("redirect_uri")+"?"+url.Values{"code": {code}, "state": {q.Get("state")}}.Encode(), http.StatusFound)
		return
	}
	type choice struct{ Name, Link string }
	var choices []choice
	for _, user := range s.Users {
		q.Set("user", user.ID)
		choices = append(choices, choice{user.Name, "?" + q.Encode()})
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = chooser.Execute(w, choices)
}

func (s *Server) token(w http.ResponseWriter, r *http.Request) {
	if id, secret, ok := r.BasicAuth(); !ok || id != s.ClientID || secret != s.ClientSecret {
		refuse(w, http.StatusUnauthorized, "invalid_client")
		return
	}
	var user User
	var nonce string
	switch r.PostFormValue("grant_type") {
	case "authorization_code":
		code := r.PostFormValue("code")
		g, ok := s.codes[code]
		delete(s.codes, code)
		sum := sha256.Sum256([]byte(r.PostFormValue("code_verifier")))
		if !ok || base64.RawURLEncoding.EncodeToString(sum[:]) != g.challenge || r.PostFormValue("redirect_uri") != g.redirectTo {
			refuse(w, http.StatusBadRequest, "invalid_grant")
			return
		}
		user, nonce = g.user, g.nonce
	case "refresh_token":
		old := r.PostFormValue("refresh_token")
		u, ok := s.refresh[old]
		delete(s.refresh, old)
		if !ok || s.blocked[u.ID] {
			refuse(w, http.StatusBadRequest, "invalid_grant")
			return
		}
		user = u
		s.refreshN++
	default:
		refuse(w, http.StatusBadRequest, "unsupported_grant_type")
		return
	}
	now := time.Now()
	claims := map[string]any{"iss": s.Issuer, "sub": user.ID, "aud": s.ClientID, "iat": now.Unix(), "exp": now.Add(s.AccessTTL).Unix()}
	if nonce != "" {
		claims["nonce"] = nonce
	}
	roles := []string{"ROLE_USER"}
	if user.Admin {
		roles = append(roles, "ROLE_ADMIN")
	}
	access := s.Sign("at+jwt", map[string]any{
		"iss": s.Issuer, "sub": user.ID, "aud": s.ClientID, "exp": now.Add(s.AccessTTL).Unix(), "jti": rand.Text(), "roles": roles,
	})
	refresh := rand.Text()
	s.access[access], s.refresh[refresh] = user, user
	reply(w, map[string]any{
		"access_token": access, "refresh_token": refresh, "id_token": s.Sign("JWT", claims),
		"token_type": "Bearer", "expires_in": int(s.AccessTTL.Seconds()),
	})
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func refuse(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": code})
}
