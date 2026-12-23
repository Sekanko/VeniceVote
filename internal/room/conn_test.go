package room

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func waiting(all *atomic.Int64) (*conn, context.Context) {
	ctx, cancel := context.WithCancel(context.Background())
	return &conn{out: make(chan []byte, outbox), cancel: cancel, all: all}, ctx
}

func TestCardThatFallsBehindIsDropped(t *testing.T) {
	var all atomic.Int64
	c, ctx := waiting(&all)
	c.enqueue(make([]byte, maxPending+1)) // stan pokoju wchodzi zawsze, choćby był wielki
	if ctx.Err() != nil {
		t.Fatal("pierwsza wiadomość rozłączyła kartę")
	}
	c.enqueue([]byte("x"))
	if ctx.Err() == nil {
		t.Fatal("karta z zaległościami nadal zbiera dane")
	}
	if c.pending.Load() != maxPending+1 || all.Load() != maxPending+1 {
		t.Errorf("odrzucona wiadomość została w rachunku: %d, %d", c.pending.Load(), all.Load())
	}
}

func TestSharedLimitDropsOnlyThoseBehind(t *testing.T) {
	var all atomic.Int64
	slow, slowCtx := waiting(&all)
	slow.enqueue([]byte("x"))
	all.Add(maxAllPending)
	quick, quickCtx := waiting(&all)
	quick.enqueue([]byte("x"))
	slow.enqueue([]byte("x"))
	if quickCtx.Err() != nil || slowCtx.Err() == nil {
		t.Errorf("rozłączona sprawna: %v, rozłączona z zaległościami: %v", quickCtx.Err() != nil, slowCtx.Err() != nil)
	}

	all.Add(hardAllPending - maxAllPending)
	next, nextCtx := waiting(&all)
	next.enqueue([]byte("x"))
	if nextCtx.Err() == nil {
		t.Error("twardy limit przepuścił kolejną kartę")
	}
}

func TestSentMessagesLeaveTheAccount(t *testing.T) {
	var all atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		c := &conn{ws: ws, out: make(chan []byte, outbox), cancel: cancel, all: &all}
		for range 10 {
			c.enqueue([]byte("wiadomość"))
		}
		c.write(ctx)
	}))
	defer server.Close()
	ws, _, err := websocket.Dial(t.Context(), "ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	for range 10 {
		if _, _, err := ws.Read(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	for range 100 {
		if all.Load() == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Errorf("po wysłaniu wszystkiego w rachunku zostało %d bajtów", all.Load())
}
