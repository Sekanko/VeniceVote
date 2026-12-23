// Package discord to wąski klient API Discorda: dodanie bota do serwera, lista kanałów, wysłanie wiadomości.
//
// Bot nie łączy się z bramką na żywo. Używa tylko zwykłych żądań HTTP, więc nie zajmuje pamięci.
package discord

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/Sekanko/VeniceVote/internal/apperr"
	"github.com/Sekanko/VeniceVote/internal/config"
)

const (
	// permissions: VIEW_CHANNEL (1<<10) i SEND_MESSAGES (1<<11). O nic więcej nie prosimy.
	permissions = "3072"
	// Kanały, na których da się pisać: tekstowe (0) i ogłoszeń (5).
	textChannel, announcementChannel = 0, 5
	// suppressEmbeds: link w wiadomości nie rozwija się w podgląd.
	suppressEmbeds = 1 << 2

	maxContent = 2000
	maxBody    = 4 << 20
	// patience: tyle najdłużej czekamy na prośbę Discorda o zwolnienie, zanim oddamy błąd.
	patience = 3 * time.Second
)

var (
	ErrForbidden = apperr.Conflict("discord_forbidden",
		"Bot nie może pisać na tym kanale. Nadaj mu tam uprawnienia „Wyświetlanie kanału” i „Wysyłanie wiadomości”.")
	ErrGone        = apperr.Conflict("discord_gone", "Nie ma już tego kanału albo bota na tym serwerze Discorda.")
	ErrUnavailable = &apperr.Error{Status: http.StatusServiceUnavailable, Code: "discord_unavailable", Message: "Discord nie odpowiada. Spróbuj za chwilę."}
)

type Guild struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type Channel struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Type     int    `json:"type"`
	Position int    `json:"position"`
}

type Client struct {
	cfg       config.Discord
	redirect  string
	userAgent string
	http      *http.Client
}

func New(cfg config.Discord, publicURL string) *Client {
	return &Client{
		cfg: cfg, redirect: publicURL + "/api/discord/callback",
		userAgent: "DiscordBot (" + publicURL + ", 1.0)", // tego formatu wymaga Discord
		http:      &http.Client{Timeout: 10 * time.Second},
	}
}

// InviteURL to strona Discorda, na której wybiera się serwer dla bota.
//
// Zakres identify jest potrzebny tylko po to, żeby Discord oddał kod. Bez kodu znalibyśmy serwer jedynie
// z adresu w przeglądarce, który każdy może podrobić.
func (c *Client) InviteURL(state string) string {
	return c.cfg.URL + "/oauth2/authorize?" + url.Values{
		"client_id": {c.cfg.ClientID}, "scope": {"bot identify"}, "permissions": {permissions},
		"response_type": {"code"}, "redirect_uri": {c.redirect}, "state": {state},
	}.Encode()
}

// Exchange zamienia kod na serwer, do którego właśnie dodano bota. Tokenu tej osoby nie zapisujemy.
func (c *Client) Exchange(ctx context.Context, code string) (Guild, error) {
	form := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {c.redirect}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.URL+"/api/oauth2/token", strings.NewReader(form.Encode()))
	if err != nil {
		return Guild{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetBasicAuth(url.QueryEscape(c.cfg.ClientID), url.QueryEscape(c.cfg.ClientSecret))
	var out struct {
		Guild Guild `json:"guild"`
	}
	if err := c.send(req, &out); err != nil {
		return Guild{}, err
	}
	if out.Guild.ID == "" {
		return Guild{}, errors.New("Discord nie podał serwera")
	}
	return out.Guild, nil
}

// Channels zwraca kanały, które bot widzi i na których da się pisać, w kolejności z Discorda.
func (c *Client) Channels(ctx context.Context, guildID string) ([]Channel, error) {
	var all []Channel
	if err := c.bot(ctx, http.MethodGet, "/guilds/"+url.PathEscape(guildID)+"/channels", nil, &all); err != nil {
		return nil, err
	}
	all = slices.DeleteFunc(all, func(ch Channel) bool { return ch.Type != textChannel && ch.Type != announcementChannel })
	slices.SortStableFunc(all, func(a, b Channel) int { return cmp.Compare(a.Position, b.Position) })
	return all, nil
}

// Send wysyła wiadomość. Powtórka z tym samym nonce w ciągu kilku minut nie tworzy drugiej.
func (c *Client) Send(ctx context.Context, channelID, content, nonce string) error {
	body := map[string]any{
		"content": truncate(content, maxContent), "flags": suppressEmbeds,
		"nonce": nonce, "enforce_nonce": true,
		"allowed_mentions": map[string]any{"parse": []string{}}, // nikt nie wywoła @everyone tytułem ankiety
	}
	return c.bot(ctx, http.MethodPost, "/channels/"+url.PathEscape(channelID)+"/messages", body, nil)
}

func (c *Client) bot(ctx context.Context, method, path string, in, out any) error {
	var raw []byte
	if in != nil {
		var err error
		if raw, err = json.Marshal(in); err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, c.cfg.URL+"/api/v10"+path, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Authorization", "Bot "+c.cfg.BotToken)
	return c.send(req, out)
}

func (c *Client) send(req *http.Request, out any) error {
	req.Header.Set("User-Agent", c.userAgent)
	for attempt := 0; ; attempt++ {
		if attempt > 0 {
			body, err := req.GetBody()
			if err != nil {
				return err
			}
			req.Body = body
		}
		wait, err := c.try(req, out)
		if wait == 0 || attempt > 0 || wait > patience {
			return err
		}
		select {
		case <-req.Context().Done():
			return ErrUnavailable
		case <-time.After(wait):
		}
	}
}

// try zwraca czas, po którym warto ponowić, jeśli Discord poprosił o zwolnienie.
func (c *Client) try(req *http.Request, out any) (wait time.Duration, err error) {
	resp, err := c.http.Do(req)
	if err != nil {
		slog.Warn("Discord nie odpowiada", "err", err)
		return 0, ErrUnavailable
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return 0, ErrUnavailable
	}
	switch {
	case resp.StatusCode < 300:
		if out == nil {
			return 0, nil
		}
		if err := json.Unmarshal(raw, out); err != nil {
			return 0, fmt.Errorf("odpowiedź Discorda: %w", err)
		}
		return 0, nil
	case resp.StatusCode == http.StatusTooManyRequests:
		var limited struct {
			RetryAfter float64 `json:"retry_after"` // sekundy
		}
		_ = json.Unmarshal(raw, &limited)
		return max(time.Duration(limited.RetryAfter*float64(time.Second)), 100*time.Millisecond), ErrUnavailable
	case resp.StatusCode == http.StatusForbidden:
		return 0, ErrForbidden
	case resp.StatusCode == http.StatusNotFound:
		return 0, ErrGone
	}
	// Np. 401 to zły token bota: użytkownik nic z tym nie zrobi, więc szczegóły idą do logu.
	slog.Error("Discord odmówił", "method", req.Method, "path", req.URL.Path, "status", resp.StatusCode, "body", truncate(string(raw), 300))
	return 0, ErrUnavailable
}

func truncate(s string, limit int) string {
	runes := []rune(s)
	if len(runes) <= limit {
		return s
	}
	return string(runes[:limit-1]) + "…"
}
