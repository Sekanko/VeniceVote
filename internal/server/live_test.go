package server_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/Sekanko/VeniceVote/internal/api"
)

func (c *client) dialLive(headers http.Header) (*websocket.Conn, *http.Response, error) {
	return websocket.Dial(c.t.Context(), strings.Replace(c.url, "http", "ws", 1)+"/api/live",
		&websocket.DialOptions{HTTPClient: c.http, HTTPHeader: headers})
}

// live łączy się i odbiera pierwszy sygnał, który przychodzi zawsze.
func (c *client) live() chan string {
	c.t.Helper()
	ws, _, err := c.dialLive(nil)
	if err != nil {
		c.t.Fatal(err)
	}
	c.t.Cleanup(func() { ws.CloseNow() })
	notices := make(chan string, 100)
	go func() {
		defer close(notices)
		for {
			_, raw, err := ws.Read(context.Background())
			if err != nil {
				return
			}
			notices <- strings.TrimSpace(string(raw))
		}
	}()
	c.expectNotice(notices, "po połączeniu")
	return notices
}

func (c *client) expectNotice(notices chan string, when string) {
	c.t.Helper()
	select {
	case got := <-notices:
		if got != `{"type":"polls"}` {
			c.t.Fatalf("%s: %q", when, got)
		}
	case <-time.After(5 * time.Second):
		c.t.Fatalf("%s: brak sygnału", when)
	}
}

func (c *client) expectSilence(notices chan string, when string) {
	c.t.Helper()
	select {
	case got, open := <-notices:
		c.t.Fatalf("%s: niepotrzebny sygnał %q (otwarte: %v)", when, got, open)
	case <-time.After(1500 * time.Millisecond): // dłużej niż noticePause
	}
}

func TestLiveInvitations(t *testing.T) {
	a := newApp(t)
	anna, bartek, celina := a.login("anna"), a.login("bartek"), a.login("celina")
	invited, bystander := bartek.live(), celina.live()

	input := dinner("bartek")
	var poll api.Poll
	anna.must(http.StatusCreated, "POST", "/api/polls", input, &poll)
	bartek.expectNotice(invited, "zaproszenie")

	anna.must(http.StatusOK, "PUT", "/api/polls/"+poll.Id, dinner("celina"), nil)
	bartek.expectNotice(invited, "cofnięte zaproszenie")
	celina.expectNotice(bystander, "zaproszenie po zmianie ankiety")

	celina.must(http.StatusNoContent, "POST", "/api/polls/"+poll.Id+"/decline", nil, nil)
	celina.expectNotice(bystander, "odrzucenie w innej karcie")
	bartek.expectSilence(invited, "cudze odrzucenie")
}

func TestLiveIsPaced(t *testing.T) {
	a := newApp(t)
	anna, bartek := a.login("anna"), a.login("bartek")
	notices := bartek.live()
	var poll api.Poll
	anna.must(http.StatusCreated, "POST", "/api/polls", dinner("bartek"), &poll)
	for range 30 {
		anna.must(http.StatusOK, "PUT", "/api/polls/"+poll.Id, dinner("bartek"), nil)
	}
	time.Sleep(1500 * time.Millisecond)
	if got := len(notices); got < 1 || got > 5 {
		t.Fatalf("31 zmian dało %d sygnałów", got)
	}
}

func TestLiveLimits(t *testing.T) {
	a := newApp(t)
	if _, resp, err := a.browser().dialLive(nil); err == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("bez sesji: %v %v", resp, err)
	}
	anna := a.login("anna")
	if _, resp, err := anna.dialLive(http.Header{"Origin": {"https://zly.example"}}); err == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("obcy Origin: %v %v", resp, err)
	}
	var first *websocket.Conn
	for range 10 {
		ws, _, err := anna.dialLive(nil)
		if err != nil {
			t.Fatal(err)
		}
		defer ws.CloseNow()
		first = ws
	}
	if _, resp, err := anna.dialLive(nil); err == nil || resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("jedenasta karta: %v %v", resp, err)
	}
	first.CloseNow()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if ws, _, err := anna.dialLive(nil); err == nil {
			ws.CloseNow()
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("zamknięta karta nie zwolniła miejsca")
		}
	}
}
