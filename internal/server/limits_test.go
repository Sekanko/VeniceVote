package server_test

import (
	"fmt"
	"strings"
	"sync"
	"testing"
)

// Jedno konto zajmowało kiedyś całą pamięć serwera, prosząc naraz o wiele list dużych szablonów.
func TestFloodOfReadsIsLimitedPerPerson(t *testing.T) {
	a := newApp(t)
	anna, bartek := a.login("anna"), a.login("bartek")
	refused := 0
	for range 130 {
		if anna.call("GET", "/api/me", nil, nil) == 429 {
			refused++
		}
	}
	if refused == 0 {
		t.Error("130 odczytów pod rząd przeszło bez ograniczeń")
	}
	bartek.must(200, "GET", "/api/me", nil, nil)
}

func TestParallelTemplateListsWaitForTheirTurn(t *testing.T) {
	a := newApp(t)
	anna := a.login("anna")
	options := make([]map[string]any, 30)
	for i := range options {
		options[i] = map[string]any{"label": fmt.Sprint(strings.Repeat("🎡", 70), i), "kind": "basic"}
	}
	for i := range 20 {
		anna.must(201, "POST", "/api/templates", map[string]any{"name": fmt.Sprint(i), "config": map[string]any{
			"title": "", "options": options, "voteRule": map[string]any{"counts": []int{1}, "all": false}, "participants": []any{}, "public": false,
		}}, nil)
	}
	var all sync.WaitGroup
	for range 30 {
		all.Go(func() {
			var templates []map[string]any
			if status := anna.call("GET", "/api/templates", nil, &templates); status != 200 || len(templates) != 20 {
				t.Errorf("lista szablonów: status %d, %d pozycji", status, len(templates))
			}
		})
	}
	all.Wait()
}
