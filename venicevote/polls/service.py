"""Dostęp do ankiet i wspólny sposób ich zmieniania.

Korzystają z tego management.py (właściciel), voting.py (głosujący) i draws.py (losowanie).
"""

from collections.abc import Callable

from venicevote.core.errors import Conflict, Forbidden, NotFound
from venicevote.polls.access import joinable, voter, watches
from venicevote.polls.events import PollEvents
from venicevote.polls.models import Poll
from venicevote.polls.problems import ENTRIES_CLOSED, JOIN_FIRST, NOT_OWNER, POLL_FULL
from venicevote.polls.repository import PollRepository
from venicevote.polls.validation import MAX_PARTICIPANTS


class Polls:
    def __init__(self, repository: PollRepository, events: PollEvents) -> None:
        self.repository, self.events = repository, events

    def load(self, poll_id: str) -> Poll:
        """Cała ankieta, ze wszystkimi głosami i bez sprawdzania dostępu. Przed wysłaniem komukolwiek użyj view."""
        return self.repository.load(poll_id)

    def get(self, user_id: str, poll_id: str) -> Poll:
        """Ankieta dla kogoś, kto ma do niej dostęp.

        Dla obcych prywatna ankieta nie istnieje, a publiczna mówi tylko, czy można dołączyć.
        """
        poll = self.load(poll_id)
        if voter(poll, user_id) or watches(poll, user_id):
            return poll
        if not poll.public:
            raise NotFound
        raise Forbidden(*(JOIN_FIRST if joinable(poll) else ENTRIES_CLOSED))

    def change(self, user_id: str, poll_id: str, change: Callable[[Poll], None]) -> Poll:
        """Wykonuje zmianę na ankiecie, do której user_id ma dostęp, i mówi o tym reszcie aplikacji."""
        with self.repository.tx():
            change(self.get(user_id, poll_id))
            poll = self.load(poll_id)
        self.events.changed.send(poll_id)
        return poll

    def change_owned(self, user_id: str, poll_id: str, change: Callable[[Poll], None]) -> Poll:
        before: list[str] = []

        def owned(poll: Poll) -> None:
            if poll.owner.id != user_id:
                raise Forbidden(*NOT_OWNER)
            before.extend(voters(poll))
            change(poll)

        poll = self.change(user_id, poll_id, owned)
        self.events.lists_changed.send([*before, *voters(poll)])  # także tych, których właściciel usunął
        return poll

    def add_voter(self, poll: Poll, user_id: str) -> None:
        if len(poll.participants) >= MAX_PARTICIPANTS:
            raise Conflict(*POLL_FULL)
        self.repository.add_participant(poll.id, user_id)


def voters(poll: Poll) -> list[str]:
    return [p.user.id for p in poll.participants]
