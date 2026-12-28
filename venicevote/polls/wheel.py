"""Udziały w kole, losowanie zwycięzcy i kąt zatrzymania.

Każda osoba ma równy udział: kto wybrał k opcji, daje każdej 1/k swojego. Opcje specjalne mają stały procent, a
głosujący dzielą się resztą. Liczymy na ułamkach, więc zaokrąglenia nie zmieniają szans.
"""

import math
import secrets
from collections import defaultdict
from collections.abc import Mapping, Sequence
from fractions import Fraction

type Shares = list[tuple[str, Fraction]]  # id opcji i udział; suma wszystkich to dokładnie 1

EDGE = 0.08  # brzegi wycinka omijamy, żeby wynik nie budził wątpliwości


def shares(options: Mapping[str, int], ballots: Sequence[Sequence[str]]) -> Shares:
    """Wycinki w kolejności opcji. Opcje bez głosów nie trafiają na koło.

    options: procent każdej opcji, 0 = zwykła. ballots: wybory kolejnych osób, niepuste i bez powtórzeń.
    """
    if not ballots:
        raise ValueError("nikt nie zagłosował")
    pool = Fraction(100 - sum(options.values()), 100)
    if pool <= 0:
        raise ValueError("opcje specjalne zajmują całe koło")
    votes: dict[str, Fraction] = defaultdict(Fraction)
    for ballot in ballots:
        for option in ballot:
            votes[option] += pool / len(ballots) / len(ballot)
    return [
        (option, Fraction(percent, 100) if percent else votes[option])
        for option, percent in options.items()
        if percent or option in votes
    ]


def draw(parts: Shares) -> int:
    """Losuje indeks wycinka z prawdopodobieństwem równym jego udziałowi."""
    tickets = math.lcm(*(share.denominator for _, share in parts))
    ticket = secrets.randbelow(tickets)
    for i, (_, share) in enumerate(parts):
        ticket -= int(share * tickets)
        if ticket < 0:
            return i
    raise ValueError("udziały nie sumują się do całości")


def target_angle(parts: Shares, winner: int, turns: int, spot: float) -> float:
    """Obrót koła w radianach, po którym wskaźnik na godzinie 12 stoi na wycinku winner.

    Koło kręci się i ma wycinki zgodnie z ruchem wskazówek, od godziny 12. spot (0..1) wybiera miejsce w wycinku.
    """
    start = float(sum((share for _, share in parts[:winner]), Fraction()))
    at = start + float(parts[winner][1]) * (EDGE + (1 - 2 * EDGE) * spot)
    return 2 * math.pi * (turns + 1 - at)
