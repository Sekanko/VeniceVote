package discord

import (
	"strings"
	"testing"

	"github.com/Sekanko/VeniceVote/internal/api"
)

func finished() api.Poll {
	return api.Poll{
		Title: "Co *jemy*?", EligibleCount: 3,
		Participants: []api.Participant{{HasVoted: true}, {HasVoted: true}, {}},
		Spin: &api.Spin{WinnerOptionId: "a", Slices: []api.Slice{
			{OptionId: "b", Label: "Sushi", Weight: 0.125}, {OptionId: "a", Label: "{link}", Weight: 0.5}, {OptionId: "c", Label: "@everyone", Weight: 0.375},
		}},
	}
}

func TestRender(t *testing.T) {
	for message, want := range map[string]string{
		"":                       "🎡 **Co \\*jemy\\*?**\nWygrywa: **{link}** (50%)\nFrekwencja: 66,7% (2 z 3 uprawnionych)",
		"  \n":                   "🎡 **Co \\*jemy\\*?**\nWygrywa: **{link}** (50%)\nFrekwencja: 66,7% (2 z 3 uprawnionych)",
		"**{koło}**":             "**{link} 50%, \\@everyone 37,5%, Sushi 12,5%**",
		"{wynik}: {link} {inne}": "{link}: https://vv/p {inne}",
	} {
		if got := Render(message, finished(), "https://vv/p"); got != want {
			t.Errorf("%q\n  jest:       %q\n  oczekiwano: %q", message, got, want)
		}
	}
}

func TestRenderShortensLongWheel(t *testing.T) {
	poll := finished()
	for range 20 {
		poll.Spin.Slices = append(poll.Spin.Slices, api.Slice{Label: "Inna", Weight: 0.01})
	}
	if got := Render("{koło}", poll, ""); !strings.HasSuffix(got, ", i jeszcze 13") {
		t.Errorf("koniec listy: %q", got)
	}
}
