"""Tworzy wszystkie usługi i łączy je ze sobą. To jedyne miejsce, które zna je wszystkie."""

import asyncio
from collections.abc import AsyncIterator
from contextlib import asynccontextmanager
from dataclasses import dataclass
from pathlib import Path

from venicevote.accounts.login import Login
from venicevote.accounts.oidc import SekankoAuth
from venicevote.accounts.sessions import Sessions
from venicevote.accounts.users import UserSearch
from venicevote.core.config import Config
from venicevote.database.store import Store
from venicevote.discord.announcements import Announcements
from venicevote.discord.client import Client
from venicevote.discord.connections import Connections
from venicevote.erasure.eraser import Eraser
from venicevote.live.service import Notices
from venicevote.mail.outbox import Outbox
from venicevote.maintenance.backups import keep_backups
from venicevote.maintenance.cleanup import keep_clean
from venicevote.moderation.service import Moderation
from venicevote.polls.draws import Draws
from venicevote.polls.events import PollEvents
from venicevote.polls.listing import PollLists
from venicevote.polls.management import PollManagement
from venicevote.polls.repository import PollRepository
from venicevote.polls.service import Polls
from venicevote.polls.voting import Voting
from venicevote.rooms.chat import Chat
from venicevote.rooms.service import Rooms, Timing
from venicevote.templates.service import Templates


@dataclass(frozen=True)
class Tuning:
    """Czasy w sekundach, które skracają testy."""

    rooms: Timing = Timing()
    recheck_every: float = 60
    notice_pause: float = 1
    announce_every: float = 2
    announce_pause: float = 2


class Services:
    def __init__(self, config: Config, tuning: Tuning) -> None:
        self.config = config
        self.store = Store(config.db_path)
        self.backups = Path(config.backup_dir) if config.backup_dir else None
        if self.backups:
            self.backups.mkdir(mode=0o700, parents=True, exist_ok=True)
        self.eraser = Eraser(self.store, self.backups and self.backups / "usuniete-konta.jsonl")
        self.eraser.replay()

        self.auth = SekankoAuth(config)
        self.sessions = Sessions(config, self.store, self.auth, tuning.recheck_every)
        self.login = Login(config, self.auth, self.sessions)
        self.user_search = UserSearch(self.store)

        self.discord = Client(config.discord, config.public_url)
        self.connections = Connections(config, self.store, self.discord)

        self.poll_events = PollEvents()
        self.polls = Polls(PollRepository(self.store), self.poll_events)
        self.poll_lists = PollLists(self.store)
        self.poll_management = PollManagement(self.polls, self.connections)
        self.voting = Voting(self.polls)
        self.draws = Draws(self.polls)
        self.templates = Templates(self.store)

        self.rooms = Rooms(self.polls, self.draws, Chat(self.store), tuning.rooms)
        self.notices = Notices(tuning.notice_pause)
        self.announcements = Announcements(
            self.store,
            self.polls,
            self.discord,
            self.connections,
            config.public_url,
            tuning.announce_every,
            tuning.announce_pause,
        )
        self.mail = Outbox(config.mail, self.store)
        self.moderation = Moderation(self.store, self.poll_events, self.rooms, self.mail, config.public_url)

        self.poll_events.voter_coming.connect(self.rooms.expect)
        self.poll_events.changed.connect(self.rooms.changed)
        self.poll_events.lists_changed.connect(self.notices.notify)

        self._by_type: dict[type, object] = {type(service): service for service in vars(self).values()}

    def get[T](self, kind: type[T]) -> T:
        """Usługa tej klasy. Trasy proszą o nią przez provided z web/routing.py."""
        service = self._by_type[kind]
        assert isinstance(service, kind)
        return service

    @asynccontextmanager
    async def running(self) -> AsyncIterator[None]:
        """Zadania w tle na czas działania aplikacji."""
        jobs = [
            keep_clean(self.sessions.clean_up, self.eraser.clean_up, self.moderation.clean_up),
            self.mail.run(),
            self.announcements.run(),
        ]
        if self.backups:
            jobs.append(keep_backups(self.store, self.eraser, self.backups, self.config.backup_days))
        tasks = [asyncio.create_task(job) for job in jobs]
        try:
            yield
        finally:
            self.rooms.stop()
            for task in tasks:
                task.cancel()
            await asyncio.gather(*tasks, return_exceptions=True)
            await self.auth.close()
            await self.discord.close()
            self.store.close()
