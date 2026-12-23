package discord

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/Sekanko/VeniceVote/internal/api"
)

// DefaultMessage to gotowa wiadomość, gdy właściciel nie napisał własnej.
const DefaultMessage = "🎡 **{pytanie}**\nWygrywa: **{wynik}** ({udział})\nFrekwencja: {frekwencja}"

// maxShares: tyle opcji wymienia {koło}. Dłuższa lista nie zmieściłaby się w wiadomości.
const maxShares = 10

// Render wstawia w treść dane zakończonej ankiety. Pusta treść oznacza gotową wiadomość.
func Render(message string, poll api.Poll, link string) string {
	if strings.TrimSpace(message) == "" {
		message = DefaultMessage
	}
	slicesByWeight := slices.Clone(poll.Spin.Slices)
	slices.SortStableFunc(slicesByWeight, func(a, b api.Slice) int {
		switch {
		case a.Weight > b.Weight:
			return -1
		case a.Weight < b.Weight:
			return 1
		}
		return 0
	})
	var winner api.Slice
	var shares []string
	for i, s := range slicesByWeight {
		if s.OptionId == poll.Spin.WinnerOptionId {
			winner = s
		}
		if i < maxShares {
			shares = append(shares, plain(s.Label)+" "+share(s.Weight))
		}
	}
	if rest := len(slicesByWeight) - maxShares; rest > 0 {
		shares = append(shares, fmt.Sprintf("i jeszcze %d", rest))
	}
	voted := 0
	for _, p := range poll.Participants {
		if p.HasVoted {
			voted++
		}
	}
	turnout := 0.0
	if poll.EligibleCount > 0 {
		turnout = float64(voted) / float64(poll.EligibleCount)
	}
	// Jedno przejście: nazwa opcji „{link}” zostanie zwykłym tekstem.
	return strings.NewReplacer(
		"{pytanie}", plain(poll.Title),
		"{wynik}", plain(winner.Label),
		"{udział}", share(winner.Weight),
		"{frekwencja}", fmt.Sprintf("%s (%d z %d uprawnionych)", share(turnout), voted, poll.EligibleCount),
		"{koło}", strings.Join(shares, ", "),
		"{link}", link,
	).Replace(message)
}

// share zapisuje udział tak samo jak strona, np. „37,5%”.
func share(weight float64) string {
	s := strconv.FormatFloat(weight*100, 'f', 1, 64)
	return strings.Replace(strings.TrimSuffix(s, ".0"), ".", ",", 1) + "%"
}

// plain odbiera znaczenie znakom formatowania, żeby tytuł i nazwy opcji wyglądały jak na stronie.
func plain(s string) string {
	var b strings.Builder
	for _, r := range strings.Join(strings.Fields(s), " ") {
		if strings.ContainsRune("\\*_~`|<>[]()#-+@:", r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}
