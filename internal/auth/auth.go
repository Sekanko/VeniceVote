// Package auth loguje przez SekankoAuth (authorization code + PKCE) i prowadzi własne sesje.
//
// Klient dostaje wyłącznie losowy token sesji. Tokeny SekankoAuth zostają w bazie, zaszyfrowane.
package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
	"golang.org/x/sync/singleflight"

	"github.com/Sekanko/VeniceVote/internal/apperr"
	"github.com/Sekanko/VeniceVote/internal/config"
	"github.com/Sekanko/VeniceVote/internal/store"
	"github.com/Sekanko/VeniceVote/internal/store/db"
)

const (
	sessionTTL = 30 * 24 * time.Hour
	// recheckAfter to najdłuższy czas, przez który zablokowane konto może jeszcze działać.
	recheckAfter = 15 * time.Minute
	// retryAfter: przerwa między próbami, gdy SekankoAuth nie odpowiada.
	retryAfter = time.Minute

	labelRefresh = "refresh"
	labelID      = "id"
	labelLogin   = "login"

	// adminRole z SekankoAuth pozwala rozpatrywać zgłoszenia treści.
	adminRole = "ROLE_ADMIN"
)

type Service struct {
	cfg     config.Config
	st      *store.Store
	seal    sealer
	now     func() time.Time
	http    *http.Client
	flights singleflight.Group

	provider atomic.Pointer[provider]

	// OnErased dostaje id ankiet zmienionych przez usunięcie konta.
	OnErased func(pollIDs []string)
}

func New(cfg config.Config, st *store.Store) (*Service, error) {
	seal, err := newSealer(cfg.SecretKey)
	if err != nil {
		return nil, err
	}
	return &Service{
		cfg: cfg, st: st, seal: seal, now: time.Now,
		http:     &http.Client{Timeout: 10 * time.Second},
		OnErased: func([]string) {},
	}, nil
}

type provider struct {
	*oidc.Provider
	oauth         oauth2.Config
	endSessionURL string
}

// connect pobiera konfigurację SekankoAuth przy pierwszym użyciu, więc nasz start od niego nie zależy.
func (s *Service) connect(ctx context.Context) (*provider, error) {
	if p := s.provider.Load(); p != nil {
		return p, nil
	}
	p, err, _ := s.flights.Do("discovery", func() (any, error) { return s.discover(ctx) })
	if err != nil {
		return nil, err
	}
	return p.(*provider), nil
}

func (s *Service) discover(ctx context.Context) (*provider, error) {
	// Klient z kontekstu służy potem także do pobierania kluczy, dlatego kontekst nie może wygasnąć.
	p, err := oidc.NewProvider(oidc.ClientContext(context.WithoutCancel(ctx), s.http), s.cfg.Issuer)
	if err != nil {
		return nil, fmt.Errorf("discovery SekankoAuth: %w", err)
	}
	var extra struct {
		EndSession string `json:"end_session_endpoint"`
	}
	if err := p.Claims(&extra); err != nil {
		return nil, err
	}
	endpoint := p.Endpoint()
	endpoint.AuthStyle = oauth2.AuthStyleInHeader // client_secret_basic
	found := &provider{
		Provider:      p,
		endSessionURL: extra.EndSession,
		oauth: oauth2.Config{
			ClientID:     s.cfg.ClientID,
			ClientSecret: s.cfg.ClientSecret,
			Endpoint:     endpoint,
			RedirectURL:  s.cfg.PublicURL + "/api/auth/callback",
			Scopes:       []string{oidc.ScopeOpenID, "profile"},
		},
	}
	s.provider.Store(found)
	return found, nil
}

// refusals: konto zablokowane lub wylogowane oraz klient wyłączony w SekankoAuth. Inne błędy to awaria,
// która nikogo nie wylogowuje.
var refusals = []string{"invalid_grant", "unauthorized_client"}

type profile struct {
	Subject           string `json:"sub"`
	Name              string `json:"name"`
	Nickname          string `json:"nickname"`
	PreferredUsername string `json:"preferred_username"`
	Picture           string `json:"picture"`
}

func (p profile) row() db.UpsertUserParams {
	name := "Gracz"
	for _, candidate := range []string{p.Nickname, p.Name, p.PreferredUsername} {
		if candidate = strings.TrimSpace(candidate); candidate != "" {
			name = candidate
			break
		}
	}
	return db.UpsertUserParams{
		ID:          p.Subject,
		DisplayName: name,
		SearchName:  strings.ToLower(name), // tylko to, co i tak widać: nazwa użytkownika bywa loginem
		AvatarUrl:   safeAvatar(p.Picture),
	}
}

// safeAvatar przepuszcza tylko awatary z Discorda: innych SekankoAuth nie wystawia, a CSP i tak je blokuje.
func safeAvatar(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host != "cdn.discordapp.com" || u.User != nil {
		return ""
	}
	return u.String()
}

func (s *Service) loadProfile(ctx context.Context, p *provider, token *oauth2.Token, subject string) (profile, error) {
	info, err := p.UserInfo(oidc.ClientContext(ctx, s.http), oauth2.StaticTokenSource(token))
	if err != nil {
		return profile{}, err
	}
	if info.Subject != subject {
		return profile{}, errors.New("userinfo dotyczy innego konta")
	}
	var result profile
	err = info.Claims(&result)
	return result, err
}

// Session to zalogowany użytkownik i skrót tokenu, którym się przedstawił.
type Session struct {
	User  db.User
	Admin bool
	hash  []byte
}

// isAdmin czyta role z access tokenu: SekankoAuth nie podaje ich nigdzie indziej.
func isAdmin(ctx context.Context, p *provider, token *oauth2.Token) bool {
	verified, err := p.Verifier(&oidc.Config{SkipClientIDCheck: true}).Verify(ctx, token.AccessToken)
	var claims struct {
		Roles []string `json:"roles"`
	}
	if err == nil {
		err = verified.Claims(&claims)
	}
	if err != nil {
		slog.Warn("nie udało się odczytać ról", "err", err)
	}
	return err == nil && slices.Contains(claims.Roles, adminRole)
}

func flag(v bool) int64 {
	if v {
		return 1
	}
	return 0
}

// Authenticate rozpoznaje sesję z ciasteczka albo z nagłówka Authorization.
func (s *Service) Authenticate(r *http.Request) (Session, error) {
	token := s.sessionToken(r)
	if token == "" {
		return Session{}, apperr.Unauthenticated
	}
	return s.resolve(r.Context(), hashToken(token))
}

// Recheck sprawdza, czy sesja nadal obowiązuje. Używają go długie połączenia WebSocket.
func (s *Service) Recheck(ctx context.Context, session Session) error {
	_, err := s.resolve(ctx, session.hash)
	return err
}

func (s *Service) resolve(ctx context.Context, hash []byte) (Session, error) {
	row, err := s.load(ctx, hash)
	if err != nil {
		return Session{}, err
	}
	if row.Session.CheckedUntil > s.now().UnixMilli() {
		return Session{User: row.User, Admin: row.Session.Admin != 0, hash: hash}, nil
	}
	// Refresh token jest jednorazowy, więc równoległe żądania tej sesji czekają na jedno odświeżenie.
	// Odświeżenie nie może się przerwać razem z żądaniem: nowy token by przepadł.
	_, err, _ = s.flights.Do(string(hash), func() (any, error) {
		detached, cancel := context.WithTimeout(context.WithoutCancel(ctx), 25*time.Second)
		defer cancel()
		return nil, s.refresh(detached, hash)
	})
	if err != nil {
		return Session{}, err
	}
	if row, err = s.load(ctx, hash); err != nil {
		return Session{}, err
	}
	return Session{User: row.User, Admin: row.Session.Admin != 0, hash: hash}, nil
}

func (s *Service) load(ctx context.Context, hash []byte) (db.GetSessionRow, error) {
	row, err := s.st.GetSession(ctx, db.GetSessionParams{TokenHash: hash, Now: s.now().UnixMilli()})
	if errors.Is(err, sql.ErrNoRows) {
		return row, apperr.Unauthenticated
	}
	return row, err
}

func (s *Service) refresh(ctx context.Context, hash []byte) error {
	// Ktoś mógł odświeżyć sesję między odczytem a wejściem tutaj.
	row, err := s.load(ctx, hash)
	if err != nil {
		return err
	}
	if row.Session.CheckedUntil > s.now().UnixMilli() {
		return nil
	}
	refreshToken, err := s.seal.open(labelRefresh, row.Session.RefreshToken)
	if err != nil { // zmieniony SECRET_KEY
		slog.Warn("sesji nie da się odszyfrować, wylogowuję")
		return s.end(ctx, hash)
	}

	p, err := s.connect(ctx)
	if err != nil {
		return s.postpone(ctx, hash, err)
	}
	token, err := p.oauth.TokenSource(oidc.ClientContext(ctx, s.http), &oauth2.Token{RefreshToken: string(refreshToken)}).Token()
	var refused *oauth2.RetrieveError
	if errors.As(err, &refused) && slices.Contains(refusals, refused.ErrorCode) {
		return s.end(ctx, hash)
	}
	if err != nil {
		return s.postpone(ctx, hash, err)
	}

	idToken := row.Session.IDToken
	if raw, ok := token.Extra("id_token").(string); ok && raw != "" {
		idToken = s.seal.seal(labelID, []byte(raw))
	}
	err = s.st.RenewSession(ctx, db.RenewSessionParams{
		RefreshToken: s.seal.seal(labelRefresh, []byte(token.RefreshToken)),
		IDToken:      idToken,
		CheckedUntil: s.checkedUntil(token),
		Admin:        flag(isAdmin(ctx, p, token)),
		TokenHash:    hash,
	})
	if err != nil {
		return err
	}
	// Nazwa i awatar są miłym dodatkiem; ich brak nie może nikogo wylogować.
	if fresh, err := s.loadProfile(ctx, p, token, row.User.ID); err != nil {
		slog.Warn("nie udało się odświeżyć profilu", "err", err)
	} else if err := s.updateProfile(ctx, fresh.row()); err != nil {
		slog.Warn("nie udało się zapisać profilu", "err", err)
	}
	return nil
}

// updateProfile nie wstawia brakującego wiersza: konto mogło zostać usunięte w trakcie odświeżania.
func (s *Service) updateProfile(ctx context.Context, p db.UpsertUserParams) error {
	return s.st.UpdateUser(ctx, db.UpdateUserParams{
		DisplayName: p.DisplayName, SearchName: p.SearchName, AvatarUrl: p.AvatarUrl, ID: p.ID,
	})
}

func (s *Service) end(ctx context.Context, hash []byte) error {
	if err := s.st.DeleteSession(ctx, hash); err != nil {
		return err
	}
	return apperr.Unauthenticated
}

func (s *Service) postpone(ctx context.Context, hash []byte, cause error) error {
	slog.Warn("SekankoAuth nie odpowiada, sesja zostaje", "err", cause)
	return s.st.PostponeSessionCheck(ctx, db.PostponeSessionCheckParams{
		CheckedUntil: s.now().Add(retryAfter).UnixMilli(),
		TokenHash:    hash,
	})
}

func (s *Service) checkedUntil(token *oauth2.Token) int64 {
	limit := s.now().Add(recheckAfter)
	if !token.Expiry.IsZero() && token.Expiry.Before(limit) {
		limit = token.Expiry
	}
	return limit.UnixMilli()
}

type contextKey struct{}

// Require wpuszcza tylko zalogowanych i odkłada sesję do kontekstu.
func (s *Service) Require(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		session, err := s.Authenticate(r)
		if err != nil {
			apperr.Write(w, err)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), contextKey{}, session)))
	})
}

// FromContext zwraca sesję odłożoną przez Require.
func FromContext(ctx context.Context) Session {
	session, _ := ctx.Value(contextKey{}).(Session)
	return session
}
