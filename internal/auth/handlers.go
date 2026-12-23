package auth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/Sekanko/VeniceVote/internal/apperr"
	"github.com/Sekanko/VeniceVote/internal/store/db"
)

const loginTTL = 10 * time.Minute

// Routes to trasy z tagiem `auth` w OpenAPI.
func (s *Service) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/auth/login", s.login)
	mux.HandleFunc("GET /api/auth/callback", s.callback)
	mux.HandleFunc("POST /api/auth/logout", s.logout)
	mux.HandleFunc("POST /api/auth/account-deleted", s.accountDeleted)
}

// loginAttempt czeka w zaszyfrowanym ciasteczku, więc porzucone logowania nie zajmują bazy.
type loginAttempt struct {
	State, Nonce, Verifier, ReturnTo string
	ExpiresAt                        int64
}

func (s *Service) login(w http.ResponseWriter, r *http.Request) {
	p, err := s.connect(r.Context())
	if err != nil {
		slog.Error("logowanie niedostępne", "err", err)
		s.loginFailed(w, r, "unavailable")
		return
	}
	attempt := loginAttempt{
		State: randomToken(), Nonce: randomToken(), Verifier: oauth2.GenerateVerifier(),
		ReturnTo:  safeReturnTo(r.URL.Query().Get("returnTo")),
		ExpiresAt: s.now().Add(loginTTL).UnixMilli(),
	}
	plain, err := json.Marshal(attempt)
	if err != nil {
		apperr.Write(w, err)
		return
	}
	s.setCookie(w, s.cookieName("vv_login"), base64.RawURLEncoding.EncodeToString(s.seal.seal(labelLogin, plain)), loginTTL)
	http.Redirect(w, r, p.oauth.AuthCodeURL(attempt.State, oidc.Nonce(attempt.Nonce), oauth2.S256ChallengeOption(attempt.Verifier)), http.StatusFound)
}

func (s *Service) callback(w http.ResponseWriter, r *http.Request) {
	attempt, err := s.readAttempt(r)
	s.setCookie(w, s.cookieName("vv_login"), "", -1)
	query := r.URL.Query()
	if err != nil || query.Get("state") != attempt.State {
		s.loginFailed(w, r, "expired")
		return
	}
	if reason := query.Get("error"); reason != "" {
		if reason != "access_denied" {
			slog.Warn("SekankoAuth odmówił logowania", "reason", reason)
			reason = "failed"
		}
		s.loginFailed(w, r, reason)
		return
	}
	token, err := s.finishLogin(r.Context(), attempt, query.Get("code"))
	if err != nil {
		slog.Error("logowanie nieudane", "err", err)
		s.loginFailed(w, r, "failed")
		return
	}
	s.setCookie(w, s.cookieName("vv_session"), token, sessionTTL)
	http.Redirect(w, r, attempt.ReturnTo, http.StatusFound)
}

func (s *Service) finishLogin(ctx context.Context, attempt loginAttempt, code string) (string, error) {
	p, err := s.connect(ctx)
	if err != nil {
		return "", err
	}
	tokens, err := p.oauth.Exchange(oidc.ClientContext(ctx, s.http), code, oauth2.VerifierOption(attempt.Verifier))
	if err != nil {
		return "", err
	}
	rawID, _ := tokens.Extra("id_token").(string)
	idToken, err := p.Verifier(&oidc.Config{ClientID: s.cfg.ClientID}).Verify(ctx, rawID)
	if err != nil {
		return "", err
	}
	if idToken.Nonce != attempt.Nonce {
		return "", errors.New("nonce się nie zgadza")
	}
	if tokens.RefreshToken == "" {
		return "", errors.New("SekankoAuth nie wydał refresh tokena: klient musi być poufny")
	}
	user, err := s.loadProfile(ctx, p, tokens, idToken.Subject)
	if err != nil {
		return "", err
	}

	session, admin := randomToken(), flag(isAdmin(ctx, p, tokens))
	err = s.st.Tx(ctx, func(q *db.Queries) error {
		if err := q.UpsertUser(ctx, user.row()); err != nil {
			return err
		}
		return q.InsertSession(ctx, db.InsertSessionParams{
			TokenHash:    hashToken(session),
			UserID:       user.Subject,
			RefreshToken: s.seal.seal(labelRefresh, []byte(tokens.RefreshToken)),
			IDToken:      s.seal.seal(labelID, []byte(rawID)),
			CheckedUntil: s.checkedUntil(tokens),
			ExpiresAt:    s.now().Add(sessionTTL).UnixMilli(),
			Admin:        admin,
		})
	})
	return session, err
}

func (s *Service) logout(w http.ResponseWriter, r *http.Request) {
	target := "/"
	if token := s.sessionToken(r); token != "" {
		hash := hashToken(token)
		if row, err := s.load(r.Context(), hash); err == nil {
			if link, err := s.endSessionURL(r.Context(), row.Session.IDToken); err != nil {
				slog.Warn("wylogowanie tylko lokalne", "err", err)
			} else {
				target = link
			}
		}
		if err := s.st.DeleteSession(r.Context(), hash); err != nil {
			apperr.Write(w, err)
			return
		}
	}
	s.setCookie(w, s.cookieName("vv_session"), "", -1)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"logoutUrl": target})
}

func (s *Service) endSessionURL(ctx context.Context, sealedID []byte) (string, error) {
	p, err := s.connect(ctx)
	if err != nil {
		return "", err
	}
	if p.endSessionURL == "" {
		return "", errors.New("brak end_session_endpoint")
	}
	idToken, err := s.seal.open(labelID, sealedID)
	if err != nil {
		return "", err
	}
	return p.endSessionURL + "?" + url.Values{
		"id_token_hint":            {string(idToken)},
		"post_logout_redirect_uri": {s.cfg.PublicURL + "/"},
	}.Encode(), nil
}

func (s *Service) loginFailed(w http.ResponseWriter, r *http.Request, reason string) {
	http.Redirect(w, r, "/login?error="+url.QueryEscape(reason), http.StatusFound)
}

func (s *Service) readAttempt(r *http.Request) (loginAttempt, error) {
	var attempt loginAttempt
	cookie, err := r.Cookie(s.cookieName("vv_login"))
	if err != nil {
		return attempt, err
	}
	sealed, err := base64.RawURLEncoding.DecodeString(cookie.Value)
	if err != nil {
		return attempt, err
	}
	plain, err := s.seal.open(labelLogin, sealed)
	if err != nil {
		return attempt, err
	}
	if err := json.Unmarshal(plain, &attempt); err != nil {
		return attempt, err
	}
	if attempt.ExpiresAt < s.now().UnixMilli() {
		return attempt, errors.New("logowanie wygasło")
	}
	return attempt, nil
}

// safeReturnTo przepuszcza tylko ścieżki wewnątrz aplikacji.
func safeReturnTo(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.IsAbs() || u.Host != "" || !strings.HasPrefix(raw, "/") ||
		strings.HasPrefix(raw, "//") || strings.Contains(raw, `\`) || strings.HasPrefix(u.Path, "/api/") {
		return "/"
	}
	return raw
}

func (s *Service) sessionToken(r *http.Request) string {
	if token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
		return token
	}
	if cookie, err := r.Cookie(s.cookieName("vv_session")); err == nil {
		return cookie.Value
	}
	return ""
}

// cookieName: prefiks __Host- sprawia, że sąsiednia subdomena nie podrzuci nam swojego ciasteczka.
func (s *Service) cookieName(name string) string {
	if s.cfg.Secure() {
		return "__Host-" + name
	}
	return name
}

func (s *Service) setCookie(w http.ResponseWriter, name, value string, ttl time.Duration) {
	http.SetCookie(w, &http.Cookie{
		Name: name, Value: value, Path: "/", MaxAge: maxAge(ttl),
		HttpOnly: true, Secure: s.cfg.Secure(), SameSite: http.SameSiteLaxMode,
	})
}

func maxAge(ttl time.Duration) int {
	if ttl < 0 {
		return -1 // usuń ciasteczko
	}
	return int(ttl / time.Second)
}
