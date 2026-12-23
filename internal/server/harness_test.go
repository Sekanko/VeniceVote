package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Sekanko/VeniceVote/internal/config"
	"github.com/Sekanko/VeniceVote/internal/discordtest"
	"github.com/Sekanko/VeniceVote/internal/oidctest"
	"github.com/Sekanko/VeniceVote/internal/server"
	"github.com/Sekanko/VeniceVote/internal/store"
)

// app to cały backend na prawdziwym porcie, z bazą w pliku i zastępczym SekankoAuth.
type app struct {
	t       *testing.T
	url     string
	oidc    *oidctest.Server
	discord *discordtest.Server
	mails   *mailbox
	st      *store.Store
}

func newApp(t *testing.T) *app {
	t.Helper()
	t.Parallel()
	provider := httptest.NewUnstartedServer(nil)
	provider.Start()
	t.Cleanup(provider.Close)
	oidc := oidctest.New(provider.URL, "venicevote", "tajne",
		oidctest.User{ID: "anna", Name: "Anna", Picture: "https://cdn.discordapp.com/avatars/1/a.png"},
		oidctest.User{ID: "bartek", Name: "Bartek", Picture: "https://zly.example/x.png"},
		oidctest.User{ID: "celina", Name: "Żaneta"}, oidctest.User{ID: "dawid", Name: "Dawid"},
		oidctest.User{ID: "ewa", Name: "Ewa"}, oidctest.User{ID: "doge", Name: "Marco", Admin: true})
	provider.Config.Handler = oidc
	discord := discordtest.New("bot", "sekret", "token")
	discordURL := httptest.NewServer(discord)
	t.Cleanup(discordURL.Close)

	mails := newMailbox(t)
	st, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	backend := httptest.NewUnstartedServer(nil)
	backend.Start()
	handler, err := server.New(ctx, config.Config{
		PublicURL: backend.URL, Issuer: provider.URL, ClientID: "venicevote", ClientSecret: "tajne",
		SecretKey: bytes.Repeat([]byte{7}, 32),
		Mail:      config.Mail{Host: "127.0.0.1", Port: mails.port, From: "VeniceVote <no-reply@example.pl>", Contact: "kontakt@example.pl"},
		Discord:   config.Discord{URL: discordURL.URL, ClientID: "bot", ClientSecret: "sekret", BotToken: "token"},
	}, st)
	if err != nil {
		t.Fatal(err)
	}
	backend.Config.Handler = handler
	t.Cleanup(func() { cancel(); backend.Close(); st.Close() })
	return &app{t: t, url: backend.URL, oidc: oidc, discord: discord, mails: mails, st: st}
}

// client to jedna przeglądarka: ma własne ciasteczka i nie podąża sama za przekierowaniami.
type client struct {
	*app
	http *http.Client
	id   string
}

func (a *app) browser() *client {
	jar, _ := cookiejar.New(nil)
	return &client{app: a, http: &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}}
}

func (a *app) login(userID string) *client {
	a.t.Helper()
	c := a.browser()
	c.id = userID
	if got := c.loginVia("/", userID); got != "/" {
		a.t.Fatalf("po logowaniu przekierowanie na %q", got)
	}
	return c
}

// loginVia przechodzi logowanie i zwraca adres, na który trafia użytkownik.
func (c *client) loginVia(returnTo, userID string) string {
	c.t.Helper()
	authorize := c.redirect(c.url + "/api/auth/login?returnTo=" + url.QueryEscape(returnTo))
	callback := c.redirect(authorize + "&user=" + userID)
	return c.redirect(callback)
}

func (c *client) redirect(target string) string {
	c.t.Helper()
	resp, err := c.http.Get(target)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		body, _ := io.ReadAll(resp.Body)
		c.t.Fatalf("GET %s: status %d zamiast 302: %s", target, resp.StatusCode, body)
	}
	return resp.Header.Get("Location")
}

// call wysyła JSON i zwraca status; udaną odpowiedź wpisuje do out.
func (c *client) call(method, path string, in, out any) int {
	c.t.Helper()
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			c.t.Fatal(err)
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, c.url+path, body)
	if err != nil {
		c.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if out != nil && resp.StatusCode < 300 {
		if err := json.Unmarshal(raw, out); err != nil {
			c.t.Fatalf("%s %s: %v: %s", method, path, err, raw)
		}
	} else if resp.StatusCode >= 500 {
		c.t.Logf("%s %s: %d %s", method, path, resp.StatusCode, raw)
	}
	return resp.StatusCode
}

func (c *client) must(want int, method, path string, in, out any) {
	c.t.Helper()
	if got := c.call(method, path, in, out); got != want {
		c.t.Fatalf("%s %s: status %d, oczekiwano %d", method, path, got, want)
	}
}

func (c *client) cookie(name string) string {
	u, _ := url.Parse(c.url)
	for _, cookie := range c.http.Jar.Cookies(u) {
		if strings.HasSuffix(cookie.Name, name) {
			return cookie.Value
		}
	}
	return ""
}
