package auth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
)

const (
	accountDeletedEvent = "https://schemas.sekankodev.pl/secevent/account-deleted"
	// SekankoAuth podpisuje każdą próbę od nowa, więc starszy token to powtórka cudzej wiadomości.
	maxEventAge  = 10 * time.Minute
	maxClockSkew = time.Minute
)

// accountDeleted odbiera powiadomienie o usunięciu konta (Security Event Token, RFC 8417).
func (s *Service) accountDeleted(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 16<<10))
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	subject, jti, err := s.verifyDeletion(r.Context(), strings.TrimSpace(string(raw)))
	if err != nil {
		slog.Warn("odrzucone powiadomienie o usunięciu konta", "err", err)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	pollIDs, err := s.st.EraseUser(r.Context(), subject, jti, s.now())
	if err != nil {
		slog.Error("nie udało się usunąć konta", "err", err)
		w.WriteHeader(http.StatusInternalServerError) // SekankoAuth ponowi
		return
	}
	s.OnErased(pollIDs)
	w.WriteHeader(http.StatusAccepted)
}

// verifyDeletion musi odróżnić zdarzenie od ID tokena i access tokena: podpisuje je ten sam klucz.
func (s *Service) verifyDeletion(ctx context.Context, raw string) (subject, jti string, err error) {
	head, _, _ := strings.Cut(raw, ".")
	var header struct {
		Type string `json:"typ"`
	}
	decoded, err := base64.RawURLEncoding.DecodeString(head)
	if err != nil || json.Unmarshal(decoded, &header) != nil || header.Type != "secevent+jwt" {
		return "", "", errors.New("to nie jest token zdarzenia")
	}
	p, err := s.connect(ctx)
	if err != nil {
		return "", "", err
	}
	// Zdarzenie nie ma `exp`; świeżość sprawdzamy niżej po `iat`.
	token, err := p.Verifier(&oidc.Config{ClientID: s.cfg.ClientID, SkipExpiryCheck: true}).Verify(ctx, raw)
	if err != nil {
		return "", "", err
	}
	var claims struct {
		JTI    string                     `json:"jti"`
		Nonce  *json.RawMessage           `json:"nonce"`
		Events map[string]json.RawMessage `json:"events"`
	}
	if err := token.Claims(&claims); err != nil {
		return "", "", err
	}
	age := s.now().Sub(token.IssuedAt)
	_, isDeletion := claims.Events[accountDeletedEvent]
	switch {
	case age > maxEventAge || age < -maxClockSkew:
		return "", "", errors.New("zdarzenie nie jest świeże")
	case claims.Nonce != nil:
		return "", "", errors.New("zdarzenie ma nonce")
	case !isDeletion:
		return "", "", errors.New("zdarzenie nie dotyczy usunięcia konta")
	case token.Subject == "" || claims.JTI == "":
		return "", "", errors.New("brak sub albo jti")
	}
	return token.Subject, claims.JTI, nil
}
