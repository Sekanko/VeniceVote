// Command loadtest gra naraz w wielu pokojach i mierzy, jak równo dociera start koła.
// Wymaga uruchomionego backendu i devauth. Pamięć procesu odczytaj w tym czasie z ps albo docker stats.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"golang.org/x/sync/errgroup"
)

var base = flag.String("url", "http://localhost:4200", "PUBLIC_URL sprawdzanego backendu")

type player struct {
	http *http.Client
	id   string
	conn *websocket.Conn
}

type message struct {
	Type string `json:"type"`
	Poll struct {
		Spin *struct {
			StartAt        int64  `json:"startAt"`
			WinnerOptionID string `json:"winnerOptionId"`
		} `json:"spin"`
	} `json:"poll"`
}

func main() {
	rooms := flag.Int("rooms", 20, "liczba pokoi")
	size := flag.Int("size", 10, "liczba osób w pokoju")
	hold := flag.Duration("hold", 10*time.Second, "jak długo trzymać połączenia po starcie kół")
	flag.Parse()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := run(ctx, *rooms, *size, *hold); err != nil {
		log.Println(err)
		os.Exit(1)
	}
}

func run(ctx context.Context, rooms, size int, hold time.Duration) error {
	players := make([]*player, rooms*size)
	logins, _ := errgroup.WithContext(ctx)
	logins.SetLimit(10)
	for i := range players {
		logins.Go(func() (err error) {
			players[i], err = login(fmt.Sprintf("00000000-0000-4000-8000-%012d", 1000+i))
			return err
		})
	}
	if err := logins.Wait(); err != nil {
		return fmt.Errorf("logowanie: %w", err)
	}
	log.Printf("zalogowano %d osób", len(players))

	delays := make([][]time.Duration, rooms)
	play, ctx := errgroup.WithContext(ctx)
	for r := range rooms {
		play.Go(func() (err error) {
			delays[r], err = room(ctx, players[r*size:(r+1)*size], hold)
			return err
		})
	}
	if err := play.Wait(); err != nil {
		return err
	}
	var all []time.Duration
	var worst time.Duration
	for _, d := range delays {
		slices.Sort(d)
		worst = max(worst, d[len(d)-1]-d[0])
		all = append(all, d...)
	}
	slices.Sort(all)
	log.Printf("start koła dotarł do %d graczy: mediana %v, najwolniej %v; największy rozrzut w pokoju %v",
		len(all), all[len(all)/2].Round(time.Microsecond), all[len(all)-1].Round(time.Microsecond), worst.Round(time.Microsecond))
	return nil
}

// room rozgrywa jedną ankietę. Zwraca czas od ostatniej gotowości do odebrania startu przez każdą osobę.
func room(ctx context.Context, players []*player, hold time.Duration) ([]time.Duration, error) {
	type participant struct {
		UserID string `json:"userId"`
	}
	assigned := make([]participant, len(players))
	for i, p := range players {
		assigned[i].UserID = p.id
	}
	var poll struct {
		ID      string `json:"id"`
		Options []struct {
			ID string `json:"id"`
		} `json:"options"`
	}
	err := players[0].post("/api/polls", map[string]any{
		"title": "Test obciążenia", "participants": assigned,
		"voteRule": map[string]any{"counts": []int{1}, "all": false},
		"options":  []map[string]any{{"label": "Tak", "kind": "basic"}, {"label": "Nie", "kind": "basic"}},
	}, &poll)
	if err != nil {
		return nil, err
	}
	origin, _ := url.Parse(*base)
	for i, p := range players {
		if err := p.post("/api/polls/"+poll.ID+"/vote", map[string]any{"optionIds": []string{poll.Options[i%2].ID}}, nil); err != nil {
			return nil, err
		}
		p.conn, _, err = websocket.Dial(ctx, "ws"+strings.TrimPrefix(*base, "http")+"/api/polls/"+poll.ID+"/room",
			&websocket.DialOptions{HTTPClient: p.http, HTTPHeader: http.Header{"Origin": {origin.String()}}})
		if err != nil {
			return nil, err
		}
		defer p.conn.CloseNow()
		p.conn.SetReadLimit(1 << 20)
		if err := p.wait(ctx, func(m message) bool { return m.Type == "snapshot" }); err != nil {
			return nil, err
		}
	}
	for i, p := range players {
		if err := wsjson.Write(ctx, p.conn, map[string]any{"type": "chat", "body": "Cześć!"}); err != nil {
			return nil, err
		}
		if i > 0 {
			if err := wsjson.Write(ctx, p.conn, map[string]any{"type": "ready", "ready": true}); err != nil {
				return nil, err
			}
		}
	}

	delays := make([]time.Duration, len(players))
	winners := make([]string, len(players))
	started := time.Now()
	receive, receiveCtx := errgroup.WithContext(ctx)
	for i, p := range players {
		receive.Go(func() error {
			return p.wait(receiveCtx, func(m message) bool {
				if m.Poll.Spin == nil {
					return false
				}
				delays[i], winners[i] = time.Since(started), m.Poll.Spin.WinnerOptionID
				return true
			})
		})
	}
	if err := wsjson.Write(ctx, players[0].conn, map[string]any{"type": "ready", "ready": true}); err != nil {
		return nil, err
	}
	if err := receive.Wait(); err != nil {
		return nil, err
	}
	if len(slices.Compact(winners)) != 1 {
		return nil, fmt.Errorf("pokój %s: różni zwycięzcy", poll.ID)
	}
	select {
	case <-time.After(hold):
	case <-ctx.Done():
	}
	return delays, ctx.Err()
}

func (p *player) wait(ctx context.Context, done func(message) bool) error {
	for {
		var m message
		if err := wsjson.Read(ctx, p.conn, &m); err != nil {
			return err
		}
		if done(m) {
			return nil
		}
	}
}

// login przechodzi przez devauth, które przy parametrze user nie pyta o wybór osoby.
func login(id string) (*player, error) {
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, Timeout: 30 * time.Second}
	client.CheckRedirect = func(req *http.Request, _ []*http.Request) error {
		if strings.HasSuffix(req.URL.Path, "/authorize") {
			q := req.URL.Query()
			q.Set("user", id)
			req.URL.RawQuery = q.Encode()
		}
		if req.URL.Path == "/" {
			return http.ErrUseLastResponse // po logowaniu; strony już nie potrzebujemy
		}
		return nil
	}
	resp, err := client.Get(*base + "/api/auth/login?returnTo=/")
	if err != nil {
		return nil, err
	}
	resp.Body.Close()
	p := &player{http: client}
	var me struct {
		ID string `json:"id"`
	}
	if err := p.do(http.MethodGet, "/api/me", nil, &me); err != nil {
		return nil, err
	}
	p.id = me.ID
	// Klient z limitem czasu zerwałby WebSocket.
	p.http = &http.Client{Jar: jar}
	return p, nil
}

func (p *player) post(path string, in, out any) error { return p.do(http.MethodPost, path, in, out) }

func (p *player) do(method, path string, in, out any) error {
	raw, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequest(method, *base+path, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", *base)
	resp, err := p.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("%s %s: %d %s", method, path, resp.StatusCode, body)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(body, out)
}
