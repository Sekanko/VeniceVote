"""Losowanie: kiedy koło może ruszyć i jaki będzie wynik. Samo liczenie jest w wheel.py."""

import secrets
from collections.abc import Callable

from venicevote.core.clock import now_ms
from venicevote.core.errors import Conflict
from venicevote.polls import wheel
from venicevote.polls.access import any_votes
from venicevote.polls.models import Poll, Slice, Spin
from venicevote.polls.problems import ALREADY_FINISHED, NO_VOTES
from venicevote.polls.service import Polls

COUNTDOWN_MS = 3_000
SPIN_MS = 9_000
SPIN_TURNS = 7


class Draws:
    def __init__(self, polls: Polls) -> None:
        self._polls, self._repository = polls, polls.repository

    def spin(self, user_id: str, poll_id: str) -> Poll:
        """Uruchamia koło na żądanie właściciela, bez czekania na brakujące głosy i gotowość."""

        def change(poll: Poll) -> None:
            if poll.status not in ("voting", "closed"):
                raise Conflict(*ALREADY_FINISHED)
            if not any_votes(poll):
                raise Conflict(*NO_VOTES)
            self._spin(poll)

        return self._polls.change_owned(user_id, poll_id, change)

    def spin_if(self, poll_id: str, ready: Callable[[Poll], bool]) -> tuple[Poll, bool]:
        """Losuje wynik, jeśli ankieta jest na to gotowa, a ready potwierdzi gotowość graczy.

        Zwraca ankietę i informację, czy koło właśnie ruszyło.
        """
        with self._repository.tx():
            poll = self._polls.load(poll_id)
            complete = all(p.has_voted for p in poll.participants)
            waiting = poll.status == "closed" or (poll.status == "voting" and complete)
            if not waiting or not any_votes(poll) or not ready(poll):
                return poll, False
            spin = self._spin(poll)
        return poll.model_copy(update={"status": "finished", "spin": spin}), True

    def _spin(self, poll: Poll) -> Spin:
        """Losuje i zapisuje wynik, zanim ktokolwiek go zobaczy."""
        spin = _draw(poll, now_ms())
        self._repository.add_spin(poll.id, spin)
        self._repository.set_status(poll.id, "finished")
        return spin


def _draw(poll: Poll, now: int) -> Spin:
    options = {option.id: option for option in poll.options}
    parts = wheel.shares(
        {option.id: option.percent or 0 for option in poll.options},
        [p.option_ids for p in poll.participants if p.option_ids],
    )
    winner = wheel.draw(parts)
    return Spin(
        slices=[
            Slice(option_id=key, label=options[key].label, kind=options[key].kind, weight=float(share))
            for key, share in parts
        ],
        winner_option_id=parts[winner][0],
        target_angle=wheel.target_angle(parts, winner, SPIN_TURNS, secrets.SystemRandom().random()),
        start_at=now + COUNTDOWN_MS,
        duration_ms=SPIN_MS,
    )
