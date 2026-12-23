package limit

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

func TestCrowdDoesNotRenewAUsedLimit(t *testing.T) {
	l := New(0.001, 1)
	if !l.Allow("anna") || l.Allow("anna") {
		t.Fatal("limit jednej osoby nie działa")
	}
	for i := range 3 * sweepFrom {
		l.Allow(fmt.Sprint(i))
	}
	if l.Allow("anna") {
		t.Error("napływ innych osób odnowił wykorzystany limit")
	}
}

func TestRecoveredLimitsAreForgotten(t *testing.T) {
	l := New(1e9, 1) // odnawia się natychmiast
	for i := range 5 * sweepFrom {
		l.Allow(fmt.Sprint(i))
	}
	if len(l.users) > sweepFrom {
		t.Errorf("w pamięci zostało %d limitów", len(l.users))
	}
}

func TestSlots(t *testing.T) {
	s := NewSlots(1)
	release, err := s.Acquire(t.Context(), "anna")
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.Acquire(t.Context(), "bartek")
	if err != nil {
		t.Fatal("inna osoba czeka na cudze miejsce")
	}
	other()

	short, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if _, err := s.Acquire(short, "anna"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("drugie miejsce tej samej osoby: %v", err)
	}

	waiting := make(chan func())
	go func() {
		r, _ := s.Acquire(t.Context(), "anna")
		waiting <- r
	}()
	release()
	(<-waiting)()
	if len(s.users) != 0 {
		t.Errorf("puste wpisy zostały: %v", s.users)
	}
}
