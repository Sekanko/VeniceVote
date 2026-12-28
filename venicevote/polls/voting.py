"""Głosowanie, dołączanie, obserwowanie i odrzucanie zaproszeń."""

from collections.abc import Callable

from venicevote.accounts.models import User
from venicevote.core.errors import Conflict, Forbidden, Invalid, NotFound
from venicevote.polls.access import any_votes, joinable, must_vote_first, voter, watches
from venicevote.polls.models import Poll
from venicevote.polls.problems import (
    ALREADY_VOTED,
    ENTRIES_CLOSED,
    MANY_OBSERVERS,
    NOT_PARTICIPANT,
    VOTES_SEEN,
    VOTING_CLOSED,
)
from venicevote.polls.service import Polls
from venicevote.polls.validation import MAX_OBSERVERS, allows


class Voting:
    def __init__(self, polls: Polls) -> None:
        self._polls, self._repository, self._events = polls, polls.repository, polls.events

    def vote(self, user: User, poll_id: str, option_ids: list[str]) -> Poll:
        # Najpierw miejsce w pokoju: inaczej ostatni głos uruchomiłby koło, zanim głosujący tam dotrze.
        if must_vote_first(self._polls.get(user.id, poll_id), user.id):
            self._events.voter_coming.send(poll_id, user)

        def change(poll: Poll) -> None:
            me = voter(poll, user.id)
            if me is None:
                raise Forbidden(*NOT_PARTICIPANT)
            if me.has_voted:
                raise Conflict(*ALREADY_VOTED)
            if poll.status != "voting":
                raise Conflict(*VOTING_CLOSED)
            basic = {option.id for option in poll.options if option.kind == "basic"}
            if not allows(me.vote_rule or poll.vote_rule, len(option_ids), len(basic)):
                raise Invalid("Liczba zaznaczonych opcji nie zgadza się z zasadami ankiety.")
            if len(set(option_ids)) != len(option_ids) or not basic.issuperset(option_ids):
                raise Invalid("Ankieta się zmieniła. Odśwież stronę i zagłosuj ponownie.")
            self._repository.add_ballot(poll_id, user.id, option_ids)

        poll = self._polls.change(user.id, poll_id, change)
        self._events.lists_changed.send([user.id])  # zaproszenie znika też z pozostałych kart tej osoby
        return poll

    def join(self, user_id: str, poll_id: str) -> Poll:
        """Dopisuje do głosujących osobę, która sama dołącza do publicznej ankiety, albo obserwatora."""

        def find() -> Poll:
            poll = self._polls.load(poll_id)
            if not poll.public and not voter(poll, user_id) and not watches(poll, user_id):
                raise NotFound
            return poll

        return self._enter(user_id, find, by_link=False)

    def accept_invite(self, user_id: str, token: str) -> Poll:
        """Dopisuje do głosujących osobę, która otworzyła link z zaproszeniem."""

        def find() -> Poll:
            return self._polls.load(self._repository.id_of_invite(token))

        return self._enter(user_id, find, by_link=True)

    def _enter(self, user_id: str, find: Callable[[], Poll], *, by_link: bool) -> Poll:
        with self._repository.tx():
            poll = find()
            watching = watches(poll, user_id)
            if voter(poll, user_id) or (by_link and watching):
                return poll  # drugie kliknięcie albo właściciel, który sprawdza własny link
            if watching and poll.status != "voting":
                raise Conflict(*VOTING_CLOSED)
            if watching and any_votes(poll):
                raise Conflict(*VOTES_SEEN)
            if not watching and not joinable(poll):
                raise Forbidden(*ENTRIES_CLOSED)
            self._polls.add_voter(poll, user_id)
            poll = self._polls.load(poll.id)
        self._events.changed.send(poll.id)
        return poll

    def observe(self, user_id: str, poll_id: str) -> Poll:
        """Zmienia zaproszoną osobę w obserwatora.

        W publicznej ankiecie może nim zostać każdy, póki trwają zapisy.
        """
        with self._repository.tx():
            poll = self._polls.load(poll_id)
            me = voter(poll, user_id)
            if watches(poll, user_id):  # np. drugie kliknięcie
                return poll
            if me is None and not poll.public:
                raise NotFound
            if me is None and not joinable(poll):
                raise Forbidden(*ENTRIES_CLOSED)
            if me is not None and me.has_voted:
                raise Conflict(*ALREADY_VOTED)
            if poll.status != "voting":
                raise Conflict(*VOTING_CLOSED)
            self._repository.remove_participant(poll_id, user_id)
            self._repository.remove_decline(poll_id, user_id)
            if poll.owner.id != user_id:
                if len(poll.observers) >= MAX_OBSERVERS:
                    raise Conflict(*MANY_OBSERVERS)
                self._repository.add_observer(poll_id, user_id)
            poll = self._polls.load(poll_id)
        self._events.changed.send(poll_id)
        self._events.lists_changed.send([user_id])  # zaproszenie znika też z pozostałych kart
        return poll

    def decline(self, user_id: str, poll_id: str) -> None:
        """Usuwa z głosujących osobę, która odrzuca zaproszenie."""
        with self._repository.tx():
            poll = self._polls.get(user_id, poll_id)
            me = voter(poll, user_id)
            if me is None:
                raise Forbidden(*NOT_PARTICIPANT)
            if me.has_voted:
                raise Conflict(*ALREADY_VOTED)
            if poll.status != "voting":
                raise Conflict(*VOTING_CLOSED)
            self._repository.remove_participant(poll_id, user_id)
            self._repository.add_decline(poll_id, user_id)
        self._events.changed.send(poll_id)
        self._events.lists_changed.send([user_id])
