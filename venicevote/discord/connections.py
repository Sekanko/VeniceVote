"""Serwery Discorda podłączone do kont i ich kanały."""

import asyncio
import hashlib
import hmac
import sqlite3
import time
import uuid

from venicevote.core.config import Config
from venicevote.core.errors import Conflict, Invalid, NotFound, TooMany, public
from venicevote.core.limits import Pace
from venicevote.core.seal import b64
from venicevote.database.store import Store
from venicevote.discord.client import Client, Unavailable, nonce_of
from venicevote.discord.message import DEFAULT_MESSAGE
from venicevote.discord.models import DiscordChannel, DiscordInfo, DiscordServer

MAX_GUILDS = 20
CONNECT_TTL = 600  # sekundy na dodanie bota
CHANNELS_TTL = 10
LIST_PATIENCE = 5  # krócej niż limit przeglądarki (10 s), żeby zdążyła dostać listę z opisem kłopotu
TEST_MESSAGE = "🎡 VeniceVote jest podłączone. Tu pojawią się wyniki głosowań."


class NotLinked(Invalid):
    def __init__(self) -> None:
        super().__init__("Ten serwer Discorda nie jest podłączony do Twojego konta.")


class Connections:
    def __init__(self, config: Config, store: Store, client: Client) -> None:
        self.enabled = config.discord.enabled
        self._key, self._store, self._client = config.secret_key, store, client
        self._sends, self._reads = Pace(0.2, 5), Pace(1, 20)
        self._cache: dict[str, tuple[float, list[DiscordChannel]]] = {}

    # Podłączanie serwera

    def connect_url(self, user_id: str) -> str:
        expires = str(int(time.time()) + CONNECT_TTL)
        return self._client.invite_url(f"{expires}.{self._sign(user_id, expires)}")

    def _sign(self, user_id: str, expires: str) -> str:
        """Wiąże powrót z Discorda z osobą, która zaczęła.

        Inaczej ktoś mógłby podsunąć jej link z własnym serwerem.
        """
        return b64(hmac.digest(self._key, f"discord\n{expires}\n{user_id}".encode(), hashlib.sha256))

    def valid_state(self, user_id: str, state: str) -> bool:
        expires, _, signature = state.partition(".")
        genuine = hmac.compare_digest(signature.encode(), self._sign(user_id, expires).encode())
        return genuine and int(expires) >= time.time()

    async def link(self, user_id: str, code: str) -> str:
        """Podłącza serwer, do którego właśnie dodano bota, i zwraca jego id."""
        guild_id, name = await self._client.exchange(code)
        with self._store.tx():
            linked = {row["guild_id"] for row in self._guilds(user_id)}
            if guild_id not in linked and len(linked) >= MAX_GUILDS:
                raise ValueError(f"limit {MAX_GUILDS} serwerów na osobę")
            self._store.run(
                """INSERT INTO discord_guilds (user_id, guild_id, name) VALUES (?, ?, ?)
                   ON CONFLICT (user_id, guild_id) DO UPDATE SET name = excluded.name""",
                (user_id, guild_id, name),
            )
        self._cache.pop(guild_id, None)
        return guild_id

    def disconnect(self, user_id: str, guild_id: str) -> None:
        if not self._store.run("DELETE FROM discord_guilds WHERE user_id = ? AND guild_id = ?", (user_id, guild_id)):
            raise NotFound

    # Serwery i kanały

    def _guilds(self, user_id: str) -> list[sqlite3.Row]:
        return self._store.all("SELECT * FROM discord_guilds WHERE user_id = ? ORDER BY name, guild_id", (user_id,))

    def guild(self, user_id: str, guild_id: str) -> sqlite3.Row:
        row = self._store.one("SELECT * FROM discord_guilds WHERE user_id = ? AND guild_id = ?", (user_id, guild_id))
        if row is None:
            raise NotLinked
        return row

    async def info(self, user_id: str) -> DiscordInfo:
        """Podłączone serwery z kanałami. Kłopot z jednym serwerem nie ukrywa pozostałych."""
        servers: tuple[DiscordServer, ...] = ()
        if self.enabled:
            if not self._reads.allow(user_id):
                raise TooMany
            servers = tuple(await asyncio.gather(*map(self._server, self._guilds(user_id))))
        return DiscordInfo(enabled=self.enabled, default_message=DEFAULT_MESSAGE, servers=[*servers])

    async def _server(self, guild: sqlite3.Row) -> DiscordServer:
        channels, problem = [], None
        try:
            async with asyncio.timeout(LIST_PATIENCE):
                channels = await self._channels(guild["guild_id"])
        except TimeoutError:
            problem = Unavailable().message
        except Exception as error:
            problem = public(error).message
        chosen = guild["channel_id"]
        return DiscordServer(
            id=guild["guild_id"],
            name=guild["name"],
            channel_id=chosen if any(c.id == chosen for c in channels) else None,
            channels=channels,
            problem=problem,
        )

    async def _channels(self, guild_id: str) -> list[DiscordChannel]:
        until, channels = self._cache.get(guild_id, (0.0, []))
        if time.monotonic() < until:
            return channels
        channels = await self._client.channels(guild_id)
        now = time.monotonic()
        self._cache = {key: hit for key, hit in self._cache.items() if now < hit[0]}
        self._cache[guild_id] = (now + CHANNELS_TTL, channels)
        return channels

    async def resolve(self, user_id: str, guild_id: str, channel_id: str) -> tuple[str, str]:
        """Sprawdza, że serwer jest podłączony do tej osoby, a kanał naprawdę do niego należy. Zwraca ich nazwy."""
        if not self.enabled:
            raise Conflict("discord_disabled", "Wysyłanie na Discorda nie jest skonfigurowane.")
        guild = self.guild(user_id, guild_id)
        for channel in await self._channels(guild_id):
            if channel.id == channel_id:
                return guild["name"], channel.name
        raise Invalid("Bot nie widzi tego kanału. Wybierz inny.")

    async def set_channel(self, user_id: str, guild_id: str, channel_id: str) -> None:
        await self.resolve(user_id, guild_id, channel_id)
        self._store.run(
            "UPDATE discord_guilds SET channel_id = ? WHERE user_id = ? AND guild_id = ?",
            (channel_id, user_id, guild_id),
        )

    # Wysyłanie na życzenie

    def limit_sending(self, user_id: str) -> None:
        """Jeden limit na osobę dla próbnych wiadomości i wyników."""
        if not self._sends.allow(user_id):
            raise TooMany

    async def test(self, user_id: str, guild_id: str) -> None:
        """Wysyła próbną wiadomość na domyślny kanał."""
        channel_id = self.guild(user_id, guild_id)["channel_id"]
        await self.resolve(user_id, guild_id, channel_id)
        self.limit_sending(user_id)
        await self._client.send(channel_id, TEST_MESSAGE, nonce_of(uuid.uuid4()))
