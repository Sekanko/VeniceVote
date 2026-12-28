"""Karta przeglądarki w pokoju i wiadomości, które na nią czekają."""

import asyncio
from collections import deque
from collections.abc import Callable
from dataclasses import dataclass
from typing import Any

from venicevote.accounts.models import User
from venicevote.core.model import Model

OUTBOX = 64  # wiadomości czekające na jedną kartę
# Tyle bajtów może czekać na jedną kartę. Stan pokoju z pełnym czatem ma do ok. 0,7 MB.
MAX_PENDING = 1 << 20
# Gdy tyle czeka na wszystkich, rozłączamy tych, którzy mają zaległości.
MAX_ALL_PENDING = 10 << 20
# Powyżej tego nikt nie dostaje nowych danych, nawet stanu pokoju po wejściu. Tyle uzbiera tylko atak z wielu kont;
# przeglądarki łączą się wtedy ponownie same.
HARD_ALL_PENDING = 2 * MAX_ALL_PENDING


@dataclass
class Backlog:
    """Bajty czekające na wysłanie do wszystkich kart we wszystkich pokojach."""

    pending: int = 0


class Tab:
    """Jedna karta przeglądarki w pokoju."""

    def __init__(self, user: User, backlog: Backlog) -> None:
        self.user = user
        self.reason: tuple[int, str] | None = None  # kod i powód zamknięcia; po nich klient nie próbuje wracać
        self.closed = False
        self._backlog = backlog
        self._out: deque[tuple[str, int]] = deque()
        self._pending = 0
        self._wake = asyncio.Event()

    def send(self, message: Model) -> None:
        self.enqueue(*encode(message))

    def enqueue(self, text: str, size: int) -> None:
        """Nigdy nie czeka: kto nie nadąża, zostaje rozłączony i połączy się od nowa ze świeżym stanem."""
        if self.closed:
            return
        behind = self._pending > 0
        mine, everyone = self._pending + size, self._backlog.pending + size
        # Pierwszej czekającej wiadomości nie zatrzymują cudze zaległości, dopóki nie zagrożą całej aplikacji.
        if (
            everyone > HARD_ALL_PENDING
            or (behind and (mine > MAX_PENDING or everyone > MAX_ALL_PENDING))
            or len(self._out) >= OUTBOX
        ):
            self.close()
            return
        self._count(size)
        self._out.append((text, size))
        self._wake.set()

    def close(self, reason: tuple[int, str] | None = None) -> None:
        self.closed = True
        self.reason = self.reason or reason
        self._wake.set()

    def _count(self, size: int) -> None:
        self._pending += size
        self._backlog.pending += size

    async def write(self, send: Callable[[str], Any]) -> None:
        """Wysyła po kolei, dopóki karta jest otwarta."""
        while True:
            await self._wake.wait()
            self._wake.clear()
            while self._out and not self.closed:
                text, size = self._out.popleft()
                try:
                    await send(text)
                finally:
                    self._count(-size)
            if self.closed:
                return

    def forget(self) -> None:
        """Zwalnia pamięć po zakończeniu write."""
        self.closed = True
        self._out.clear()
        self._count(-self._pending)


def encode(message: Model) -> tuple[str, int]:
    text = message.json_text()
    return text, len(text.encode())
