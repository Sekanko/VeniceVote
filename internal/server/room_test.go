package server_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/getkin/kin-openapi/openapi3"

	"github.com/Sekanko/VeniceVote/internal/api"
	"github.com/Sekanko/VeniceVote/internal/server"
)

// serverMessage to schemat z kontraktu; sprawdzamy nim każdą odebraną wiadomość.
var serverMessage = sync.OnceValue(func() *openapi3.Schema {
	doc, err := openapi3.NewLoader().LoadFromFile("../../api/openapi.yaml")
	if err != nil {
		panic(err)
	}
	return doc.Components.Schemas["ServerMessage"].Value
})

type message struct {
	Type       string
	Poll       api.Poll
	Seats      []api.Seat
	Messages   []api.ChatMessage
	Message    json.RawMessage
	Code       string
	ClientTime float64
	ServerTime int64
}

type socket struct {
	t      *testing.T
	ws     *websocket.Conn
	in     chan message
	closed chan error
}

func (c *client) dial(pollID string, headers http.Header) (*websocket.Conn, *http.Response, error) {
	return websocket.Dial(c.t.Context(), strings.Replace(c.url, "http", "ws", 1)+"/api/polls/"+pollID+"/room",
		&websocket.DialOptions{HTTPClient: c.http, HTTPHeader: headers})
}

func (c *client) join(pollID string) *socket {
	c.t.Helper()
	ws, _, err := c.dial(pollID, nil)
	if err != nil {
		c.t.Fatal(err)
	}
	ws.SetReadLimit(1 << 20)
	s := &socket{t: c.t, ws: ws, in: make(chan message, 1000), closed: make(chan error, 1)}
	c.t.Cleanup(func() { ws.CloseNow() })
	seated := make(chan struct{}) // połączenie otwiera się, zanim serwer przydzieli miejsce
	sit := sync.OnceFunc(func() { close(seated) })
	go func() {
		defer sit()
		for {
			_, raw, err := ws.Read(context.Background())
			if err != nil {
				s.closed <- err
				return
			}
			var value any
			_ = json.Unmarshal(raw, &value)
			if err := serverMessage().VisitJSON(value); err != nil {
				c.t.Errorf("wiadomość niezgodna z kontraktem: %v\n%s", err, raw)
			}
			var m message
			if err := json.Unmarshal(raw, &m); err != nil {
				c.t.Errorf("%v: %s", err, raw)
			}
			s.in <- m
			sit()
		}
	}()
	<-seated
	return s
}

func (s *socket) send(v any) {
	s.t.Helper()
	raw, _ := json.Marshal(v)
	if err := s.ws.Write(s.t.Context(), websocket.MessageText, raw); err != nil {
		s.t.Fatal(err)
	}
}

func (s *socket) ready() { s.t.Helper(); s.send(map[string]any{"type": "ready", "ready": true}) }

func (s *socket) next(what string, match func(message) bool) message {
	s.t.Helper()
	timeout := time.After(5 * time.Second)
	for {
		select {
		case m := <-s.in:
			if match(m) {
				return m
			}
		case <-timeout:
			s.t.Fatalf("brak wiadomości: %s", what)
		}
	}
}

func hasSpin(m message) bool { return m.Poll.Spin != nil }

func (s *socket) spin() api.Spin { s.t.Helper(); return *s.next("start koła", hasSpin).Poll.Spin }

func (s *socket) noSpin(during time.Duration) {
	s.t.Helper()
	timeout := time.After(during)
	for {
		select {
		case m := <-s.in:
			if hasSpin(m) {
				s.t.Fatal("koło ruszyło za wcześnie")
			}
		case <-timeout:
			return
		}
	}
}

// ballot tworzy ankietę Anny i oddaje głosy podanych osób.
func (a *app) ballot(assigned []string, voters ...*client) (*client, api.Poll) {
	a.t.Helper()
	anna := voters[0]
	poll := anna.create(dinner(assigned...))
	for i, v := range voters {
		if got := v.vote(poll, i); got != 200 {
			a.t.Fatalf("głos %s: %d", v.id, got)
		}
	}
	return anna, poll
}

const short = 150 * time.Millisecond

func TestWheelWaitsForMissingVotesUntilTheOwnerCloses(t *testing.T) {
	a := newApp(t)
	voters := []*client{a.login("anna"), a.login("bartek"), a.login("celina")}
	a.login("dawid")
	a.login("ewa")
	anna, poll := a.ballot([]string{"anna", "bartek", "celina", "dawid", "ewa"}, voters...)
	var sockets []*socket
	for _, v := range voters {
		s := v.join(poll.Id)
		s.ready()
		sockets = append(sockets, s)
	}
	sockets[0].noSpin(short) // 3 z 5 głosów
	anna.must(200, "POST", "/api/polls/"+poll.Id+"/close", nil, nil)

	first := sockets[0].spin()
	for _, s := range sockets[1:] {
		if got := s.spin(); fmt.Sprint(got) != fmt.Sprint(first) {
			t.Fatalf("różne koła:\n%+v\n%+v", got, first)
		}
	}
	if left := time.Until(time.UnixMilli(first.StartAt)); left < 2*time.Second || left > 3*time.Second {
		t.Fatalf("start za %v", left)
	}
	if len(first.Slices) != 3 || first.Slices[0].Weight < 0.333 || first.Slices[0].Weight > 0.334 {
		t.Fatalf("wycinki %+v", first.Slices)
	}

	// Kto dołączy później, dostaje to samo koło, a lista pokaże wynik dopiero po jego zatrzymaniu.
	late := voters[1].join(poll.Id).next("snapshot", func(m message) bool { return m.Type == "snapshot" })
	if fmt.Sprint(*late.Poll.Spin) != fmt.Sprint(first) || late.Poll.Status != api.Finished {
		t.Fatalf("spóźniony widzi %+v", late.Poll)
	}
	var page api.PollPage
	anna.must(200, "GET", "/api/polls?scope=owned", nil, &page)
	if page.Items[0].Winner != nil {
		t.Fatal("wynik zdradzony przed zatrzymaniem koła")
	}
}

func TestOwnerForcesTheWheel(t *testing.T) {
	a := newApp(t)
	anna, bartek := a.login("anna"), a.login("bartek")
	a.login("celina")
	poll := anna.create(dinner("anna", "bartek", "celina"))
	path := "/api/polls/" + poll.Id + "/spin"
	anna.must(409, "POST", path, nil, nil) // nikt nie zagłosował
	anna.vote(poll, 0)
	bartek.vote(poll, 1)
	owner, player := anna.join(poll.Id), bartek.join(poll.Id)
	bartek.must(403, "POST", path, nil, nil)
	owner.noSpin(short)

	anna.must(200, "POST", path, nil, nil) // Celina nie zagłosowała, nikt nie jest gotowy
	first, second := owner.spin(), player.spin()
	if fmt.Sprint(first) != fmt.Sprint(second) {
		t.Fatalf("różne koła:\n%+v\n%+v", first, second)
	}
	if len(first.Slices) != 2 {
		t.Fatalf("wycinki %+v", first.Slices)
	}
	anna.must(409, "POST", path, nil, nil) // jedno losowanie na ankietę
	if got := a.login("celina").vote(poll, 0); got != 409 {
		t.Fatalf("głos po losowaniu: %d", got)
	}
}

func TestOwnerForcesTheWheelAfterClosing(t *testing.T) {
	a := newApp(t)
	a.login("bartek")
	anna, poll := a.ballot([]string{"anna", "bartek"}, a.login("anna"))
	anna.must(200, "POST", "/api/polls/"+poll.Id+"/close", nil, nil)
	room := anna.join(poll.Id)
	room.noSpin(short) // Anna nie jest gotowa
	anna.must(200, "POST", "/api/polls/"+poll.Id+"/spin", nil, nil)
	room.spin()
}

func TestLastVoterIsAwaited(t *testing.T) {
	a := newApp(t)
	anna, bartek := a.login("anna"), a.login("bartek")
	poll := anna.create(dinner("anna", "bartek"))
	anna.vote(poll, 0)
	waiting := anna.join(poll.Id)
	waiting.ready()
	bartek.vote(poll, 1) // komplet głosów, ale Bartek dopiero idzie do pokoju
	waiting.noSpin(short)
	arrived := bartek.join(poll.Id)
	arrived.next("snapshot", func(m message) bool { return m.Type == "snapshot" })
	waiting.noSpin(short)
	arrived.ready()
	waiting.spin()
}

func TestVoterWhoNeverArrivesDoesNotBlock(t *testing.T) {
	a := newApp(t)
	anna, bartek := a.login("anna"), a.login("bartek")
	poll := anna.create(dinner("anna", "bartek"))
	anna.vote(poll, 0)
	waiting := anna.join(poll.Id)
	waiting.ready()
	bartek.vote(poll, 1)
	waiting.noSpin(server.TestArrivalGrace / 2)
	waiting.spin()
}

func TestReloadDoesNotStartTheWheelButLeavingDoes(t *testing.T) {
	a := newApp(t)
	bartek := a.login("bartek")
	_, poll := a.ballot([]string{"anna", "bartek"}, a.login("anna"), bartek)
	waiting := a.login("anna").join(poll.Id)
	hesitant := bartek.join(poll.Id)
	hesitant.next("snapshot", func(m message) bool { return m.Type == "snapshot" })
	waiting.ready()

	hesitant.ws.CloseNow() // odświeżenie strony
	waiting.noSpin(server.TestReturnGrace / 2)
	hesitant = bartek.join(poll.Id)
	waiting.noSpin(server.TestReturnGrace * 2)

	hesitant.ws.CloseNow() // wyjście na dobre
	waiting.spin()
}

func TestConditionsMetDuringAReloadStartTheWheel(t *testing.T) {
	a := newApp(t)
	anna := a.login("anna")
	a.login("bartek")
	_, poll := a.ballot([]string{"anna", "bartek"}, anna)
	first := anna.join(poll.Id)
	first.ready()
	first.next("gotowość", func(m message) bool { return m.Type == "presence" && m.Seats[0].Ready })
	first.ws.CloseNow()
	<-first.closed
	anna.must(200, "POST", "/api/polls/"+poll.Id+"/close", nil, nil)
	anna.join(poll.Id).spin()
}

func TestRepeatedVoteDoesNotHoldASeat(t *testing.T) {
	a := newApp(t)
	anna, bartek := a.login("anna"), a.login("bartek")
	_, poll := a.ballot([]string{"anna", "bartek"}, anna, bartek)
	room := anna.join(poll.Id)
	if got := bartek.vote(poll, 0); got != 409 {
		t.Fatal(got)
	}
	start := time.Now()
	room.ready()
	room.spin()
	if waited := time.Since(start); waited > server.TestArrivalGrace/2 {
		t.Fatalf("koło czekało %v na osobę, której nie ma", waited)
	}
}

func TestSlowAuthDoesNotDelayTheRoom(t *testing.T) {
	a := newApp(t)
	anna := a.login("anna")
	_, poll := a.ballot([]string{"anna"}, anna)
	room := anna.join(poll.Id)
	release := a.oidc.Hang()
	defer release()
	a.expireChecks()
	time.Sleep(200 * time.Millisecond) // sprawdzanie sesji (co 100 ms) już czeka na odpowiedź
	start := time.Now()
	room.send(map[string]any{"type": "ping", "clientTime": 1})
	room.next("pong", func(m message) bool { return m.Type == "pong" })
	if waited := time.Since(start); waited > time.Second {
		t.Fatalf("pong po %v", waited)
	}
}

func TestConnectionsPerPersonAreLimited(t *testing.T) {
	a := newApp(t)
	anna := a.login("anna")
	_, poll := a.ballot([]string{"anna"}, anna)
	var last *socket
	for range 10 {
		last = anna.join(poll.Id)
	}
	extra := anna.join(poll.Id)
	if code := extra.closeCode(); code != 4403 {
		t.Fatalf("jedenaste połączenie: %d", code)
	}
	last.ws.CloseNow()
	for range 50 { // zwolnione miejsce wraca do puli
		time.Sleep(20 * time.Millisecond)
		again := anna.join(poll.Id)
		select {
		case <-again.closed:
		case <-again.in:
			return
		}
	}
	t.Fatal("limit nie zwalnia miejsc")
}

func TestReadinessCanBeWithdrawn(t *testing.T) {
	a := newApp(t)
	anna, bartek := a.login("anna"), a.login("bartek")
	_, poll := a.ballot([]string{"anna", "bartek"}, anna, bartek)
	one, two := anna.join(poll.Id), bartek.join(poll.Id)
	annaReady := func(want bool) func(message) bool {
		return func(m message) bool { return m.Type == "presence" && len(m.Seats) == 2 && m.Seats[0].Ready == want }
	}
	one.ready()
	two.next("gotowość", annaReady(true))
	one.send(map[string]any{"type": "ready", "ready": false})
	two.next("wycofana gotowość", annaReady(false))
	two.ready()
	two.noSpin(short)
	one.ready()
	two.spin()
}

func TestSpectatingOwnerDoesNotBlock(t *testing.T) {
	a := newApp(t)
	anna, bartek := a.login("anna"), a.login("bartek")
	poll := anna.create(dinner("bartek"))
	owner := anna.join(poll.Id)
	owner.ready() // widz nie ma czego potwierdzać i sam koła nie uruchomi
	bartek.vote(poll, 0)
	owner.noSpin(short)
	bartek.join(poll.Id).ready()
	owner.spin()
}

func TestSimultaneousReadinessSpinsOnce(t *testing.T) {
	a := newApp(t)
	voters := []*client{a.login("anna"), a.login("bartek"), a.login("celina"), a.login("dawid"), a.login("ewa")}
	_, poll := a.ballot([]string{"anna", "bartek", "celina", "dawid", "ewa"}, voters...)
	var sockets []*socket
	for _, v := range voters {
		sockets = append(sockets, v.join(poll.Id), v.join(poll.Id)) // po dwie karty
	}
	var wg sync.WaitGroup
	for _, s := range sockets {
		wg.Go(s.ready)
	}
	wg.Wait()
	for _, s := range sockets {
		s.spin()
		s.noSpin(short / 3) // drugiego startu nie ma
	}
}

func TestRoomEntry(t *testing.T) {
	a := newApp(t)
	anna, bartek := a.login("anna"), a.login("bartek")
	poll := anna.create(dinner("anna", "bartek"))
	anna.vote(poll, 0)
	for name, try := range map[string]struct {
		who     *client
		headers http.Header
		want    int
	}{
		"przed głosem": {bartek, nil, 403},
		"obcy":         {a.login("dawid"), nil, 404},
		"bez sesji":    {a.browser(), nil, 401},
		"obcy Origin":  {anna, http.Header{"Origin": {"https://zly.example"}}, 403},
	} {
		ws, resp, err := try.who.dial(poll.Id, try.headers)
		if err == nil {
			ws.CloseNow()
			t.Errorf("%s: wpuszczony", name)
		} else if resp == nil || resp.StatusCode != try.want {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestChat(t *testing.T) {
	a := newApp(t)
	anna, bartek := a.login("anna"), a.login("bartek")
	_, poll := a.ballot([]string{"anna", "bartek"}, anna, bartek)
	one, two := anna.join(poll.Id), bartek.join(poll.Id)
	chat := func(body string) { one.send(map[string]any{"type": "chat", "body": body}) }
	isChat := func(m message) bool { return m.Type == "chat" }
	isError := func(m message) bool { return m.Type == "error" }

	chat("  Ciao, <b>ragazzi</b>!  ")
	var got api.ChatMessage
	if err := json.Unmarshal(two.next("czat", isChat).Message, &got); err != nil {
		t.Fatal(err)
	}
	if got.Body != "Ciao, <b>ragazzi</b>!" || got.Author.Id != "anna" {
		t.Fatalf("%+v", got)
	}
	chat("   ")
	one.next("błąd pustej wiadomości", isError)
	chat(strings.Repeat("ż", 501))
	one.next("błąd długiej wiadomości", isError)
	for i := range 6 {
		chat(fmt.Sprint(i))
	}
	if m := one.next("limit", isError); m.Code != "too_many_requests" {
		t.Fatal(m.Code)
	}

	history := anna.join(poll.Id).next("snapshot", func(m message) bool { return m.Type == "snapshot" }).Messages
	if len(history) != 5 || history[0].Body != got.Body || history[4].Body != "3" {
		t.Fatalf("historia: %+v", history)
	}
}

func TestClockSync(t *testing.T) {
	a := newApp(t)
	anna := a.login("anna")
	_, poll := a.ballot([]string{"anna"}, anna)
	s := anna.join(poll.Id)
	s.send(map[string]any{"type": "ping", "clientTime": 12.5})
	pong := s.next("pong", func(m message) bool { return m.Type == "pong" })
	if pong.ClientTime != 12.5 || time.Since(time.UnixMilli(pong.ServerTime)).Abs() > time.Second {
		t.Fatalf("%+v", pong)
	}
}

func (s *socket) closeCode() websocket.StatusCode {
	s.t.Helper()
	select {
	case err := <-s.closed:
		var ce websocket.CloseError
		if !errors.As(err, &ce) {
			s.t.Fatalf("zerwane bez kodu: %v", err)
		}
		return ce.Code
	case <-time.After(5 * time.Second):
		s.t.Fatal("połączenie nadal otwarte")
		return 0
	}
}

func TestLostSessionClosesTheRoom(t *testing.T) {
	a := newApp(t)
	anna := a.login("anna")
	_, poll := a.ballot([]string{"anna"}, anna)
	s := anna.join(poll.Id)
	anna.must(200, "POST", "/api/auth/logout", nil, nil)
	if got := s.closeCode(); got != 4401 {
		t.Fatalf("kod %d", got)
	}
}

func TestDeletedOwnerClosesTheRoom(t *testing.T) {
	a := newApp(t)
	anna, bartek := a.login("anna"), a.login("bartek")
	_, poll := a.ballot([]string{"anna", "bartek"}, anna, bartek)
	s := bartek.join(poll.Id)
	s.next("snapshot", func(m message) bool { return m.Type == "snapshot" })
	a.notify(a.oidc.Sign("secevent+jwt", a.deletionClaims("anna", "j")))
	if got := s.closeCode(); got != 4403 {
		t.Fatalf("kod %d", got)
	}
}

func TestDeletedPlayerNoLongerBlocks(t *testing.T) {
	a := newApp(t)
	anna, bartek := a.login("anna"), a.login("bartek")
	a.login("celina")
	poll := anna.create(dinner("anna", "bartek", "celina"))
	anna.vote(poll, 0)
	bartek.vote(poll, 0)
	s := anna.join(poll.Id)
	s.ready()
	s.noSpin(short)
	a.notify(a.oidc.Sign("secevent+jwt", a.deletionClaims("celina", "j")))
	s.spin()
}

func TestCancelReachesTheRoom(t *testing.T) {
	a := newApp(t)
	anna := a.login("anna")
	_, poll := a.ballot([]string{"anna"}, anna)
	s := anna.join(poll.Id)
	anna.must(200, "POST", "/api/polls/"+poll.Id+"/cancel", nil, nil)
	s.next("anulowanie", func(m message) bool { return m.Type == "poll" && m.Poll.Status == api.Cancelled })
	s.ready()
	s.noSpin(short)
}

func TestWinnerIsOnTheWheel(t *testing.T) {
	a := newApp(t)
	anna := a.login("anna")
	in := dinner("anna")
	in.Options = append(in.Options, special("Los", 10))
	poll := anna.create(in)
	anna.vote(poll, 0)
	s := anna.join(poll.Id)
	s.ready()
	spin := s.spin()
	if len(spin.Slices) != 2 || spin.Slices[0].Weight != 0.9 || spin.Slices[1].Weight != 0.1 {
		t.Fatalf("%+v", spin.Slices)
	}
	if !slices.ContainsFunc(spin.Slices, func(x api.Slice) bool { return x.OptionId == spin.WinnerOptionId }) {
		t.Fatal("zwycięzcy nie ma na kole")
	}
}
