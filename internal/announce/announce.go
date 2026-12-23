// Package announce podłącza serwery Discorda do kont i wysyła na nie wyniki ankiet.
package announce

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/Sekanko/VeniceVote/internal/api"
	"github.com/Sekanko/VeniceVote/internal/apperr"
	"github.com/Sekanko/VeniceVote/internal/auth"
	"github.com/Sekanko/VeniceVote/internal/config"
	"github.com/Sekanko/VeniceVote/internal/discord"
	"github.com/Sekanko/VeniceVote/internal/limit"
	"github.com/Sekanko/VeniceVote/internal/polls"
	"github.com/Sekanko/VeniceVote/internal/store"
	"github.com/Sekanko/VeniceVote/internal/store/db"
)

const (
	maxGuilds   = 20
	connectTTL  = 10 * time.Minute
	channelsTTL = 10 * time.Second
	// listPatience jest krótsze niż limit przeglądarki (10 s), żeby zdążyła dostać listę z opisem kłopotu.
	listPatience = 5 * time.Second
	// maxAttempts: przy awarii Discorda próbujemy po 30 s, 1, 2 i 4 minutach, potem zostaje przycisk w pokoju.
	maxAttempts = 5
	firstRetry  = 30 * time.Second
	testMessage = "🎡 VeniceVote jest podłączone. Tu pojawią się wyniki głosowań."
)

var (
	errDisabled  = apperr.Conflict("discord_disabled", "Wysyłanie na Discorda nie jest skonfigurowane.")
	errNotLinked = apperr.Invalid("Ten serwer Discorda nie jest podłączony do Twojego konta.")
	errChannel   = apperr.Invalid("Bot nie widzi tego kanału. Wybierz inny.")
)

type Service struct {
	cfg    config.Config
	st     *store.Store
	polls  *polls.Service
	client *discord.Client
	sends  *limit.PerUser
	reads  *limit.PerUser

	// CheckEvery: co tyle szukamy wyników do wysłania.
	CheckEvery time.Duration
	// Pause: tyle po zatrzymaniu koła czekamy, żeby Discord nie wyprzedził ekranu z wynikiem.
	Pause time.Duration

	mu    sync.Mutex
	cache map[string]cached
}

type cached struct {
	channels []discord.Channel
	until    time.Time
}

func New(cfg config.Config, st *store.Store, service *polls.Service) *Service {
	return &Service{
		cfg: cfg, st: st, polls: service, client: discord.New(cfg.Discord, cfg.PublicURL),
		sends: limit.New(0.2, 5), reads: limit.New(1, 20), cache: map[string]cached{},
		CheckEvery: 2 * time.Second, Pause: 2 * time.Second,
	}
}

// Routes to trasy z tagiem `redirect` w OpenAPI.
func (s *Service) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/discord/connect", s.connect)
	mux.HandleFunc("GET /api/discord/callback", s.callback)
}

func (s *Service) connect(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.Discord.Enabled() {
		back(w, r, "error", "disabled")
		return
	}
	expires := strconv.FormatInt(time.Now().Add(connectTTL).Unix(), 10)
	state := expires + "." + s.sign(auth.FromContext(r.Context()).User.ID, expires)
	http.Redirect(w, r, s.client.InviteURL(state), http.StatusFound)
}

// sign wiąże powrót z Discorda z osobą, która zaczęła. Inaczej ktoś mógłby podsunąć jej link z własnym serwerem.
func (s *Service) sign(userID, expires string) string {
	mac := hmac.New(sha256.New, s.cfg.SecretKey)
	mac.Write([]byte("discord\n" + expires + "\n" + userID))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (s *Service) callback(w http.ResponseWriter, r *http.Request) {
	query, userID := r.URL.Query(), auth.FromContext(r.Context()).User.ID
	expires, signature, _ := strings.Cut(query.Get("state"), ".")
	until, err := strconv.ParseInt(expires, 10, 64)
	if err != nil || until < time.Now().Unix() || !hmac.Equal([]byte(signature), []byte(s.sign(userID, expires))) {
		back(w, r, "error", "expired")
		return
	}
	if reason := query.Get("error"); reason != "" {
		if reason != "access_denied" {
			slog.Warn("Discord odmówił dodania bota", "reason", reason)
			reason = "failed"
		}
		back(w, r, "error", reason)
		return
	}
	guild, err := s.client.Exchange(r.Context(), query.Get("code"))
	if err == nil {
		err = s.link(r.Context(), userID, guild)
	}
	if err != nil {
		slog.Error("podłączenie serwera Discorda", "err", err)
		back(w, r, "error", "failed")
		return
	}
	s.forget(guild.ID)
	back(w, r, "added", guild.ID)
}

func back(w http.ResponseWriter, r *http.Request, key, value string) {
	http.Redirect(w, r, "/discord?"+url.Values{key: {value}}.Encode(), http.StatusFound)
}

func (s *Service) link(ctx context.Context, userID string, guild discord.Guild) error {
	return s.st.Tx(ctx, func(q *db.Queries) error {
		linked, err := q.ListDiscordGuilds(ctx, userID)
		if err != nil {
			return err
		}
		known := slices.ContainsFunc(linked, func(g db.DiscordGuild) bool { return g.GuildID == guild.ID })
		if !known && len(linked) >= maxGuilds {
			return fmt.Errorf("limit %d serwerów na osobę", maxGuilds)
		}
		return q.UpsertDiscordGuild(ctx, db.UpsertDiscordGuildParams{UserID: userID, GuildID: guild.ID, Name: guild.Name})
	})
}

// List zwraca podłączone serwery z kanałami. Kłopot z jednym serwerem nie ukrywa pozostałych.
func (s *Service) List(ctx context.Context, userID string) (api.Discord, error) {
	out := api.Discord{Enabled: s.cfg.Discord.Enabled(), DefaultMessage: discord.DefaultMessage, Servers: []api.DiscordServer{}}
	if !out.Enabled {
		return out, nil
	}
	if !s.reads.Allow(userID) {
		return out, apperr.TooMany
	}
	guilds, err := s.st.ListDiscordGuilds(ctx, userID)
	if err != nil {
		return out, err
	}
	out.Servers = make([]api.DiscordServer, len(guilds))
	ctx, cancel := context.WithTimeout(ctx, listPatience)
	defer cancel()
	var wait sync.WaitGroup
	for i, g := range guilds {
		wait.Go(func() {
			server := api.DiscordServer{Id: g.GuildID, Name: g.Name, Channels: []api.DiscordChannel{}}
			channels, err := s.channels(ctx, g.GuildID)
			if err != nil {
				problem := apperr.From(err).Message
				server.Problem = &problem
			}
			for _, c := range channels {
				server.Channels = append(server.Channels, api.DiscordChannel{Id: c.ID, Name: c.Name})
				if c.ID == g.ChannelID {
					server.ChannelId = &c.ID
				}
			}
			out.Servers[i] = server
		})
	}
	wait.Wait()
	return out, nil
}

func (s *Service) channels(ctx context.Context, guildID string) ([]discord.Channel, error) {
	s.mu.Lock()
	hit, ok := s.cache[guildID]
	s.mu.Unlock()
	if ok && time.Now().Before(hit.until) {
		return hit.channels, nil
	}
	channels, err := s.client.Channels(ctx, guildID)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for id, c := range s.cache {
		if now.After(c.until) {
			delete(s.cache, id)
		}
	}
	s.cache[guildID] = cached{channels, now.Add(channelsTTL)}
	return channels, nil
}

func (s *Service) forget(guildID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.cache, guildID)
}

// Resolve sprawdza, że serwer jest podłączony do tej osoby, a kanał naprawdę do niego należy.
func (s *Service) Resolve(ctx context.Context, userID, guildID, channelID string) (guildName, channelName string, err error) {
	if !s.cfg.Discord.Enabled() {
		return "", "", errDisabled
	}
	guild, err := s.st.GetDiscordGuild(ctx, db.GetDiscordGuildParams{UserID: userID, GuildID: guildID})
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", errNotLinked
	}
	if err != nil {
		return "", "", err
	}
	channels, err := s.channels(ctx, guildID)
	if err != nil {
		return "", "", err
	}
	i := slices.IndexFunc(channels, func(c discord.Channel) bool { return c.ID == channelID })
	if i < 0 {
		return "", "", errChannel
	}
	return guild.Name, channels[i].Name, nil
}

func (s *Service) SetChannel(ctx context.Context, userID, guildID, channelID string) error {
	if _, _, err := s.Resolve(ctx, userID, guildID, channelID); err != nil {
		return err
	}
	return s.st.SetDiscordChannel(ctx, db.SetDiscordChannelParams{ChannelID: channelID, UserID: userID, GuildID: guildID})
}

func (s *Service) Disconnect(ctx context.Context, userID, guildID string) error {
	n, err := s.st.DeleteDiscordGuild(ctx, db.DeleteDiscordGuildParams{UserID: userID, GuildID: guildID})
	if err == nil && n == 0 {
		return apperr.NotFound
	}
	return err
}

// Test wysyła próbną wiadomość na domyślny kanał.
func (s *Service) Test(ctx context.Context, userID, guildID string) error {
	guild, err := s.st.GetDiscordGuild(ctx, db.GetDiscordGuildParams{UserID: userID, GuildID: guildID})
	if errors.Is(err, sql.ErrNoRows) {
		return errNotLinked
	}
	if err != nil {
		return err
	}
	if _, _, err := s.Resolve(ctx, userID, guildID, guild.ChannelID); err != nil {
		return err
	}
	if !s.sends.Allow(userID) {
		return apperr.TooMany
	}
	return s.client.Send(ctx, guild.ChannelID, testMessage, nonce(uuid.New()))
}

// Send wysyła wynik na życzenie właściciela.
func (s *Service) Send(ctx context.Context, userID, pollID string, in api.AnnounceInput) (api.Poll, error) {
	poll, err := s.polls.Get(ctx, userID, pollID)
	if err != nil {
		return poll, err
	}
	if poll.Owner.Id != userID {
		return poll, polls.ErrNotOwner
	}
	if poll.Spin == nil || time.Now().UnixMilli() < poll.Spin.StartAt+poll.Spin.DurationMs {
		return poll, apperr.Conflict("not_finished", "Wynik można wysłać dopiero, gdy koło stanie.")
	}
	message, err := polls.CleanMessage(in.Message)
	if err != nil {
		return poll, err
	}
	guildName, channelName, err := s.Resolve(ctx, userID, in.GuildId, in.ChannelId)
	if err != nil {
		return poll, err
	}
	if !s.sends.Allow(userID) {
		return poll, apperr.TooMany
	}
	// Automat nie wyśle wtedy tego samego równolegle.
	if err := s.st.StopAnnouncing(ctx, db.StopAnnouncingParams{MaxAttempts: maxAttempts, PollID: pollID}); err != nil {
		return poll, err
	}
	err = s.client.Send(ctx, in.ChannelId, discord.Render(message, poll, s.linkTo(pollID)), nonce(uuid.New()))
	if err != nil {
		// Wcześniejsza udana wysyłka pozostaje zapisana.
		return poll, errors.Join(err, s.recordFailure(ctx, pollID, err, maxAttempts))
	}
	err = s.st.SaveManualAnnouncement(ctx, db.SaveManualAnnouncementParams{
		PollID: pollID, GuildID: in.GuildId, GuildName: guildName, ChannelID: in.ChannelId, ChannelName: channelName,
		Message: message, SentAt: sql.NullInt64{Int64: time.Now().UnixMilli(), Valid: true},
	})
	if err != nil {
		return poll, err
	}
	s.polls.Room.Changed(pollID)
	return s.polls.Load(ctx, pollID)
}

func (s *Service) linkTo(pollID string) string { return s.cfg.PublicURL + "/polls/" + pollID }

// nonce ma najwyżej 25 znaków, a UUID zapisany w base64 ma 22.
func nonce(id uuid.UUID) string { return base64.RawURLEncoding.EncodeToString(id[:]) }

func (s *Service) recordFailure(ctx context.Context, pollID string, sendErr error, attempts int64) error {
	retry := time.Now().Add(firstRetry << max(attempts-1, 0)).UnixMilli()
	err := s.st.MarkAnnouncementFailed(ctx, db.MarkAnnouncementFailedParams{
		Problem: apperr.From(sendErr).Message, Attempts: attempts, NextTryAt: retry, PollID: pollID,
	})
	if err == nil {
		s.polls.Room.Changed(pollID)
	}
	return err
}

// record zapisuje wynik próby automatycznej i odświeża otwarty pokój.
func (s *Service) record(ctx context.Context, pollID string, sendErr error, attempts int64) error {
	if sendErr != nil {
		return s.recordFailure(ctx, pollID, sendErr, attempts)
	}
	err := s.st.MarkAnnounced(ctx, db.MarkAnnouncedParams{SentAt: sql.NullInt64{Int64: time.Now().UnixMilli(), Valid: true}, PollID: pollID})
	if err == nil {
		s.polls.Room.Changed(pollID)
	}
	return err
}

// Run wysyła wyniki ankiet, w których koło już stanęło. Kolejka jest w bazie, więc restart niczego nie gubi.
func (s *Service) Run(ctx context.Context) {
	if !s.cfg.Discord.Enabled() {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(s.CheckEvery):
		}
		if err := s.sendDue(ctx); err != nil && ctx.Err() == nil {
			slog.Error("wysyłanie wyników na Discorda", "err", err)
		}
	}
}

func (s *Service) sendDue(ctx context.Context) error {
	now := time.Now()
	due, err := s.st.ListDueAnnouncements(ctx, db.ListDueAnnouncementsParams{
		MaxAttempts: maxAttempts, Now: now.UnixMilli(), StoppedBefore: now.Add(-s.Pause).UnixMilli(),
	})
	if err != nil {
		return err
	}
	for _, a := range due {
		if ctx.Err() != nil {
			return nil
		}
		attempts := a.Attempts + 1
		sendErr := s.sendOne(ctx, a)
		if sendErr != nil && !errors.Is(sendErr, discord.ErrUnavailable) {
			attempts = maxAttempts // brak uprawnień albo kanału sam się nie naprawi
		}
		if ctx.Err() != nil {
			return nil // wyłączanie programu; po starcie spróbujemy ponownie
		}
		if err := s.record(ctx, a.PollID, sendErr, attempts); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) sendOne(ctx context.Context, a db.ListDueAnnouncementsRow) error {
	_, err := s.st.GetDiscordGuild(ctx, db.GetDiscordGuildParams{UserID: a.OwnerID, GuildID: a.GuildID})
	if errors.Is(err, sql.ErrNoRows) {
		return errNotLinked // odłączony po utworzeniu ankiety
	}
	if err != nil {
		return err
	}
	poll, err := s.polls.Load(ctx, a.PollID)
	if err != nil {
		return err
	}
	id, err := uuid.Parse(a.PollID)
	if err != nil {
		return err
	}
	// Stałe nonce: po awarii między wysłaniem a zapisem Discord rozpozna powtórkę.
	return s.client.Send(ctx, a.ChannelID, discord.Render(a.Message, poll, s.linkTo(a.PollID)), nonce(id))
}
