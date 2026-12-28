"""Wysyłanie wyników ankiet na Discorda: samo po zatrzymaniu koła i na życzenie właściciela."""

import asyncio
import logging
import uuid

from venicevote.core.clock import now_ms
from venicevote.core.errors import Conflict, Forbidden, public
from venicevote.database.store import Store
from venicevote.discord.client import Client, Unavailable, nonce_of
from venicevote.discord.connections import Connections
from venicevote.discord.message import render
from venicevote.discord.models import AnnounceInput
from venicevote.polls.models import Poll
from venicevote.polls.problems import NOT_OWNER
from venicevote.polls.service import Polls
from venicevote.polls.validation import clean_message

log = logging.getLogger(__name__)

# Przy awarii Discorda próbujemy po 30 s, 1, 2 i 4 minutach, potem zostaje przycisk w pokoju.
MAX_ATTEMPTS = 5
FIRST_RETRY = 30


class Announcements:
    def __init__(
        self,
        store: Store,
        polls: Polls,
        client: Client,
        connections: Connections,
        public_url: str,
        check_every: float = 2,
        pause: float = 2,
    ) -> None:
        """check_every: co tyle sekund szukamy wyników do wysłania.

        pause: tyle po zatrzymaniu koła czekamy, żeby Discord nie wyprzedził ekranu z wynikiem.
        """
        self._store, self._polls, self._client, self._connections = store, polls, client, connections
        self._public_url, self._check_every, self._pause = public_url, check_every, pause

    async def send(self, user_id: str, poll_id: str, data: AnnounceInput) -> Poll:
        """Wysyła wynik na życzenie właściciela."""
        poll = self._polls.get(user_id, poll_id)
        if poll.owner.id != user_id:
            raise Forbidden(*NOT_OWNER)
        if poll.spin is None or now_ms() < poll.spin.start_at + poll.spin.duration_ms:
            raise Conflict("not_finished", "Wynik można wysłać dopiero, gdy koło stanie.")
        message = clean_message(data.message)
        guild_name, channel_name = await self._connections.resolve(user_id, data.guild_id, data.channel_id)
        self._connections.limit_sending(user_id)
        # Automat nie wyśle wtedy tego samego równolegle.
        self._store.run(
            "UPDATE poll_announcements SET attempts = ? WHERE poll_id = ? AND sent_at IS NULL", (MAX_ATTEMPTS, poll_id)
        )
        try:
            await self._client.send(data.channel_id, self._render(message, poll), nonce_of(uuid.uuid4()))
        except Exception as error:
            self._record_failure(poll_id, error, MAX_ATTEMPTS)  # wcześniejsza udana wysyłka pozostaje zapisana
            raise
        self._store.run(
            """INSERT INTO poll_announcements
                   (poll_id, guild_id, guild_name, channel_id, channel_name, auto, message, sent_at)
               VALUES (?, ?, ?, ?, ?, 0, ?, ?)
               ON CONFLICT (poll_id) DO UPDATE SET guild_id = excluded.guild_id, guild_name = excluded.guild_name,
                   channel_id = excluded.channel_id, channel_name = excluded.channel_name,
                   message = excluded.message, sent_at = excluded.sent_at, problem = ''""",
            (poll_id, data.guild_id, guild_name, data.channel_id, channel_name, message, now_ms()),
        )
        self._polls.events.changed.send(poll_id)
        return self._polls.load(poll_id)

    def _render(self, message: str, poll: Poll) -> str:
        return render(message, poll, f"{self._public_url}/polls/{poll.id}")

    def _record_failure(self, poll_id: str, error: Exception, attempts: int) -> None:
        retry = now_ms() + (FIRST_RETRY * 1000 << attempts - 1)
        self._store.run(
            """UPDATE poll_announcements SET problem = ?, attempts = ?, next_try_at = ?
               WHERE poll_id = ? AND sent_at IS NULL""",
            (public(error).message, attempts, retry, poll_id),
        )
        self._polls.events.changed.send(poll_id)

    async def run(self) -> None:
        """Wysyła wyniki ankiet, w których koło już stanęło. Kolejka jest w bazie, więc restart niczego nie gubi."""
        while self._connections.enabled:
            await asyncio.sleep(self._check_every)
            try:
                await self._send_due()
            except Exception:
                log.exception("wysyłanie wyników na Discorda")

    async def _send_due(self) -> None:
        now = now_ms()
        due = self._store.all(
            """SELECT a.*, polls.owner_id
               FROM poll_announcements a JOIN spins ON spins.poll_id = a.poll_id JOIN polls ON polls.id = a.poll_id
               WHERE a.auto = 1 AND a.sent_at IS NULL AND a.attempts < ? AND a.next_try_at <= ?
                 AND spins.start_at + spins.duration_ms <= ?
               LIMIT 20""",
            (MAX_ATTEMPTS, now, now - int(self._pause * 1000)),
        )
        for row in due:
            poll_id = row["poll_id"]
            try:
                self._connections.guild(row["owner_id"], row["guild_id"])  # mógł zostać odłączony po utworzeniu ankiety
                text = self._render(row["message"], self._polls.load(poll_id))
                # Stałe nonce: po awarii między wysłaniem a zapisem Discord rozpozna powtórkę.
                await self._client.send(row["channel_id"], text, nonce_of(uuid.UUID(poll_id)))
            except Unavailable as error:
                self._record_failure(poll_id, error, row["attempts"] + 1)
            except Exception as error:
                self._record_failure(poll_id, error, MAX_ATTEMPTS)  # np. brak uprawnień sam się nie naprawi
            else:
                self._store.run(
                    "UPDATE poll_announcements SET sent_at = ?, problem = '' WHERE poll_id = ?", (now_ms(), poll_id)
                )
                self._polls.events.changed.send(poll_id)
