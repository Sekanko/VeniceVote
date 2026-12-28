"""Ograniczenia tempa i liczby równoległych działań pojedynczych osób."""

import asyncio
import time
from collections.abc import AsyncIterator
from contextlib import asynccontextmanager

from venicevote.core.errors import TooMany

SWEEP_FROM = 1000  # dopiero od tylu osób warto szukać limitów do wyrzucenia


class Pace:
    """Tyle działań naraz, ile wynosi burst, a potem per_second na sekundę. Osobno dla każdego klucza."""

    def __init__(self, per_second: float, burst: int) -> None:
        self.per_second, self.burst = per_second, burst
        self.users: dict[str, tuple[float, float]] = {}  # ile zostało i kiedy to policzono
        self._sweep_at = SWEEP_FROM

    def _left(self, key: str, now: float) -> float:
        left, at = self.users.get(key, (float(self.burst), now))
        return min(float(self.burst), left + (now - at) * self.per_second)

    def allow(self, key: str) -> bool:
        now = time.monotonic()
        if key not in self.users and len(self.users) >= self._sweep_at:
            self._sweep(now)
        left = self._left(key, now)
        allowed = left >= 1
        self.users[key] = (left - 1 if allowed else left, now)
        return allowed

    def _sweep(self, now: float) -> None:
        """Zapomina tylko tych, którzy odzyskali cały limit, więc napływ nowych osób nikomu go nie odnawia."""
        self.users = {key: value for key, value in self.users.items() if self._left(key, now) < self.burst}
        self._sweep_at = max(SWEEP_FROM, 2 * len(self.users))


class _Queue:
    def __init__(self, most: int) -> None:
        self.free = asyncio.Semaphore(most)
        self.users = 0  # ile żądań trzyma miejsce albo na nie czeka


class Slots:
    """Ile rzeczy naraz robi jedna osoba. Kolejne czekają na swoją kolej, najdłużej wait sekund."""

    def __init__(self, most: int, wait: float) -> None:
        self.most, self.wait = most, wait
        self.users: dict[str, _Queue] = {}

    @asynccontextmanager
    async def take(self, key: str = "") -> AsyncIterator[None]:
        mine = self.users.setdefault(key, _Queue(self.most))
        mine.users += 1
        try:
            try:
                async with asyncio.timeout(self.wait):
                    await mine.free.acquire()
            except TimeoutError:
                raise TooMany from None
            try:
                yield
            finally:
                mine.free.release()
        finally:
            mine.users -= 1
            if mine.users == 0:
                del self.users[key]
