package server_test

import (
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Sekanko/VeniceVote/internal/api"
	"github.com/Sekanko/VeniceVote/internal/oidctest"
)

func (a *app) expireChecks() {
	a.t.Helper()
	if _, err := a.st.DB.Exec("UPDATE sessions SET checked_until = 0"); err != nil {
		a.t.Fatal(err)
	}
}

func TestLoginReturnsToTheOriginalPage(t *testing.T) {
	a := newApp(t)
	c := a.browser()
	if got := c.loginVia("/polls/1?x=2", "anna"); got != "/polls/1?x=2" {
		t.Fatalf("powrót na %q", got)
	}
	var me api.User
	c.must(200, "GET", "/api/me", nil, &me)
	if me.Id != "anna" || me.Name != "Anna" {
		t.Fatalf("me = %+v", me)
	}
}

func TestLoginNeverLeavesTheApp(t *testing.T) {
	a := newApp(t)
	for _, evil := range []string{"https://zly.example", "//zly.example", `/\zly.example`, "/api/auth/login", "zly", "javascript:alert(1)"} {
		if got := a.browser().loginVia(evil, "anna"); got != "/" {
			t.Errorf("returnTo=%q prowadzi na %q", evil, got)
		}
	}
}

func TestCallbackNeedsTheSameBrowser(t *testing.T) {
	a := newApp(t)
	victim, attacker := a.browser(), a.browser()
	callback := attacker.redirect(attacker.redirect(a.url+"/api/auth/login") + "&user=bartek")
	if got := victim.redirect(callback); got != "/login?error=expired" {
		t.Fatalf("cudzy callback prowadzi na %q", got)
	}
	victim.must(401, "GET", "/api/me", nil, nil)
}

func TestDeniedLogin(t *testing.T) {
	a := newApp(t)
	c := a.browser()
	authorize, _ := url.Parse(c.redirect(a.url + "/api/auth/login"))
	got := c.redirect(a.url + "/api/auth/callback?error=access_denied&state=" + url.QueryEscape(authorize.Query().Get("state")))
	if got != "/login?error=access_denied" {
		t.Fatalf("odmowa prowadzi na %q", got)
	}
}

func TestSessionTokenIsStoredHashedAndWorksAsBearer(t *testing.T) {
	a := newApp(t)
	c := a.login("anna")
	token := c.cookie("vv_session")
	var stored int
	if err := a.st.DB.QueryRow("SELECT count(*) FROM sessions WHERE token_hash = ? OR instr(refresh_token, ?) > 0", token, token).Scan(&stored); err != nil || stored != 0 {
		t.Fatalf("token jawnie w bazie: %d, %v", stored, err)
	}
	req, _ := http.NewRequest("GET", a.url+"/api/me", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("Bearer: %d", resp.StatusCode)
	}
}

func TestParallelRequestsRefreshOnce(t *testing.T) {
	a := newApp(t)
	c := a.login("anna")
	a.expireChecks()
	var wg sync.WaitGroup
	for range 30 {
		wg.Go(func() {
			if got := c.call("GET", "/api/me", nil, nil); got != 200 {
				t.Errorf("status %d", got)
			}
		})
	}
	wg.Wait()
	if n := a.oidc.Refreshes(); n != 1 {
		t.Fatalf("%d odświeżeń zamiast 1", n)
	}
	a.expireChecks() // zapisany nowy token musi działać następnym razem
	c.must(200, "GET", "/api/me", nil, nil)
}

func TestBlockedAccountIsLoggedOut(t *testing.T) {
	a := newApp(t)
	c := a.login("anna")
	var checkedUntil int64
	if err := a.st.DB.QueryRow("SELECT checked_until FROM sessions").Scan(&checkedUntil); err != nil {
		t.Fatal(err)
	}
	if left := time.Until(time.UnixMilli(checkedUntil)); left > 15*time.Minute {
		t.Fatalf("konto sprawdzane dopiero po %v", left)
	}
	a.oidc.Block("anna")
	a.expireChecks()
	c.must(401, "GET", "/api/me", nil, nil)
}

func TestAuthOutageDoesNotLogOut(t *testing.T) {
	a := newApp(t)
	c := a.login("anna")
	a.oidc.SetDown(true)
	a.expireChecks()
	c.must(200, "GET", "/api/me", nil, nil)
	a.oidc.SetDown(false)
	a.expireChecks()
	c.must(200, "GET", "/api/me", nil, nil)
}

func TestLogout(t *testing.T) {
	a := newApp(t)
	c := a.login("anna")
	token := c.cookie("vv_session")
	var result api.LogoutResult
	c.must(200, "POST", "/api/auth/logout", nil, &result)
	if !strings.Contains(result.LogoutUrl, "/connect/logout?id_token_hint=ey") {
		t.Fatalf("logoutUrl = %q", result.LogoutUrl)
	}
	if c.cookie("vv_session") != "" {
		t.Fatal("ciasteczko zostało")
	}
	req, _ := http.NewRequest("GET", a.url+"/api/me", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, _ := http.DefaultClient.Do(req)
	resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatalf("stary token nadal działa: %d", resp.StatusCode)
	}
}

func TestMutationsFromOtherOriginsAreRefused(t *testing.T) {
	a := newApp(t)
	c := a.login("anna")
	for name, headers := range map[string]map[string]string{
		"obca strona":        {"Origin": "https://zly.example"},
		"sąsiednia domena":   {"Sec-Fetch-Site": "same-site"},
		"obca strona, fetch": {"Sec-Fetch-Site": "cross-site"},
	} {
		req, _ := http.NewRequest("POST", a.url+"/api/auth/logout", nil)
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := c.http.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 403 {
			t.Errorf("%s: status %d", name, resp.StatusCode)
		}
	}
	c.must(200, "GET", "/api/me", nil, nil)
}

func (a *app) deletionClaims(sub, jti string) map[string]any {
	return map[string]any{
		"iss": a.oidc.Issuer, "aud": "venicevote", "sub": sub, "jti": jti, "iat": time.Now().Unix(),
		"events": map[string]any{"https://schemas.sekankodev.pl/secevent/account-deleted": map[string]any{}},
	}
}

func (a *app) notify(token string) int {
	a.t.Helper()
	resp, err := http.Post(a.url+"/api/auth/account-deleted", "application/secevent+jwt", strings.NewReader(token))
	if err != nil {
		a.t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

func TestForgedDeletionEventsAreRefused(t *testing.T) {
	a := newApp(t)
	c := a.login("anna")
	with := func(key string, value any) map[string]any {
		claims := a.deletionClaims("anna", "j1")
		if value == nil {
			delete(claims, key)
		} else {
			claims[key] = value
		}
		return claims
	}
	stranger := oidctest.New("x", "x", "x") // inny klucz
	for name, token := range map[string]string{
		"typ zwykłego JWT": a.oidc.Sign("JWT", a.deletionClaims("anna", "j1")),
		"z nonce":          a.oidc.Sign("secevent+jwt", with("nonce", "n")),
		"bez events":       a.oidc.Sign("secevent+jwt", with("events", nil)),
		"inne zdarzenie":   a.oidc.Sign("secevent+jwt", with("events", map[string]any{"x": 1})),
		"inna aplikacja":   a.oidc.Sign("secevent+jwt", with("aud", "hoi4dle")),
		"inny wystawca":    a.oidc.Sign("secevent+jwt", with("iss", "https://zly.example")),
		"stare":            a.oidc.Sign("secevent+jwt", with("iat", time.Now().Add(-time.Hour).Unix())),
		"bez iat":          a.oidc.Sign("secevent+jwt", with("iat", nil)),
		"bez jti":          a.oidc.Sign("secevent+jwt", with("jti", nil)),
		"cudzy klucz":      stranger.Sign("secevent+jwt", a.deletionClaims("anna", "j1")),
		"śmieci":           "abc",
	} {
		if got := a.notify(token); got != 400 {
			t.Errorf("%s: status %d", name, got)
		}
	}
	c.must(200, "GET", "/api/me", nil, nil)
}

func TestAccountDeletionEndsSessions(t *testing.T) {
	a := newApp(t)
	c := a.login("anna")
	token := a.oidc.Sign("secevent+jwt", a.deletionClaims("anna", "j1"))
	for range 2 { // powtórka też dostaje 202
		if got := a.notify(token); got != 202 {
			t.Fatalf("status %d", got)
		}
	}
	c.must(401, "GET", "/api/me", nil, nil)
}
