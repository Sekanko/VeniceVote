package wheel

import (
	"crypto/rand"
	"errors"
	"fmt"
	"math"
	"math/big"
	mathrand "math/rand/v2"
	"testing"
)

func weights(t *testing.T, options []Option, ballots [][]string) map[string]string {
	t.Helper()
	slices, err := Slices(options, ballots)
	if err != nil {
		t.Fatal(err)
	}
	got, sum := map[string]string{}, new(big.Rat)
	for _, s := range slices {
		got[s.OptionID] = s.Weight.RatString()
		sum.Add(sum, s.Weight)
	}
	if sum.RatString() != "1" {
		t.Fatalf("udziały sumują się do %s", sum.RatString())
	}
	return got
}

func equal(t *testing.T, got, want map[string]string) {
	t.Helper()
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("udziały %v, oczekiwano %v", got, want)
	}
}

func TestEveryPersonHasAnEqualShare(t *testing.T) {
	options := []Option{{ID: "pizza"}, {ID: "sushi"}, {ID: "burger"}, {ID: "kebab"}, {ID: "nikt"}}
	ballots := [][]string{{"pizza"}, {"sushi", "burger", "kebab"}}
	equal(t, weights(t, options, ballots), map[string]string{"pizza": "1/2", "sushi": "1/6", "burger": "1/6", "kebab": "1/6"})
}

func TestSpecialOptionsKeepTheirShare(t *testing.T) {
	options := []Option{{ID: "pizza"}, {ID: "sushi"}, {ID: "burger"}, {ID: "kebab"}, {ID: "doża", Percent: 10}}
	ballots := [][]string{{"pizza"}, {"sushi", "burger", "kebab"}}
	equal(t, weights(t, options, ballots), map[string]string{
		"pizza": "9/20", "sushi": "3/20", "burger": "3/20", "kebab": "3/20", "doża": "1/10",
	})
}

func TestNoVotes(t *testing.T) {
	if _, err := Slices([]Option{{ID: "a"}, {ID: "b", Percent: 50}}, nil); !errors.Is(err, ErrNoVotes) {
		t.Fatalf("err = %v", err)
	}
}

func TestDrawFollowsTheWeights(t *testing.T) {
	slices, err := Slices(
		[]Option{{ID: "a"}, {ID: "b"}, {ID: "c"}, {ID: "s", Percent: 7}},
		[][]string{{"a"}, {"a", "b"}, {"a", "b", "c"}})
	if err != nil {
		t.Fatal(err)
	}
	const draws = 100_000
	hits := make([]int, len(slices))
	for range draws {
		i, err := Draw(rand.Reader, slices)
		if err != nil {
			t.Fatal(err)
		}
		hits[i]++
	}
	for i, s := range slices {
		want, _ := s.Weight.Float64()
		if got := float64(hits[i]) / draws; math.Abs(got-want) > 0.01 {
			t.Errorf("%s: częstość %.4f, udział %.4f", s.OptionID, got, want)
		}
	}
}

// under czyta koło tak jak człowiek: który wycinek jest pod wskaźnikiem po obrocie o angle.
func under(slices []Slice, angle float64) int {
	position := math.Mod(1-math.Mod(angle/(2*math.Pi), 1), 1)
	var end float64
	for i, s := range slices {
		w, _ := s.Weight.Float64()
		if end += w; position < end {
			return i
		}
	}
	return len(slices) - 1
}

func TestPointerStopsOnTheWinner(t *testing.T) {
	for range 1000 {
		options := make([]Option, 2+mathrand.IntN(20))
		for i := range options {
			options[i].ID = fmt.Sprint(i)
		}
		options = append(options, Option{ID: "s", Percent: 1 + mathrand.IntN(99)})
		var ballots [][]string
		for range 1 + mathrand.IntN(8) {
			var ballot []string
			for _, i := range mathrand.Perm(len(options) - 1)[:1+mathrand.IntN(len(options)-1)] {
				ballot = append(ballot, options[i].ID)
			}
			ballots = append(ballots, ballot)
		}
		slices, err := Slices(options, ballots)
		if err != nil {
			t.Fatal(err)
		}
		winner, err := Draw(rand.Reader, slices)
		if err != nil {
			t.Fatal(err)
		}
		angle := TargetAngle(slices, winner, 6, mathrand.Float64())
		if got := under(slices, angle); got != winner {
			t.Fatalf("wskaźnik na %d, zwycięzca %d, kąt %f, wycinki %v", got, winner, angle, slices)
		}
		if turns := angle / (2 * math.Pi); turns < 6 || turns > 7 {
			t.Fatalf("%.2f obrotów", turns)
		}
	}
}
