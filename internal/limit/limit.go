// Package limit ogranicza tempo działań pojedynczych osób.
package limit

import (
	"sync"

	"golang.org/x/time/rate"
)

type PerUser struct {
	rate  rate.Limit
	burst int

	mu    sync.Mutex
	users map[string]*rate.Limiter
}

func New(perSecond float64, burst int) *PerUser {
	return &PerUser{rate: rate.Limit(perSecond), burst: burst, users: map[string]*rate.Limiter{}}
}

func (l *PerUser) Allow(userID string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	limiter := l.users[userID]
	if limiter == nil {
		if len(l.users) >= 1000 { // nie rośnij bez końca; w najgorszym razie ktoś dostanie świeży limit
			clear(l.users)
		}
		limiter = rate.NewLimiter(l.rate, l.burst)
		l.users[userID] = limiter
	}
	return limiter.Allow()
}
