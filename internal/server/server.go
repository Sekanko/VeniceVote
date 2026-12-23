// Package server składa wszystkie części aplikacji w jeden http.Handler.
package server

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/Sekanko/VeniceVote/internal/announce"
	"github.com/Sekanko/VeniceVote/internal/apperr"
	"github.com/Sekanko/VeniceVote/internal/auth"
	"github.com/Sekanko/VeniceVote/internal/config"
	"github.com/Sekanko/VeniceVote/internal/limit"
	"github.com/Sekanko/VeniceVote/internal/mail"
	"github.com/Sekanko/VeniceVote/internal/moderation"
	"github.com/Sekanko/VeniceVote/internal/polls"
	"github.com/Sekanko/VeniceVote/internal/room"
	"github.com/Sekanko/VeniceVote/internal/store"
)

// tuneHub skraca w testach czasy oczekiwania w pokoju.
var tuneHub = func(*room.Hub) {}

// tuneAnnounce skraca w testach czekanie na wysłanie wyniku.
var tuneAnnounce = func(*announce.Service) {}

// New buduje aplikację. Zadania w tle kończą się razem z ctx.
func New(ctx context.Context, cfg config.Config, st *store.Store) (http.Handler, error) {
	authService, err := auth.New(cfg, st)
	if err != nil {
		return nil, err
	}

	pollService := polls.New(st)
	hub := room.New(ctx, st, pollService)
	tuneHub(hub)
	pollService.Room = hub
	announcer := announce.New(cfg, st, pollService)
	tuneAnnounce(announcer)
	pollService.Discord = announcer
	authService.OnErased = func(pollIDs []string) {
		for _, id := range pollIDs {
			hub.Changed(id)
		}
	}

	outbox := mail.New(cfg.Mail, st)
	moderator := moderation.New(st, hub, outbox, cfg.PublicURL)

	mux := http.NewServeMux()
	authService.Routes(mux)
	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})

	private := http.NewServeMux()
	(&rest{st: st, polls: pollService, announce: announcer, searches: limit.New(5, 15), moderation: moderator}).register(private)
	announcer.Routes(private)
	signedIn := authService.Require
	pace, atOnce := limitPace(), limitAtOnce(6, maxWait)
	requests := http.MaxBytesHandler(private, 256<<10)
	mux.Handle("/api/", signedIn(pace(atOnce(requests))))
	// Lista szablonów bywa wielka: do kilku MB pamięci na jedno żądanie.
	mux.Handle("GET /api/templates", signedIn(pace(atOnce(limitHeavy(requests)))))
	// Pokój trwa godzinami, więc nie zajmuje miejsca zwykłym żądaniom. Połączenia liczy hub.
	mux.Handle("GET /api/polls/{id}/room", signedIn(pace(hub.Handler(authService, cfg.PublicURL))))

	mux.Handle("GET /api/live", signedIn(pace(hub.Live(authService, cfg.PublicURL))))

	// Zgłosić treść może każdy, także bez konta.
	mux.Handle("POST /api/reports", limitReports(http.MaxBytesHandler(private, 32<<10)))

	go cleanUp(ctx, st, moderator)
	go outbox.Run(ctx)
	go announcer.Run(ctx)
	return headers(sameOrigin(mux)), nil
}

// limitReports: pięć zgłoszeń od razu, potem jedno na 10 minut z tego samego łącza. Każde może wysłać e-mail.
// Kto ma większą pulę adresów IPv6, trafia dodatkowo na wspólny limit całej puli.
func limitReports(next http.Handler) http.Handler {
	reports, pools := limit.New(1.0/600, 5), limit.New(1.0/120, 20)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		link, pool := network(clientIP(r))
		if !reports.Allow(link) || (pool != "" && !pools.Allow(pool)) {
			apperr.Write(w, &apperr.Error{Status: http.StatusTooManyRequests, Code: "too_many_requests", Message: "Zbyt wiele zgłoszeń naraz. Spróbuj za 10 minut albo napisz e-mail."})
			return
		}
		next.ServeHTTP(w, r)
	})
}

// network zwraca łącze, z którego przyszło żądanie. W IPv6 to cała sieć /64, bo tyle adresów dostaje jeden dom
// albo serwer; pool to sieć /48, największa, jaką zwykle dostaje jeden klient.
func network(ip string) (link, pool string) {
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return ip, ""
	}
	if addr = addr.Unmap(); addr.Is4() {
		return addr.String(), ""
	}
	home, _ := addr.Prefix(64)
	wide, _ := addr.Prefix(48)
	return home.String(), wide.String()
}

// clientIP: ostatni wpis dopisuje nasze Caddy, wcześniejsze mógł podać sam klient.
func clientIP(r *http.Request) string {
	forwarded := strings.Split(r.Header.Get("X-Forwarded-For"), ",")
	if ip := strings.TrimSpace(forwarded[len(forwarded)-1]); ip != "" {
		return ip
	}
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	return host
}

const (
	// maxWait jest krótsze niż limit przeglądarki (10 s), żeby zdążyła dostać odpowiedź.
	maxWait = 8 * time.Second
	// maxHeavy: tyle ciężkich odpowiedzi powstaje naraz w całej aplikacji. Kontener ma 128 MB.
	maxHeavy = 2
	// heavyWrite: kto odbiera ciężką odpowiedź wolniej, zwalnia miejsce innym. Dużo krótsze niż maxWait, żeby kilka
	// takich osób nie odcięło reszty.
	heavyWrite = 2 * time.Second
)

func userID(r *http.Request) string { return auth.FromContext(r.Context()).User.ID }

// limitPace ogranicza tempo żądań jednej osoby, osobno odczytów i zmian.
func limitPace() func(http.Handler) http.Handler {
	reads, writes := limit.New(10, 100), limit.New(5, 60)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			pace := writes
			if r.Method == http.MethodGet || r.Method == http.MethodHead {
				pace = reads
			}
			if !pace.Allow(userID(r)) {
				apperr.Write(w, apperr.TooMany)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// limitAtOnce ogranicza liczbę równoległych żądań jednej osoby. Nadmiar czeka, a nie dostaje błędu.
func limitAtOnce(most int, wait time.Duration) func(http.Handler) http.Handler {
	slots := limit.NewSlots(most)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx, cancel := context.WithTimeout(r.Context(), wait)
			defer cancel()
			release, err := slots.Acquire(ctx, userID(r))
			if err != nil {
				apperr.Write(w, apperr.TooMany)
				return
			}
			defer release()
			next.ServeHTTP(w, r)
		})
	}
}

// limitHeavy: jedna ciężka odpowiedź na osobę i maxHeavy w całej aplikacji. Miejsce zwalnia się dopiero po wysłaniu.
func limitHeavy(next http.Handler) http.Handler {
	everyone := limit.NewSlots(maxHeavy)
	return limitAtOnce(1, maxWait)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), maxWait)
		defer cancel()
		release, err := everyone.Acquire(ctx, "")
		if err != nil {
			apperr.Write(w, apperr.TooMany)
			return
		}
		defer release()
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(heavyWrite))
		next.ServeHTTP(w, r)
	}))
}

// sameOrigin odrzuca mutacje z innych stron, także z sąsiednich subdomen, przed którymi SameSite nie chroni.
func sameOrigin(next http.Handler) http.Handler {
	protection := http.NewCrossOriginProtection()
	protection.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apperr.Write(w, &apperr.Error{Status: http.StatusForbidden, Code: "cross_origin", Message: "Żądanie z innej strony."})
	}))
	return protection.Handler(next)
}

func headers(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		next.ServeHTTP(w, r)
	})
}

func cleanUp(ctx context.Context, st *store.Store, moderator *moderation.Service) {
	for {
		now := time.Now()
		if err := st.DeleteExpiredSessions(ctx, now.UnixMilli()); err != nil && ctx.Err() == nil {
			slog.Error("sprzątanie sesji", "err", err)
		}
		// SekankoAuth ponawia powiadomienia przez 7 dni.
		if err := st.DeleteOldEvents(ctx, now.AddDate(0, 0, -30).UnixMilli()); err != nil && ctx.Err() == nil {
			slog.Error("sprzątanie zdarzeń", "err", err)
		}
		if err := moderator.CleanUp(ctx); err != nil && ctx.Err() == nil {
			slog.Error("sprzątanie zgłoszeń", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Hour):
		}
	}
}
