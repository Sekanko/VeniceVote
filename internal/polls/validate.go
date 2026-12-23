package polls

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Sekanko/VeniceVote/internal/api"
	"github.com/Sekanko/VeniceVote/internal/apperr"
)

const (
	maxTitle        = 120
	maxLabel        = 80
	maxBasic        = 30
	maxSpecial      = 10
	maxParticipants = 100
	maxSpecialShare = 99
	maxMessage      = 1000
	maxUserID       = 64 // z zapasem: SekankoAuth nadaje UUID
)

// text przycina odstępy i pilnuje długości liczonej w znakach.
func text(value, what string, limit int) (string, error) {
	value = strings.TrimSpace(value)
	switch {
	case value == "":
		return "", apperr.Invalid("Uzupełnij pole: " + what + ".")
	case utf8.RuneCountInString(value) > limit:
		return "", apperr.Invalid(fmt.Sprintf("Za długi tekst (%s): najwyżej %d znaków.", what, limit))
	}
	return value, nil
}

// normalize sprawdza ankietę i zwraca ją uporządkowaną. Szablon może nie mieć tytułu ani osób.
func normalize(in api.PollInput, template bool) (api.PollInput, error) {
	out := api.PollInput{Options: []api.OptionInput{}, Participants: []api.ParticipantInput{}, Public: in.Public}
	var err error
	if !template || strings.TrimSpace(in.Title) != "" {
		if out.Title, err = text(in.Title, "tytuł", maxTitle); err != nil {
			return out, err
		}
	}

	basic, special, share := 0, 0, 0
	labels := map[string]bool{}
	for _, o := range in.Options {
		label, err := text(o.Label, "nazwa opcji", maxLabel)
		if err != nil {
			return out, err
		}
		if key := strings.ToLower(label); labels[key] {
			return out, apperr.Invalid("Opcja „" + label + "” się powtarza.")
		} else {
			labels[key] = true
		}
		clean := api.OptionInput{Label: label, Kind: o.Kind}
		switch o.Kind {
		case api.Basic:
			basic++
		case api.Special:
			if o.Percent == nil || *o.Percent < 1 || *o.Percent > maxSpecialShare {
				return out, apperr.Invalid("Opcja specjalna musi mieć od 1 do 99%.")
			}
			special++
			share += *o.Percent
			clean.Percent = o.Percent
		default:
			return out, apperr.Invalid("Nieznany rodzaj opcji.")
		}
		out.Options = append(out.Options, clean)
	}
	switch {
	case basic < 2:
		return out, apperr.Invalid("Dodaj co najmniej 2 opcje zwykłe.")
	case basic > maxBasic || special > maxSpecial:
		return out, apperr.Invalid(fmt.Sprintf("Najwyżej %d opcji zwykłych i %d specjalnych.", maxBasic, maxSpecial))
	case share > maxSpecialShare:
		return out, apperr.Invalid("Opcje specjalne mogą zajmować łącznie najwyżej 99% koła.")
	}

	if out.VoteRule, err = normalizeRule(in.VoteRule, basic); err != nil {
		return out, err
	}

	if len(in.Participants) > maxParticipants {
		return out, apperr.Invalid(fmt.Sprintf("Najwyżej %d osób.", maxParticipants))
	}
	seen := map[string]bool{}
	for _, p := range in.Participants {
		if p.UserId == "" || len(p.UserId) > maxUserID { // szablon zapisuje id bez szukania osoby w bazie
			return out, apperr.Invalid("Nieprawidłowy identyfikator osoby.")
		}
		if seen[p.UserId] {
			return out, apperr.Invalid("Ta sama osoba jest przypisana dwa razy.")
		}
		seen[p.UserId] = true
		clean := api.ParticipantInput{UserId: p.UserId}
		if p.VoteRule != nil {
			rule, err := normalizeRule(*p.VoteRule, basic)
			if err != nil {
				return out, err
			}
			clean.VoteRule = &rule
		}
		out.Participants = append(out.Participants, clean)
	}
	if len(out.Participants) == 0 && !template && !in.Public {
		return out, apperr.Invalid("Przypisz co najmniej jedną osobę.")
	}

	if in.Discord != nil {
		target := *in.Discord
		if !snowflake(target.GuildId) || !snowflake(target.ChannelId) {
			return out, apperr.Invalid("Wybierz kanał na Discordzie.")
		}
		if target.Message, err = CleanMessage(target.Message); err != nil {
			return out, err
		}
		out.Discord = &target
	}
	return out, nil
}

// CleanMessage sprawdza własną treść wiadomości na Discorda. Pusta oznacza gotową.
func CleanMessage(message string) (string, error) {
	message = strings.TrimSpace(message)
	if utf8.RuneCountInString(message) > maxMessage {
		return "", apperr.Invalid(fmt.Sprintf("Za długa wiadomość na Discorda: najwyżej %d znaków.", maxMessage))
	}
	return message, nil
}

// snowflake: Discord nadaje identyfikatory z samych cyfr.
func snowflake(id string) bool {
	return id != "" && len(id) <= 20 && strings.Trim(id, "0123456789") == ""
}

func normalizeRule(rule api.VoteRule, basic int) (api.VoteRule, error) {
	counts := slices.Clone(rule.Counts)
	slices.Sort(counts)
	counts = slices.Compact(counts)
	if len(counts) == 0 && !rule.All {
		return rule, apperr.Invalid("Wybierz, ile głosów można oddać.")
	}
	for _, n := range counts {
		if n < 1 || n > basic {
			return rule, apperr.Invalid(fmt.Sprintf("Nie da się oddać %d głosów przy %d opcjach.", n, basic))
		}
	}
	if counts == nil {
		counts = []int{}
	}
	return api.VoteRule{Counts: counts, All: rule.All}, nil
}

func allows(rule api.VoteRule, votes, basic int) bool {
	return slices.Contains(rule.Counts, votes) || (rule.All && votes == basic)
}
