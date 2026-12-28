"""To, co może zrobić z ankietą jej właściciel."""

import secrets

from venicevote.core.clock import now_ms
from venicevote.core.errors import Conflict, Invalid
from venicevote.polls.access import any_votes, voter, watches
from venicevote.polls.channels import Announcement, Channels
from venicevote.polls.models import Poll, PollInput
from venicevote.polls.problems import ALREADY_FINISHED, ALREADY_STARTED, NO_VOTES, VOTES_SEEN, VOTING_CLOSED
from venicevote.polls.service import Polls, voters
from venicevote.polls.validation import normalize

MAX_POLLS_PER_DAY = 50  # chroni wspólny dysk i pulpity osób, które ktoś przypisuje do ankiet
DAY_MS = 24 * 3600 * 1000


class PollManagement:
    def __init__(self, polls: Polls, channels: Channels) -> None:
        self._polls, self._repository, self._events = polls, polls.repository, polls.events
        self._channels = channels

    async def create(self, user_id: str, data: PollInput) -> Poll:
        data = normalize(data)
        announcement = await self._resolve(user_id, data)
        with self._repository.tx():
            if self._repository.created_since(user_id, now_ms() - DAY_MS) >= MAX_POLLS_PER_DAY:
                raise Conflict("too_many_polls", f"Możesz utworzyć najwyżej {MAX_POLLS_PER_DAY} ankiet na dobę.")
            poll = self._polls.load(self._repository.create(user_id, data, announcement, _new_invite()))
        self._events.lists_changed.send(voters(poll))
        return poll

    async def update(self, user_id: str, poll_id: str, data: PollInput) -> Poll:
        data = normalize(data)
        announcement = await self._resolve(user_id, data)

        def change(poll: Poll) -> None:
            if poll.status != "voting" or any_votes(poll):
                raise Conflict(*ALREADY_STARTED)
            # Link publicznej ankiety znał każdy, kto do niej dołączył.
            invite = _new_invite() if poll.public and not data.public else poll.invite_token
            self._repository.replace(poll_id, data, announcement, invite)

        return self._polls.change_owned(user_id, poll_id, change)

    async def _resolve(self, user_id: str, data: PollInput) -> Announcement | None:
        """Sprawdza kanał przed transakcją, bo pyta o niego Discorda."""
        target = data.discord
        if target is None:
            return None
        guild_name, channel_name = await self._channels.resolve(user_id, target.guild_id, target.channel_id)
        return Announcement(target.guild_id, guild_name, target.channel_id, channel_name, target.auto, target.message)

    def invite(self, user_id: str, poll_id: str, guest_id: str) -> Poll:
        """Dopisuje do głosujących osobę wskazaną przez właściciela, także gdy inni już zagłosowali."""

        def change(poll: Poll) -> None:
            if voter(poll, guest_id):
                return
            if poll.status != "voting":
                raise Conflict(*VOTING_CLOSED)
            if watches(poll, guest_id) and any_votes(poll):
                raise Conflict(*VOTES_SEEN)
            if not self._repository.has_account(guest_id):
                raise Invalid("Ta osoba nie ma już konta.")
            self._polls.add_voter(poll, guest_id)

        return self._polls.change_owned(user_id, poll_id, change)

    def set_entries(self, user_id: str, poll_id: str, is_open: bool) -> Poll:
        """Blokuje albo odblokowuje samodzielne dołączanie: do publicznej ankiety i z linku z zaproszeniem."""

        def change(poll: Poll) -> None:
            if poll.status != "voting":
                raise Conflict(*VOTING_CLOSED)
            self._repository.set_entries(poll_id, is_open)

        return self._polls.change_owned(user_id, poll_id, change)

    def close(self, user_id: str, poll_id: str) -> Poll:
        def change(poll: Poll) -> None:
            if poll.status != "voting":
                raise Conflict(*VOTING_CLOSED)
            if not any_votes(poll):
                raise Conflict(*NO_VOTES)
            self._repository.set_status(poll_id, "closed")

        return self._polls.change_owned(user_id, poll_id, change)

    def cancel(self, user_id: str, poll_id: str) -> Poll:
        def change(poll: Poll) -> None:
            if poll.status not in ("voting", "closed"):
                raise Conflict(*ALREADY_FINISHED)
            self._repository.set_status(poll_id, "cancelled")

        return self._polls.change_owned(user_id, poll_id, change)


def _new_invite() -> str:
    return secrets.token_hex(16)
