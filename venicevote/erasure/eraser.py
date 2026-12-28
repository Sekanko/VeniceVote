"""Usuwanie kont.

Lista usuniętych kont leży poza bazą, obok kopii zapasowych: odtworzenie kopii przywróciłoby konta usunięte po jej
wykonaniu, a SekankoAuth nie powtórzy przyjętego powiadomienia.
"""

import json
import logging
import os
import uuid
from collections.abc import Iterator
from dataclasses import dataclass
from datetime import datetime
from pathlib import Path

from venicevote.core.clock import now_ms
from venicevote.database.store import Store

log = logging.getLogger(__name__)

GHOST = "Dawny gracz"
KEEP_EVENTS_DAYS = 30  # SekankoAuth ponawia powiadomienia przez 7 dni


@dataclass(frozen=True)
class Erased:
    user_id: str
    jti: str
    at: datetime

    def line(self) -> str:
        return json.dumps({"userId": self.user_id, "jti": self.jti, "at": self.at.isoformat()}) + "\n"


class Eraser:
    def __init__(self, store: Store, journal: Path | None = None) -> None:
        self._store, self._journal = store, journal

    def erase(self, user_id: str, jti: str) -> list[str]:
        """Usuwa wszystkie dane konta i zwraca id ankiet, które się przez to zmieniły.

        Ankiety, szablony i wiadomości tej osoby znikają. W cudzych zakończonych ankietach zostaje anonimowy
        „Dawny gracz” (osobny w każdej ankiecie), żeby historia właściciela dalej zgadzała się z kołem i frekwencją.
        Powtórzone powiadomienie (to samo jti) nic nie robi.
        """
        erased = Erased(user_id, jti, datetime.now().astimezone())
        # Najpierw lista: jeśli zapis się nie uda, SekankoAuth ponowi powiadomienie, a dwa wpisy nie szkodzą.
        self._write(erased)
        return self._erase(erased)

    def _erase(self, erased: Erased) -> list[str]:
        store, user_id = self._store, erased.user_id
        with store.tx():
            fresh = store.run(
                "INSERT INTO processed_events (jti, processed_at) VALUES (?, ?) ON CONFLICT DO NOTHING",
                (erased.jti, int(erased.at.timestamp() * 1000)),
            )
            if not fresh:
                return []
            changed = [row["id"] for row in store.all("SELECT id FROM polls WHERE owner_id = ?", (user_id,))]
            declines = store.all(
                """SELECT d.poll_id FROM poll_declines d JOIN polls ON polls.id = d.poll_id
                   WHERE d.user_id = :user AND polls.owner_id <> :user AND polls.status = 'finished'
                     AND NOT EXISTS (SELECT 1 FROM poll_participants p
                                     WHERE p.poll_id = d.poll_id AND p.user_id = d.user_id)""",
                {"user": user_id},
            )
            for row in declines:
                changed.append(row["poll_id"])
                store.run(
                    "INSERT INTO poll_declines (poll_id, user_id) VALUES (?, ?)", (row["poll_id"], self._new_ghost())
                )
            participations = store.all(
                """SELECT polls.id, polls.status FROM poll_participants p JOIN polls ON polls.id = p.poll_id
                   WHERE p.user_id = :user AND polls.owner_id <> :user""",
                {"user": user_id},
            )
            for row in participations:
                changed.append(row["id"])
                if row["status"] == "finished":  # z pozostałych ankiet ta osoba zniknie razem z kontem
                    store.run(
                        "UPDATE poll_participants SET user_id = ? WHERE poll_id = ? AND user_id = ?",
                        (self._new_ghost(), row["id"], user_id),
                    )
            self._forget_in_templates(user_id)
            store.run("DELETE FROM users WHERE id = ?", (user_id,))
        return changed

    def _new_ghost(self) -> str:
        ghost = str(uuid.uuid4())
        self._store.run("INSERT INTO users (id, display_name, search_name, ghost) VALUES (?, ?, '', 1)", (ghost, GHOST))
        return ghost

    def _forget_in_templates(self, user_id: str) -> None:
        """Wykreśla osobę z cudzych szablonów."""
        rows = self._store.all(
            "SELECT id, config FROM templates WHERE owner_id <> :user AND instr(config, :user) > 0", {"user": user_id}
        )
        for row in rows:
            config = json.loads(row["config"])
            config["participants"] = [p for p in config["participants"] if p["userId"] != user_id]
            self._store.run(
                "UPDATE templates SET config = ? WHERE id = ?", (json.dumps(config, ensure_ascii=False), row["id"])
            )

    def replay(self) -> None:
        """Usuwa ponownie konta z listy. Przy zwykłym starcie nic nie zmienia, bo baza pamięta jti."""
        for erased in self._read():
            self._erase(erased)

    def prune(self, oldest: datetime) -> None:
        """Wykreśla wpisy starsze od najstarszej kopii."""
        entries = list(self._read())
        kept = [entry for entry in entries if entry.at >= oldest]
        if self._journal is None or len(kept) == len(entries):
            return
        tmp = self._journal.with_name(self._journal.name + ".tmp")
        with open(tmp, "w", encoding="utf-8", opener=_private) as file:
            file.writelines(entry.line() for entry in kept)
        tmp.replace(self._journal)

    def clean_up(self) -> None:
        """Zapomina powiadomienia, których SekankoAuth już nie ponowi."""
        oldest = now_ms() - KEEP_EVENTS_DAYS * 24 * 3600 * 1000
        self._store.run("DELETE FROM processed_events WHERE processed_at < ?", (oldest,))

    def _write(self, erased: Erased) -> None:
        if self._journal is None:
            return
        with open(self._journal, "a", encoding="utf-8", opener=_private) as file:
            # Nowy wiersz także przed wpisem: poprzedni mógł zostać urwany, np. przez brak miejsca na dysku.
            file.write("\n" + erased.line())
            file.flush()
            os.fsync(file.fileno())

    def _read(self) -> Iterator[Erased]:
        if self._journal is None or not self._journal.exists():
            return
        for line in self._journal.read_bytes().splitlines():
            if not line:
                continue
            try:
                entry = json.loads(line)
                yield Erased(entry["userId"], entry["jti"], datetime.fromisoformat(entry["at"]))
            except (ValueError, KeyError, TypeError) as error:
                # Urwany wpis nie może zatrzymać serwera. Zapis zgłosił wtedy błąd, więc SekankoAuth go ponowił.
                log.error("pomijam uszkodzony wpis na liście usuniętych kont: %r", error)


def _private(path: str, flags: int) -> int:
    return os.open(path, flags, 0o600)
