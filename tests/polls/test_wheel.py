import math
import random
from fractions import Fraction as F

import pytest

from venicevote.polls.wheel import Shares, draw, shares, target_angle

BALLOTS = [["pizza"], ["sushi", "burger", "kebab"]]


def test_every_person_has_an_equal_share() -> None:
    options = dict.fromkeys(["pizza", "sushi", "burger", "kebab", "nikt"], 0)
    assert shares(options, BALLOTS) == [("pizza", F(1, 2)), ("sushi", F(1, 6)), ("burger", F(1, 6)), ("kebab", F(1, 6))]


def test_special_options_keep_their_share() -> None:
    options = {"pizza": 0, "sushi": 0, "burger": 0, "kebab": 0, "doża": 10}
    rest = [(name, F(3, 20)) for name in ("sushi", "burger", "kebab")]
    assert shares(options, BALLOTS) == [("pizza", F(9, 20)), *rest, ("doża", F(1, 10))]


def test_no_votes() -> None:
    with pytest.raises(ValueError, match="nikt nie zagłosował"):
        shares({"a": 0, "b": 50}, [])


def test_draw_follows_the_weights() -> None:
    parts = shares({"a": 0, "b": 0, "c": 0, "s": 7}, [["a"], ["a", "b"], ["a", "b", "c"]])
    draws = 100_000
    hits = [0] * len(parts)
    for _ in range(draws):
        hits[draw(parts)] += 1
    for hit, (_, share) in zip(hits, parts, strict=True):
        assert abs(hit / draws - share) < 0.01


def under(parts: Shares, angle: float) -> int:
    """Czyta koło jak człowiek: który wycinek jest pod wskaźnikiem po obrocie o angle."""
    position = -angle / (2 * math.pi) % 1
    end = 0.0
    for i, (_, share) in enumerate(parts):
        end += float(share)
        if position < end:
            return i
    return len(parts) - 1


def test_pointer_stops_on_the_winner() -> None:
    for _ in range(1000):
        names = [str(i) for i in range(random.randint(2, 21))]
        ballots = [random.sample(names, random.randint(1, len(names))) for _ in range(random.randint(1, 8))]
        parts = shares(dict.fromkeys(names, 0) | {"s": random.randint(1, 99)}, ballots)
        assert sum(share for _, share in parts) == 1
        winner = draw(parts)
        angle = target_angle(parts, winner, 6, random.random())
        assert under(parts, angle) == winner
        assert 6 <= angle / (2 * math.pi) <= 7
