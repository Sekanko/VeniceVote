"""Karty, które czekają na zmiany w listach ankiet, np. na nowe zaproszenie."""

import asyncio
from collections.abc import Iterable

from venicevote.core.errors import TooMany

MAX_LISTENERS = 1000
MAX_LISTENERS_PER_USER = 10


class Notices:
    def __init__(self, pause: float = 1) -> None:
        """pause: najczęściej co tyle sekund jedna karta dostaje sygnał.

        Kto zmienia ankietę raz za razem, nie zmusi wszystkich zaproszonych do ciągłego pobierania list.
        """
        self.pause = pause
        self._listeners: dict[str, set[asyncio.Event]] = {}

    def listen(self, user_id: str) -> asyncio.Event:
        mine = self._listeners.get(user_id, set())
        if len(mine) >= MAX_LISTENERS_PER_USER or sum(map(len, self._listeners.values())) >= MAX_LISTENERS:
            raise TooMany
        listener = asyncio.Event()
        self._listeners.setdefault(user_id, mine).add(listener)
        return listener

    def unlisten(self, user_id: str, listener: asyncio.Event) -> None:
        self._listeners[user_id].discard(listener)
        if not self._listeners[user_id]:
            del self._listeners[user_id]

    def notify(self, user_ids: Iterable[str]) -> None:
        for user_id in user_ids:
            for listener in self._listeners.get(user_id, ()):
                listener.set()
