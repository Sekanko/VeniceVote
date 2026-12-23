// Package limit ogranicza tempo i liczbę równoległych działań pojedynczych osób.
package limit

import (
	"context"
	"sync"

	"golang.org/x/time/rate"
)

// sweepFrom: dopiero od tylu osób warto szukać limitów do wyrzucenia.
const sweepFrom = 1000

type PerUser struct {
	rate  rate.Limit
	burst int

	mu      sync.Mutex
	users   map[string]*rate.Limiter
	sweepAt int
}

func New(perSecond float64, burst int) *PerUser {
	return &PerUser{rate: rate.Limit(perSecond), burst: burst, users: map[string]*rate.Limiter{}, sweepAt: sweepFrom}
}

func (l *PerUser) Allow(userID string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	limiter := l.users[userID]
	if limiter == nil {
		if len(l.users) >= l.sweepAt {
			l.sweep()
		}
		limiter = rate.NewLimiter(l.rate, l.burst)
		l.users[userID] = limiter
	}
	return limiter.Allow()
}

// sweep zapomina tylko tych, którzy odzyskali cały limit. Wykorzystane zostają, więc napływ nowych osób
// nikomu ich nie odnawia.
func (l *PerUser) sweep() {
	for id, limiter := range l.users {
		if limiter.Tokens() >= float64(l.burst) {
			delete(l.users, id)
		}
	}
	l.sweepAt = max(sweepFrom, 2*len(l.users))
}

// Slots ogranicza, ile rzeczy naraz robi jedna osoba. Kolejne czekają na swoją kolej.
type Slots struct {
	max int

	mu    sync.Mutex
	users map[string]*slots
}

type slots struct {
	taken chan struct{}
	users int // ile żądań trzyma miejsce albo na nie czeka
}

func NewSlots(most int) *Slots { return &Slots{max: most, users: map[string]*slots{}} }

// Acquire czeka na wolne miejsce, najdłużej do końca ctx. Po udanym zajęciu trzeba wywołać release.
func (s *Slots) Acquire(ctx context.Context, userID string) (release func(), err error) {
	s.mu.Lock()
	mine := s.users[userID]
	if mine == nil {
		mine = &slots{taken: make(chan struct{}, s.max)}
		s.users[userID] = mine
	}
	mine.users++
	s.mu.Unlock()

	leave := func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if mine.users--; mine.users == 0 {
			delete(s.users, userID)
		}
	}
	select {
	case mine.taken <- struct{}{}:
		return func() { <-mine.taken; leave() }, nil
	case <-ctx.Done():
		leave()
		return nil, ctx.Err()
	}
}
