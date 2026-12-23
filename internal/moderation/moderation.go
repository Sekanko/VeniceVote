// Package moderation przyjmuje zgłoszenia nielegalnych treści i wykonuje decyzje administratora.
//
// Realizuje art. 16 i 17 aktu o usługach cyfrowych (rozporządzenie 2022/2065): zgłosić może każdy,
// zgłaszający dostaje potwierdzenie i decyzję, a autor usuniętej treści uzasadnienie.
package moderation

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/mail"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Sekanko/VeniceVote/internal/api"
	"github.com/Sekanko/VeniceVote/internal/apperr"
	"github.com/Sekanko/VeniceVote/internal/limit"
	outbox "github.com/Sekanko/VeniceVote/internal/mail"
	"github.com/Sekanko/VeniceVote/internal/store"
	"github.com/Sekanko/VeniceVote/internal/store/db"
)

const (
	// Retention: tyle trzymamy rozpatrzone zgłoszenia. Tę liczbę podaje strona „Prywatność”.
	Retention = 12  // miesięcy
	maxOpen   = 500 // lista administratora (ListReports) musi zmieścić wszystkie

	// alertsAtOnce: tyle powiadomień dostaje od razu administrator, potem najwyżej jedno na 6 minut.
	alertsAtOnce = 10
)

// Room to otwarte pokoje, w których treść trzeba usunąć także z ekranu.
type Room interface {
	Changed(pollID string)
	Reload(pollID string)
}

type Service struct {
	st        *store.Store
	room      Room
	mail      *outbox.Outbox
	publicURL string

	// confirmations pilnuje, żeby formularz nie zasypał cudzej skrzynki, a allConfirmations, żeby nie zablokował poczty.
	confirmations, allConfirmations, alerts *limit.PerUser
}

func New(st *store.Store, room Room, mail *outbox.Outbox, publicURL string) *Service {
	return &Service{
		st: st, room: room, mail: mail, publicURL: publicURL,
		confirmations: limit.New(5.0/(24*3600), 5), allConfirmations: limit.New(20.0/3600, 20),
		alerts: limit.New(10.0/3600, alertsAtOnce),
	}
}

var categories = map[api.ReportCategory]string{
	api.Hate: "nienawiść lub obrażanie", api.Threats: "groźby lub nękanie", api.Privacy: "cudze dane lub wizerunek",
	api.Sexual: "treści seksualne", api.Minors: "krzywdzenie dzieci", api.Spam: "spam lub oszustwo", api.Other: "inne",
}

func text(v *string) string {
	if v == nil {
		return ""
	}
	return strings.TrimSpace(*v)
}

func between(s string, least, most int) bool {
	n := utf8.RuneCountInString(s)
	return n >= least && n <= most
}

func (s *Service) Submit(ctx context.Context, in api.ReportInput) (int64, error) {
	reason, location, name, email := strings.TrimSpace(in.Reason), text(in.Location), text(in.Name), text(in.Email)
	pollID, messageID := text(in.PollId), text(in.MessageId)
	switch _, known := categories[in.Category]; {
	case !known:
		return 0, apperr.Invalid("Wybierz, czego dotyczy zgłoszenie.")
	case !between(reason, 10, 2000):
		return 0, apperr.Invalid("Napisz, dlaczego ta treść jest niedozwolona: od 10 do 2000 znaków.")
	case !between(location, 0, 500) || !between(pollID, 0, 100) || !between(messageID, 0, 100):
		return 0, apperr.Invalid("Opis miejsca może mieć najwyżej 500 znaków.")
	case pollID == "" && location == "":
		return 0, apperr.Invalid("Napisz, gdzie jest ta treść, najlepiej podając link.")
	case !between(name, 0, 100):
		return 0, apperr.Invalid("Imię i nazwisko mogą mieć najwyżej 100 znaków.")
	case !in.GoodFaith:
		return 0, apperr.Invalid("Potwierdź, że zgłoszenie jest zgodne z prawdą.")
	}
	if email != "" {
		if parsed, err := mail.ParseAddress(email); err != nil || parsed.Address != email || len(email) > 254 {
			return 0, apperr.Invalid("Sprawdź adres e-mail.")
		}
	}

	// Regulamin obiecuje potwierdzenie każdemu, kto poda adres, więc bez możliwości wysłania go nie przyjmujemy adresu.
	if email != "" && (!s.confirmations.Allow(mailbox(email)) || !s.allConfirmations.Allow("")) {
		return 0, errNoConfirmation
	}
	var number int64
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		open, err := q.CountOpenReports(ctx)
		if err != nil {
			return err
		}
		if open >= maxOpen {
			return &apperr.Error{Status: 503, Code: "too_many_reports", Message: "Formularz jest przeciążony. Napisz na " + s.mail.Contact() + "."}
		}
		content, author, err := snapshot(ctx, q, pollID, messageID)
		if err != nil {
			return err
		}
		if pollID != "" {
			location = strings.TrimSpace(s.publicURL + "/polls/" + pollID + "\n" + location)
		}
		number, err = q.InsertReport(ctx, db.InsertReportParams{
			Category: string(in.Category), Reason: reason, Location: location, PollID: pollID, MessageID: messageID,
			Content: content, AuthorID: author, Name: name, Email: email, CreatedAt: time.Now().UnixMilli(),
		})
		if err != nil {
			return err
		}
		if s.alerts.Allow("") {
			err = s.mail.Add(ctx, q, s.mail.Contact(), fmt.Sprintf("VeniceVote: zgłoszenie nr %d (%s)", number, categories[in.Category]),
				fmt.Sprintf("Nowe zgłoszenie treści czeka na decyzję:\n%s/reports\n\n"+
					"Od chwili otrzymania zgłoszenia oczywiście nielegalną treść trzeba usunąć niezwłocznie.\n\n"+
					"Gdy zgłoszeń przychodzi bardzo dużo, o części nie piszemy osobno. Wszystkie są na liście.\n", s.publicURL))
		}
		if err != nil || email == "" {
			return err
		}
		return s.mail.Add(ctx, q, email, fmt.Sprintf("VeniceVote: przyjęliśmy zgłoszenie nr %d", number),
			fmt.Sprintf("Dzień dobry,\n\npotwierdzamy otrzymanie zgłoszenia treści nr %d. Rozpatrzy je człowiek, bez automatów. "+
				"O decyzji napiszemy na ten adres.\n\nJeśli ktoś podał Twój adres bez Twojej wiedzy, odpisz na tę wiadomość.\n\nVeniceVote\n%s\n",
				number, s.publicURL))
	})
	if err == nil {
		s.mail.Wake()
	}
	return number, err
}

var errNoConfirmation = &apperr.Error{Status: 429, Code: "too_many_confirmations",
	Message: "Nie możemy teraz wysłać kolejnego potwierdzenia. Usuń adres e-mail i wyślij zgłoszenie bez niego."}

// mailbox to skrzynka, do której trafia adres: wielkość liter i dopisek po „+” zwykle nic nie zmieniają.
func mailbox(email string) string {
	name, domain, _ := strings.Cut(strings.ToLower(email), "@")
	name, _, _ = strings.Cut(name, "+")
	return name + "@" + domain
}

// snapshot kopiuje zgłoszoną treść. Pusta kopia oznacza, że treści już nie ma.
func snapshot(ctx context.Context, q *db.Queries, pollID, messageID string) (content string, author sql.NullString, err error) {
	if pollID == "" {
		return "", author, nil
	}
	if messageID != "" {
		message, err := q.GetMessage(ctx, db.GetMessageParams{ID: messageID, PollID: pollID})
		if errors.Is(err, sql.ErrNoRows) {
			return "", author, nil
		}
		return message.Body, sql.NullString{String: message.UserID, Valid: err == nil}, err
	}
	poll, err := q.GetPoll(ctx, pollID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", author, nil
	}
	if err != nil {
		return "", author, err
	}
	options, err := q.ListOptions(ctx, pollID)
	lines := []string{poll.Poll.Title}
	for _, option := range options {
		lines = append(lines, "• "+option.Label)
	}
	return strings.Join(lines, "\n"), sql.NullString{String: poll.Poll.OwnerID, Valid: true}, err
}

// List zwraca zgłoszenia, najdłużej czekające na górze. Mieszczą się tu wszystkie otwarte, bo jest ich najwyżej maxOpen.
func (s *Service) List(ctx context.Context) ([]api.Report, error) {
	rows, err := s.st.ListReports(ctx)
	reports := make([]api.Report, 0, len(rows))
	for _, row := range rows {
		r := row.Report
		report := api.Report{
			Number: r.Number, Category: api.ReportCategory(r.Category), Reason: r.Reason, Location: r.Location, Content: r.Content,
			HasTarget: r.PollID != "", WholePoll: r.PollID != "" && r.MessageID == "", Author: row.AuthorName.String, Name: r.Name, Email: r.Email, CreatedAt: r.CreatedAt,
			Statement: r.Statement, Removed: r.Removed != 0,
		}
		if r.DecidedAt.Valid {
			decision := api.ReportDecision(r.Decision.String)
			report.Decision, report.DecidedAt = &decision, &r.DecidedAt.Int64
		}
		reports = append(reports, report)
	}
	return reports, err
}

func (s *Service) Decide(ctx context.Context, number int64, in api.DecisionInput) error {
	statement := strings.TrimSpace(in.Statement)
	if !in.Decision.Valid() {
		return apperr.Invalid("Nieznana decyzja.")
	}
	if !between(statement, 10, 2000) {
		return apperr.Invalid("Uzasadnienie musi mieć od 10 do 2000 znaków.")
	}
	var report db.Report
	var removed int64
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		var err error
		report, err = q.GetReport(ctx, number)
		if errors.Is(err, sql.ErrNoRows) {
			return apperr.NotFound
		}
		if err != nil {
			return err
		}
		if report.DecidedAt.Valid {
			return apperr.Conflict("already_decided", "To zgłoszenie jest już rozpatrzone.")
		}
		switch {
		case in.Decision != api.Upheld || report.PollID == "":
		case report.MessageID != "":
			removed, err = q.DeleteMessage(ctx, db.DeleteMessageParams{ID: report.MessageID, PollID: report.PollID})
		default:
			removed, err = q.DeletePoll(ctx, report.PollID)
		}
		if err != nil {
			return err
		}
		err = q.DecideReport(ctx, db.DecideReportParams{
			Decision: sql.NullString{String: string(in.Decision), Valid: true}, Statement: statement,
			DecidedAt: sql.NullInt64{Int64: time.Now().UnixMilli(), Valid: true}, Removed: removed, Number: number,
		})
		if err != nil || report.Email == "" {
			return err
		}
		return s.mail.Add(ctx, q, report.Email, fmt.Sprintf("VeniceVote: decyzja w sprawie zgłoszenia nr %d", number),
			fmt.Sprintf("Dzień dobry,\n\n%s\n\nUzasadnienie:\n%s\n\nDecyzję podjął człowiek, bez automatów. "+
				"Jeśli się z nią nie zgadzasz, w ciągu 6 miesięcy odpisz na tę wiadomość, a rozpatrzymy sprawę ponownie. "+
				"Możesz też złożyć skargę do Prezesa Urzędu Komunikacji Elektronicznej albo pójść do sądu.\n\nVeniceVote\n%s/terms\n",
				outcome(in.Decision, removed > 0), statement, s.publicURL))
	})
	if err != nil {
		return err
	}
	s.mail.Wake()
	if removed > 0 && report.MessageID != "" {
		s.room.Reload(report.PollID)
	} else if removed > 0 {
		s.room.Changed(report.PollID)
	}
	return nil
}

func outcome(decision api.ReportDecision, removed bool) string {
	switch {
	case removed:
		return "uznaliśmy Twoje zgłoszenie i usunęliśmy wskazaną treść."
	case decision == api.Upheld:
		return "uznaliśmy Twoje zgłoszenie."
	default:
		return "nie uznaliśmy Twojego zgłoszenia, więc wskazana treść zostaje."
	}
}

// Removals to usunięte treści tej osoby, których uzasadnienia jeszcze nie zamknęła.
func (s *Service) Removals(ctx context.Context, userID string) ([]api.Removal, error) {
	rows, err := s.st.ListRemovals(ctx, sql.NullString{String: userID, Valid: true})
	removals := make([]api.Removal, 0, len(rows))
	for _, r := range rows {
		removals = append(removals, api.Removal{
			Number: r.Number, Content: r.Content, Message: r.MessageID != "", Statement: r.Statement, DecidedAt: r.DecidedAt.Int64,
		})
	}
	return removals, err
}

func (s *Service) Dismiss(ctx context.Context, userID string, number int64) error {
	n, err := s.st.DismissRemoval(ctx, db.DismissRemovalParams{
		DismissedAt: sql.NullInt64{Int64: time.Now().UnixMilli(), Valid: true}, Number: number,
		AuthorID: sql.NullString{String: userID, Valid: true},
	})
	if err == nil && n == 0 {
		return apperr.NotFound
	}
	return err
}

// CleanUp usuwa zgłoszenia, których okres przechowywania minął.
func (s *Service) CleanUp(ctx context.Context) error {
	limit := time.Now().AddDate(0, -Retention, 0).UnixMilli()
	return s.st.DeleteOldReports(ctx, sql.NullInt64{Int64: limit, Valid: true})
}
