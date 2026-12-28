"""Wysyła e-maile z kolejki w bazie, więc awaria serwera pocztowego żadnego nie gubi."""

import asyncio
import logging

from venicevote.core.clock import now_ms
from venicevote.core.config import Mail
from venicevote.database.store import Store
from venicevote.mail.smtp import Smtp

log = logging.getLogger(__name__)

MAX_ATTEMPTS = 20  # przy przerwach do 6 godzin to ponad 3 dni
MAX_PAUSE = 6 * 3600


class Outbox:
    def __init__(self, config: Mail, store: Store) -> None:
        self.contact = config.contact  # adres, pod którym odpowiada człowiek
        self._smtp, self._store = Smtp(config), store
        self._wake = asyncio.Event()

    def add(self, to: str, subject: str, body: str) -> None:
        """Dopisuje e-mail w tej samej transakcji co zdarzenie, o którym mówi. Po jej zapisaniu wywołaj wake."""
        self._store.run("INSERT INTO mails (recipient, subject, body) VALUES (?, ?, ?)", (to, subject, body))

    def wake(self) -> None:
        self._wake.set()

    async def run(self) -> None:
        while True:
            self._wake.clear()
            try:
                while await self._flush():
                    pass
            except Exception:
                log.exception("wysyłanie e-maili")
            try:
                async with asyncio.timeout(60):
                    await self._wake.wait()
            except TimeoutError:
                pass

    async def _flush(self) -> bool:
        """Wysyła jedną porcję. Zwraca prawdę, gdy w kolejce mogą czekać następne."""
        due = self._store.all("SELECT * FROM mails WHERE next_try_at <= ? ORDER BY id LIMIT 20", (now_ms(),))
        for mail in due:
            try:
                await asyncio.to_thread(self._smtp.send, mail["recipient"], mail["subject"], mail["body"])
            except Exception as error:
                if mail["attempts"] + 1 < MAX_ATTEMPTS:
                    log.warning("e-mail %d nie wyszedł, ponowię: %r", mail["id"], error)
                    pause = min(60 << mail["attempts"], MAX_PAUSE)
                    self._store.run(
                        "UPDATE mails SET attempts = attempts + 1, next_try_at = ? WHERE id = ?",
                        (now_ms() + pause * 1000, mail["id"]),
                    )
                    continue
                log.error("e-mail %d (%s) porzucony po wielu próbach: %r", mail["id"], mail["subject"], error)
            self._store.run("DELETE FROM mails WHERE id = ?", (mail["id"],))
        return bool(due)
