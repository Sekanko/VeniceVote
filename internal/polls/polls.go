// Package polls to zasady ankiet: kto co widzi, kiedy wolno głosować i kiedy powstaje wynik.
package polls

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	mathrand "math/rand/v2"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/Sekanko/VeniceVote/internal/api"
	"github.com/Sekanko/VeniceVote/internal/apperr"
	"github.com/Sekanko/VeniceVote/internal/store"
	"github.com/Sekanko/VeniceVote/internal/store/db"
	"github.com/Sekanko/VeniceVote/internal/wheel"
)

const (
	pageSize = 30
	// afterAll jest większe od każdego UUID: początek listy.
	afterAll = "~"
	// maxPollsPerDay chroni wspólny dysk i pulpity osób, które ktoś przypisuje do ankiet.
	maxPollsPerDay = 50

	countdown    = 3 * time.Second
	spinDuration = 9 * time.Second
	spinTurns    = 7
)

// Room to pokoje na żywo. Ankiety mówią im tylko, że coś się zmieniło.
type Room interface {
	// Expect zapowiada osobę, która właśnie głosuje i zaraz wejdzie do pokoju.
	Expect(pollID string, user api.User)
	Changed(pollID string)
	// Notify mówi tym osobom, że zmieniły się ich listy ankiet, np. przyszło zaproszenie.
	Notify(userIDs ...string)
}

// Discord sprawdza, czy ta osoba może wysyłać na wskazany kanał, i podaje jego nazwę.
type Discord interface {
	Resolve(ctx context.Context, userID, guildID, channelID string) (guildName, channelName string, err error)
}

type Service struct {
	st      *store.Store
	now     func() time.Time
	Room    Room
	Discord Discord
}

func New(st *store.Store) *Service {
	return &Service{st: st, now: time.Now}
}

func newID() string { return uuid.Must(uuid.NewV7()).String() }

func User(u db.User) api.User {
	user := api.User{Id: u.ID, Name: u.DisplayName}
	if u.AvatarUrl != "" {
		user.AvatarUrl = &u.AvatarUrl
	}
	if u.Ghost != 0 {
		deleted := true
		user.Deleted = &deleted
	}
	return user
}

// load czyta całą ankietę, ze wszystkimi głosami. Przed wysłaniem komukolwiek użyj View.
func load(ctx context.Context, q *db.Queries, id string) (api.Poll, error) {
	var poll api.Poll
	row, err := q.GetPoll(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return poll, apperr.NotFound
	}
	if err != nil {
		return poll, err
	}
	poll = api.Poll{
		Id: row.Poll.ID, Title: row.Poll.Title, Status: api.PollStatus(row.Poll.Status),
		Owner: User(row.User), CreatedAt: row.Poll.CreatedAt,
		Options: []api.PollOption{}, Participants: []api.Participant{},
		Public: row.Poll.Public != 0, EntriesOpen: row.Poll.EntriesOpen != 0,
	}
	if err := json.Unmarshal([]byte(row.Poll.VoteRule), &poll.VoteRule); err != nil {
		return poll, err
	}

	options, err := q.ListOptions(ctx, id)
	if err != nil {
		return poll, err
	}
	for _, o := range options {
		option := api.PollOption{Id: o.ID, Label: o.Label, Kind: api.OptionKind(o.Kind)}
		if option.Kind == api.Special {
			percent := int(o.Percent)
			option.Percent = &percent
		}
		poll.Options = append(poll.Options, option)
	}

	choices, err := q.ListChoices(ctx, id)
	if err != nil {
		return poll, err
	}
	votes := map[string][]string{}
	for _, c := range choices {
		votes[c.UserID] = append(votes[c.UserID], c.OptionID)
	}
	participants, err := q.ListParticipants(ctx, id)
	if err != nil {
		return poll, err
	}
	for _, p := range participants {
		participant := api.Participant{User: User(p.User), HasVoted: p.PollParticipant.VotedAt.Valid}
		if p.PollParticipant.VoteRule.Valid {
			participant.VoteRule = new(api.VoteRule)
			if err := json.Unmarshal([]byte(p.PollParticipant.VoteRule.String), participant.VoteRule); err != nil {
				return poll, err
			}
		}
		if participant.HasVoted {
			ids := votes[p.User.ID]
			participant.OptionIds = &ids
		}
		poll.Participants = append(poll.Participants, participant)
	}

	declined, err := q.ListDeclined(ctx, id)
	if err != nil {
		return poll, err
	}
	poll.EligibleCount = len(participants) + len(declined)
	if len(declined) > 0 {
		users := make([]api.User, len(declined))
		for i, u := range declined {
			users[i] = User(u)
		}
		poll.Declined = &users
	}

	target, err := q.GetAnnouncement(ctx, id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return poll, err
	}
	if err == nil {
		poll.ResultOnDiscord = true
		poll.Discord = &api.PollDiscord{
			GuildId: target.GuildID, GuildName: target.GuildName, ChannelId: target.ChannelID, ChannelName: target.ChannelName,
			Auto: target.Auto != 0, Message: target.Message,
		}
		if target.SentAt.Valid {
			poll.Discord.SentAt = &target.SentAt.Int64
		}
		if target.Problem != "" {
			poll.Discord.Problem = &target.Problem
		}
	}

	spin, err := q.GetSpin(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return poll, nil
	}
	if err != nil {
		return poll, err
	}
	poll.Spin = &api.Spin{
		WinnerOptionId: spin.WinnerOptionID, TargetAngle: spin.TargetAngle, StartAt: spin.StartAt, DurationMs: spin.DurationMs,
	}
	return poll, json.Unmarshal([]byte(spin.Slices), &poll.Spin.Slices)
}

func participant(poll api.Poll, userID string) *api.Participant {
	i := slices.IndexFunc(poll.Participants, func(p api.Participant) bool { return p.User.Id == userID })
	if i < 0 {
		return nil
	}
	return &poll.Participants[i]
}

// MustVoteFirst: osoba przypisana, która jeszcze może zagłosować, nie zobaczy cudzych głosów ani pokoju.
func MustVoteFirst(poll api.Poll, userID string) bool {
	me := participant(poll, userID)
	return poll.Status == api.Voting && me != nil && !me.HasVoted
}

// View to ankieta oczami konkretnej osoby.
func View(poll api.Poll, userID string) api.Poll {
	if poll.Owner.Id != userID {
		poll.Declined, poll.Discord = nil, nil
	}
	if !MustVoteFirst(poll, userID) {
		return poll
	}
	poll.Participants = slices.Clone(poll.Participants)
	for i := range poll.Participants {
		poll.Participants[i].OptionIds = nil
	}
	return poll
}

var (
	ErrNotOwner       = &apperr.Error{Status: 403, Code: "not_owner", Message: "Może to zrobić tylko właściciel ankiety."}
	errNotParticipant = &apperr.Error{Status: 403, Code: "not_participant", Message: "Nie jesteś przypisany do tej ankiety."}
	errAlreadyVoted   = apperr.Conflict("already_voted", "Twój głos już został oddany.")
	errVotingClosed   = apperr.Conflict("voting_closed", "Głosowanie jest już zamknięte.")
	errJoinFirst      = &apperr.Error{Status: 403, Code: "join_first", Message: "To głosowanie jest publiczne. Dołącz, żeby oddać głos."}
	errEntriesClosed  = &apperr.Error{Status: 403, Code: "entries_closed", Message: "Do tego głosowania nie można już dołączyć."}
)

func joinable(poll api.Poll) bool {
	return poll.Public && poll.EntriesOpen && poll.Status == api.Voting
}

// Get zwraca pełną ankietę komuś, kto ma do niej dostęp. Dla obcych prywatna ankieta nie istnieje,
// a publiczna mówi tylko, czy można dołączyć.
func (s *Service) Get(ctx context.Context, userID, id string) (api.Poll, error) {
	return get(ctx, s.st.Queries, userID, id)
}

func get(ctx context.Context, q *db.Queries, userID, id string) (api.Poll, error) {
	poll, err := load(ctx, q, id)
	if err != nil {
		return poll, err
	}
	switch {
	case poll.Owner.Id == userID || participant(poll, userID) != nil:
		return poll, nil
	case !poll.Public:
		return api.Poll{}, apperr.NotFound
	case joinable(poll):
		return api.Poll{}, errJoinFirst
	default:
		return api.Poll{}, errEntriesClosed
	}
}

// Load czyta ankietę bez sprawdzania dostępu; dla pokoju, który sprawdził go przy wejściu.
func (s *Service) Load(ctx context.Context, id string) (api.Poll, error) {
	return load(ctx, s.st.Queries, id)
}

func (s *Service) List(ctx context.Context, userID string, scope api.ListPollsParamsScope, active bool, before string) (api.PollPage, error) {
	if before == "" {
		before = afterAll
	}
	activeOnly := flag(active)
	var rows []db.ListOwnedPollsRow
	switch scope {
	case api.Assigned:
		found, err := s.st.ListAssignedPolls(ctx, db.ListAssignedPollsParams{UserID: userID, Before: before, ActiveOnly: activeOnly, PageSize: pageSize + 1})
		if err != nil {
			return api.PollPage{}, err
		}
		for _, row := range found {
			rows = append(rows, db.ListOwnedPollsRow(row))
		}
	case api.Public:
		found, err := s.st.ListPublicPolls(ctx, db.ListPublicPollsParams{UserID: userID, Before: before, PageSize: pageSize + 1})
		if err != nil {
			return api.PollPage{}, err
		}
		for _, row := range found {
			rows = append(rows, db.ListOwnedPollsRow(row))
		}
	case api.Owned:
		var err error
		rows, err = s.st.ListOwnedPolls(ctx, db.ListOwnedPollsParams{UserID: userID, Before: before, ActiveOnly: activeOnly, PageSize: pageSize + 1})
		if err != nil {
			return api.PollPage{}, err
		}
	default:
		return api.PollPage{}, apperr.Invalid("Nieznany zakres listy.")
	}

	page := api.PollPage{Items: []api.PollSummary{}}
	if len(rows) > pageSize {
		rows = rows[:pageSize]
		page.NextBefore = &rows[pageSize-1].Poll.ID
	}
	for _, row := range rows {
		item := api.PollSummary{
			Id: row.Poll.ID, Title: row.Poll.Title, Status: api.PollStatus(row.Poll.Status), Owner: User(row.User),
			CreatedAt: row.Poll.CreatedAt, ParticipantCount: int(row.ParticipantCount), EligibleCount: int(row.EligibleCount), VoteCount: int(row.VoteCount),
			HasVoted: row.HasVoted != 0, Public: row.Poll.Public != 0,
		}
		if row.WinnerLabel.Valid && row.StartAt.Int64+row.DurationMs.Int64 <= s.now().UnixMilli() {
			item.Winner = &row.WinnerLabel.String
		}
		page.Items = append(page.Items, item)
	}
	return page, nil
}

func (s *Service) Create(ctx context.Context, userID string, in api.PollInput) (api.Poll, error) {
	in, err := normalize(in, false)
	if err != nil {
		return api.Poll{}, err
	}
	announcement, err := s.announcement(ctx, userID, in)
	if err != nil {
		return api.Poll{}, err
	}
	id := newID()
	var poll api.Poll
	err = s.st.Tx(ctx, func(q *db.Queries) error {
		n, err := q.CountPollsSince(ctx, db.CountPollsSinceParams{OwnerID: userID, Since: s.now().Add(-24 * time.Hour).UnixMilli()})
		if err != nil {
			return err
		}
		if n >= maxPollsPerDay {
			return apperr.Conflict("too_many_polls", fmt.Sprintf("Możesz utworzyć najwyżej %d ankiet na dobę.", maxPollsPerDay))
		}
		err = q.InsertPoll(ctx, db.InsertPollParams{
			ID: id, OwnerID: userID, Title: in.Title, VoteRule: toJSON(in.VoteRule), Public: flag(in.Public), CreatedAt: s.now().UnixMilli(),
		})
		if err != nil {
			return err
		}
		if err := insertContent(ctx, q, id, in); err != nil {
			return err
		}
		if err := setAnnouncement(ctx, q, id, announcement); err != nil {
			return err
		}
		poll, err = load(ctx, q, id)
		return err
	})
	if err == nil {
		s.Room.Notify(playerIDs(poll)...)
	}
	return poll, err
}

func playerIDs(poll api.Poll) []string {
	ids := make([]string, len(poll.Participants))
	for i, p := range poll.Participants {
		ids[i] = p.User.Id
	}
	return ids
}

func insertContent(ctx context.Context, q *db.Queries, id string, in api.PollInput) error {
	for i, o := range in.Options {
		percent := 0
		if o.Percent != nil {
			percent = *o.Percent
		}
		err := q.InsertOption(ctx, db.InsertOptionParams{
			ID: newID(), PollID: id, Position: int64(i), Label: o.Label, Kind: string(o.Kind), Percent: int64(percent),
		})
		if err != nil {
			return err
		}
	}
	users, err := findUsers(ctx, q, in.Participants)
	if err != nil {
		return err
	}
	if len(users) != len(in.Participants) {
		return apperr.Invalid("Jedna z przypisanych osób nie ma już konta.")
	}
	for i, p := range in.Participants {
		var rule sql.NullString
		if p.VoteRule != nil {
			rule = sql.NullString{String: toJSON(p.VoteRule), Valid: true}
		}
		err := q.InsertParticipant(ctx, db.InsertParticipantParams{PollID: id, UserID: p.UserId, Position: int64(i), VoteRule: rule})
		if err != nil {
			return err
		}
	}
	return nil
}

func findUsers(ctx context.Context, q *db.Queries, participants []api.ParticipantInput) (map[string]api.User, error) {
	found := map[string]api.User{}
	if len(participants) == 0 {
		return found, nil
	}
	ids := make([]string, len(participants))
	for i, p := range participants {
		ids[i] = p.UserId
	}
	rows, err := q.ListUsers(ctx, ids)
	for _, row := range rows {
		found[row.ID] = User(row)
	}
	return found, err
}

// change wykonuje zmianę na ankiecie, do której userID ma dostęp, i powiadamia pokój.
func (s *Service) change(ctx context.Context, userID, id string, fn func(q *db.Queries, poll api.Poll) error) (api.Poll, error) {
	var poll api.Poll
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		current, err := get(ctx, q, userID, id)
		if err != nil {
			return err
		}
		if err := fn(q, current); err != nil {
			return err
		}
		poll, err = load(ctx, q, id)
		return err
	})
	if err == nil {
		s.Room.Changed(id)
	}
	return poll, err
}

func (s *Service) changeOwned(ctx context.Context, userID, id string, fn func(q *db.Queries, poll api.Poll) error) (api.Poll, error) {
	var before []string
	poll, err := s.change(ctx, userID, id, func(q *db.Queries, poll api.Poll) error {
		if poll.Owner.Id != userID {
			return ErrNotOwner
		}
		before = playerIDs(poll)
		return fn(q, poll)
	})
	if err == nil {
		s.Room.Notify(append(before, playerIDs(poll)...)...) // także tych, których właściciel usunął
	}
	return poll, err
}

func anyVotes(poll api.Poll) bool {
	return slices.ContainsFunc(poll.Participants, func(p api.Participant) bool { return p.HasVoted })
}

func (s *Service) Update(ctx context.Context, userID, id string, in api.PollInput) (api.Poll, error) {
	in, err := normalize(in, false)
	if err != nil {
		return api.Poll{}, err
	}
	announcement, err := s.announcement(ctx, userID, in)
	if err != nil {
		return api.Poll{}, err
	}
	return s.changeOwned(ctx, userID, id, func(q *db.Queries, poll api.Poll) error {
		if poll.Status != api.Voting || anyVotes(poll) {
			return apperr.Conflict("already_started", "Ktoś już zagłosował, więc ankiety nie można zmienić.")
		}
		if err := q.UpdatePoll(ctx, db.UpdatePollParams{Title: in.Title, VoteRule: toJSON(in.VoteRule), Public: flag(in.Public), ID: id}); err != nil {
			return err
		}
		if err := q.DeleteOptions(ctx, id); err != nil {
			return err
		}
		if err := q.DeleteParticipants(ctx, id); err != nil {
			return err
		}
		if err := setAnnouncement(ctx, q, id, announcement); err != nil {
			return err
		}
		return insertContent(ctx, q, id, in)
	})
}

// announcement sprawdza kanał Discorda przed transakcją, bo pyta o niego Discorda. Zwraca nil, gdy wynik zostaje w aplikacji.
func (s *Service) announcement(ctx context.Context, userID string, in api.PollInput) (*db.InsertAnnouncementParams, error) {
	if in.Discord == nil {
		return nil, nil
	}
	guildName, channelName, err := s.Discord.Resolve(ctx, userID, in.Discord.GuildId, in.Discord.ChannelId)
	if err != nil {
		return nil, err
	}
	return &db.InsertAnnouncementParams{
		GuildID: in.Discord.GuildId, GuildName: guildName, ChannelID: in.Discord.ChannelId, ChannelName: channelName,
		Auto: flag(in.Discord.Auto), Message: in.Discord.Message,
	}, nil
}

func setAnnouncement(ctx context.Context, q *db.Queries, id string, a *db.InsertAnnouncementParams) error {
	if err := q.DeleteAnnouncement(ctx, id); err != nil || a == nil {
		return err
	}
	a.PollID = id
	return q.InsertAnnouncement(ctx, *a)
}

func (s *Service) Vote(ctx context.Context, user api.User, id string, optionIDs []string) (api.Poll, error) {
	// Najpierw miejsce w pokoju: inaczej ostatni głos uruchomiłby koło, zanim głosujący tam dotrze.
	poll, err := s.Get(ctx, user.Id, id)
	if err != nil {
		return api.Poll{}, err
	}
	if MustVoteFirst(poll, user.Id) {
		s.Room.Expect(id, user)
	}
	poll, err = s.change(ctx, user.Id, id, func(q *db.Queries, poll api.Poll) error {
		me := participant(poll, user.Id)
		switch {
		case me == nil:
			return errNotParticipant
		case me.HasVoted:
			return errAlreadyVoted
		case poll.Status != api.Voting:
			return errVotingClosed
		}
		basic := 0
		for _, o := range poll.Options {
			if o.Kind == api.Basic {
				basic++
			}
		}
		rule := poll.VoteRule
		if me.VoteRule != nil {
			rule = *me.VoteRule
		}
		if !allows(rule, len(optionIDs), basic) {
			return apperr.Invalid("Liczba zaznaczonych opcji nie zgadza się z zasadami ankiety.")
		}
		seen := map[string]bool{}
		for _, optionID := range optionIDs {
			known := slices.ContainsFunc(poll.Options, func(o api.PollOption) bool { return o.Id == optionID && o.Kind == api.Basic })
			if !known || seen[optionID] {
				return apperr.Invalid("Ankieta się zmieniła. Odśwież stronę i zagłosuj ponownie.")
			}
			seen[optionID] = true
			if err := q.InsertChoice(ctx, db.InsertChoiceParams{PollID: id, UserID: user.Id, OptionID: optionID}); err != nil {
				return err
			}
		}
		return q.MarkVoted(ctx, db.MarkVotedParams{
			VotedAt: sql.NullInt64{Int64: s.now().UnixMilli(), Valid: true}, PollID: id, UserID: user.Id,
		})
	})
	if err == nil {
		s.Room.Notify(user.Id) // zaproszenie znika też z pozostałych kart tej osoby
	}
	return poll, err
}

// Join dopisuje do głosujących osobę, która sama dołącza do publicznej ankiety.
func (s *Service) Join(ctx context.Context, userID, id string) (api.Poll, error) {
	var poll api.Poll
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		var err error
		if poll, err = load(ctx, q, id); err != nil {
			return err
		}
		switch {
		case participant(poll, userID) != nil: // np. drugie kliknięcie
			return nil
		case !poll.Public:
			return apperr.NotFound
		case !joinable(poll):
			return errEntriesClosed
		case len(poll.Participants) >= maxParticipants:
			return apperr.Conflict("poll_full", "W tym głosowaniu nie ma już wolnych miejsc.")
		}
		if err := q.AddParticipant(ctx, db.AddParticipantParams{PollID: id, UserID: userID}); err != nil {
			return err
		}
		poll, err = load(ctx, q, id)
		return err
	})
	if err != nil {
		return api.Poll{}, err
	}
	s.Room.Changed(id)
	return poll, nil
}

// Decline usuwa z głosujących osobę, która odrzuca zaproszenie.
func (s *Service) Decline(ctx context.Context, userID, id string) error {
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		poll, err := get(ctx, q, userID, id)
		if err != nil {
			return err
		}
		me := participant(poll, userID)
		switch {
		case me == nil:
			return errNotParticipant
		case me.HasVoted:
			return errAlreadyVoted
		case poll.Status != api.Voting:
			return errVotingClosed
		}
		if err := q.DeleteParticipant(ctx, db.DeleteParticipantParams{PollID: id, UserID: userID}); err != nil {
			return err
		}
		return q.InsertDecline(ctx, db.InsertDeclineParams{PollID: id, UserID: userID})
	})
	if err == nil {
		s.Room.Changed(id)
		s.Room.Notify(userID)
	}
	return err
}

// SetEntries blokuje albo odblokowuje dołączanie do publicznej ankiety.
func (s *Service) SetEntries(ctx context.Context, userID, id string, open bool) (api.Poll, error) {
	return s.changeOwned(ctx, userID, id, func(q *db.Queries, poll api.Poll) error {
		if !poll.Public {
			return apperr.Conflict("not_public", "Do prywatnej ankiety i tak nikt nie może sam dołączyć.")
		}
		if poll.Status != api.Voting {
			return errVotingClosed
		}
		return q.SetEntriesOpen(ctx, db.SetEntriesOpenParams{EntriesOpen: flag(open), ID: id})
	})
}

var errNoVotes = apperr.Conflict("no_votes", "Nikt jeszcze nie zagłosował. Możesz anulować ankietę.")

func (s *Service) Close(ctx context.Context, userID, id string) (api.Poll, error) {
	return s.changeOwned(ctx, userID, id, func(q *db.Queries, poll api.Poll) error {
		if poll.Status != api.Voting {
			return errVotingClosed
		}
		if !anyVotes(poll) {
			return errNoVotes
		}
		return q.SetPollStatus(ctx, db.SetPollStatusParams{Status: string(api.Closed), ID: id})
	})
}

// Spin uruchamia koło na żądanie właściciela, bez czekania na brakujące głosy i gotowość.
func (s *Service) Spin(ctx context.Context, userID, id string) (api.Poll, error) {
	return s.changeOwned(ctx, userID, id, func(q *db.Queries, poll api.Poll) error {
		if poll.Status != api.Voting && poll.Status != api.Closed {
			return apperr.Conflict("already_finished", "Ta ankieta jest już zakończona.")
		}
		if !anyVotes(poll) {
			return errNoVotes
		}
		_, err := s.spin(ctx, q, poll)
		return err
	})
}

func (s *Service) Cancel(ctx context.Context, userID, id string) (api.Poll, error) {
	return s.changeOwned(ctx, userID, id, func(q *db.Queries, poll api.Poll) error {
		if poll.Status != api.Voting && poll.Status != api.Closed {
			return apperr.Conflict("already_finished", "Ta ankieta jest już zakończona.")
		}
		return q.SetPollStatus(ctx, db.SetPollStatusParams{Status: string(api.Cancelled), ID: id})
	})
}

// SpinIf losuje wynik, jeśli ankieta jest na to gotowa, a ready potwierdzi gotowość graczy.
// Wszystko dzieje się w jednej transakcji zapisu, więc głos albo zdąży się policzyć, albo zostanie odrzucony.
func (s *Service) SpinIf(ctx context.Context, id string, ready func(api.Poll) bool) (poll api.Poll, spun bool, err error) {
	err = s.st.Tx(ctx, func(q *db.Queries) error {
		if poll, err = load(ctx, q, id); err != nil {
			return err
		}
		complete := !slices.ContainsFunc(poll.Participants, func(p api.Participant) bool { return !p.HasVoted })
		if !(poll.Status == api.Closed || (poll.Status == api.Voting && complete)) || !anyVotes(poll) || !ready(poll) {
			return nil
		}
		spin, err := s.spin(ctx, q, poll)
		if err != nil {
			return err
		}
		poll.Status, poll.Spin, spun = api.Finished, &spin, true
		return nil
	})
	return poll, spun && err == nil, err
}

// spin losuje i zapisuje wynik, zanim ktokolwiek go zobaczy.
func (s *Service) spin(ctx context.Context, q *db.Queries, poll api.Poll) (api.Spin, error) {
	spin, winner, err := draw(poll, s.now())
	if err != nil {
		return api.Spin{}, err
	}
	err = q.InsertSpin(ctx, db.InsertSpinParams{
		PollID: poll.Id, Slices: toJSON(spin.Slices), WinnerOptionID: spin.WinnerOptionId, WinnerLabel: winner,
		TargetAngle: spin.TargetAngle, StartAt: spin.StartAt, DurationMs: spin.DurationMs,
	})
	if err != nil {
		return api.Spin{}, err
	}
	return spin, q.SetPollStatus(ctx, db.SetPollStatusParams{Status: string(api.Finished), ID: poll.Id})
}

func draw(poll api.Poll, now time.Time) (api.Spin, string, error) {
	options := make([]wheel.Option, len(poll.Options))
	byID := map[string]api.PollOption{}
	for i, o := range poll.Options {
		options[i].ID = o.Id
		if o.Percent != nil {
			options[i].Percent = *o.Percent
		}
		byID[o.Id] = o
	}
	var ballots [][]string
	for _, p := range poll.Participants {
		if p.HasVoted {
			ballots = append(ballots, *p.OptionIds)
		}
	}
	parts, err := wheel.Slices(options, ballots)
	if err != nil {
		return api.Spin{}, "", err
	}
	winner, err := wheel.Draw(rand.Reader, parts)
	if err != nil {
		return api.Spin{}, "", err
	}
	spin := api.Spin{
		WinnerOptionId: parts[winner].OptionID,
		TargetAngle:    wheel.TargetAngle(parts, winner, spinTurns, mathrand.Float64()),
		StartAt:        now.Add(countdown).UnixMilli(),
		DurationMs:     spinDuration.Milliseconds(),
	}
	for _, part := range parts {
		weight, _ := part.Weight.Float64()
		o := byID[part.OptionID]
		spin.Slices = append(spin.Slices, api.Slice{OptionId: o.Id, Label: o.Label, Kind: o.Kind, Weight: weight})
	}
	return spin, byID[spin.WinnerOptionId].Label, nil
}

func flag(on bool) int64 {
	if on {
		return 1
	}
	return 0
}

func toJSON(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(fmt.Sprintf("typ nie do zapisania w JSON: %v", err))
	}
	return string(raw)
}
