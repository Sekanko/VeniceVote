// Package wheel liczy udziały w kole, losuje zwycięzcę i wyznacza kąt zatrzymania.
//
// Każda osoba ma równy udział: kto wybrał k opcji, daje każdej 1/k swojego. Opcje specjalne mają stały
// procent, a głosujący dzielą się resztą. Liczymy na ułamkach, więc zaokrąglenia nie zmieniają szans.
package wheel

import (
	"crypto/rand"
	"errors"
	"io"
	"math"
	"math/big"
)

type Option struct {
	ID      string
	Percent int // 0 = opcja zwykła
}

type Slice struct {
	OptionID string
	Weight   *big.Rat // suma wszystkich to dokładnie 1
}

var ErrNoVotes = errors.New("nikt nie zagłosował")

// Slices zwraca wycinki w kolejności opcji. Opcje bez głosów nie trafiają na koło.
// ballots to wybory kolejnych osób: niepuste, bez powtórzeń, tylko opcje zwykłe.
func Slices(options []Option, ballots [][]string) ([]Slice, error) {
	if len(ballots) == 0 {
		return nil, ErrNoVotes
	}
	pool := int64(100)
	for _, o := range options {
		pool -= int64(o.Percent)
	}
	if pool <= 0 {
		return nil, errors.New("opcje specjalne zajmują całe koło")
	}
	votes := map[string]*big.Rat{}
	for _, ballot := range ballots {
		share := big.NewRat(pool, 100*int64(len(ballots))*int64(len(ballot)))
		for _, id := range ballot {
			if votes[id] == nil {
				votes[id] = new(big.Rat)
			}
			votes[id].Add(votes[id], share)
		}
	}
	var slices []Slice
	for _, o := range options {
		if o.Percent > 0 {
			slices = append(slices, Slice{o.ID, big.NewRat(int64(o.Percent), 100)})
		} else if votes[o.ID] != nil {
			slices = append(slices, Slice{o.ID, votes[o.ID]})
		}
	}
	return slices, nil
}

// Draw losuje indeks wycinka z prawdopodobieństwem równym jego udziałowi.
// Wspólny mianownik to liczba losów w urnie, więc losujemy liczbę całkowitą.
func Draw(random io.Reader, slices []Slice) (int, error) {
	tickets := big.NewInt(1)
	for _, s := range slices {
		gcd := new(big.Int).GCD(nil, nil, tickets, s.Weight.Denom())
		tickets.Mul(tickets, new(big.Int).Quo(s.Weight.Denom(), gcd))
	}
	ticket, err := rand.Int(random, tickets)
	if err != nil {
		return 0, err
	}
	for i, s := range slices {
		owned := new(big.Int).Mul(s.Weight.Num(), new(big.Int).Quo(tickets, s.Weight.Denom()))
		if ticket.Cmp(owned) < 0 {
			return i, nil
		}
		ticket.Sub(ticket, owned)
	}
	return 0, errors.New("udziały nie sumują się do całości")
}

// TargetAngle zwraca obrót koła w radianach, zgodnie z ruchem wskazówek, po którym wskaźnik na godzinie 12
// stoi na wycinku winner. Wycinki leżą od godziny 12 zgodnie z ruchem wskazówek.
// spot (0..1) wybiera miejsce wewnątrz wycinka; brzegi omijamy, żeby wynik nie budził wątpliwości.
func TargetAngle(slices []Slice, winner, turns int, spot float64) float64 {
	const edge = 0.08
	before := new(big.Rat)
	for _, s := range slices[:winner] {
		before.Add(before, s.Weight)
	}
	start, _ := before.Float64()
	width, _ := slices[winner].Weight.Float64()
	at := start + width*(edge+(1-2*edge)*spot)
	return 2 * math.Pi * (float64(turns) + 1 - at)
}
