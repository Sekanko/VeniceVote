"""Baza SQLite: otwarcie, migracje i transakcje.

Zapytania wykonują się wprost w pętli asyncio, bez wątków i bez await. Trwają ułamki milisekundy, a w zamian nic nie
przerwie transakcji ani zdarzenia w pokoju, więc nigdzie nie potrzeba blokad.
"""

import logging
import os
import sqlite3
from collections.abc import Iterator, Mapping, Sequence
from contextlib import closing, contextmanager
from pathlib import Path
from typing import Any

log = logging.getLogger(__name__)

MIGRATIONS = Path(__file__).parent / "migrations"

type Params = Sequence[Any] | Mapping[str, Any]


class Store:
    def __init__(self, path: str | Path) -> None:
        self.path = Path(path)
        self.path.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
        self.db = self.connect()
        self.db.execute("PRAGMA journal_mode = WAL")
        self.db.execute("PRAGMA synchronous = NORMAL")
        self.db.execute("PRAGMA foreign_keys = ON")
        self.db.execute("PRAGMA secure_delete = ON")
        self._migrate()

    def connect(self) -> sqlite3.Connection:
        """Nowe połączenie. Główne jest jedno; osobnych potrzebują tylko długie zadania w wątkach."""
        db = sqlite3.connect(self.path, isolation_level=None, timeout=5)
        db.row_factory = sqlite3.Row
        return db

    def close(self) -> None:
        self.db.close()

    def all(self, sql: str, params: Params = ()) -> list[sqlite3.Row]:
        return self.db.execute(sql, params).fetchall()

    def one(self, sql: str, params: Params = ()) -> sqlite3.Row | None:
        rows = self.db.execute(sql, params).fetchmany(1)
        return rows[0] if rows else None

    def run(self, sql: str, params: Params = ()) -> int:
        """Zwraca liczbę zmienionych wierszy."""
        return self.db.execute(sql, params).rowcount

    def count(self, sql: str, params: Params = ()) -> int:
        return int(self.db.execute(sql, params).fetchone()[0])

    @contextmanager
    def tx(self) -> Iterator[None]:
        """Jedna transakcja zapisu; wyjątek cofa wszystko. Wewnątrz nie wolno używać await."""
        self.db.execute("BEGIN IMMEDIATE")
        try:
            yield
            self.db.execute("COMMIT")
        finally:
            if self.db.in_transaction:
                self.db.execute("ROLLBACK")

    def _migrate(self) -> None:
        # Nazwa tabeli została po narzędziu goose, którego używała wersja w Go.
        self.db.execute("""
            CREATE TABLE IF NOT EXISTS goose_db_version (
                id INTEGER PRIMARY KEY AUTOINCREMENT,
                version_id INTEGER NOT NULL,
                is_applied INTEGER NOT NULL,
                tstamp TIMESTAMP DEFAULT (datetime('now'))
            )""")
        done = self.count("SELECT coalesce(max(version_id), 0) FROM goose_db_version")
        for file in sorted(MIGRATIONS.glob("*.sql")):
            version = int(file.name.split("_")[0])
            if version <= done:
                continue
            applied = f"INSERT INTO goose_db_version (version_id, is_applied) VALUES ({version}, 1);"
            try:
                self.db.executescript(f"BEGIN IMMEDIATE;\n{file.read_text('utf-8')}\n{applied}\nCOMMIT;")
            finally:
                if self.db.in_transaction:
                    self.db.execute("ROLLBACK")

    def truncate_wal(self) -> None:
        """Wywołuj w wątku. secure_delete zeruje dane w bazie, ale stare strony zostają w pliku WAL do jego skrócenia.

        Trwająca kopia zapasowa może na to nie pozwolić, dlatego zadanie kopii ponawia próbę co godzinę.
        """
        with closing(self.connect()) as db:
            busy = db.execute("PRAGMA wal_checkpoint(TRUNCATE)").fetchone()[0]
        if busy:
            log.warning("nie udało się skrócić WAL, ponowię w ciągu godziny")

    def copy_to(self, target: Path) -> None:
        """Wywołuj w wątku. Zapisuje spójną kopię; w tym czasie można normalnie zapisywać."""
        with closing(self.connect()) as db:
            db.execute("VACUUM INTO ?", (os.fspath(target),))
