import sqlite3
from pathlib import Path

import pytest

from tests.support.data import add_user
from venicevote.database.store import Store


def test_opening_migrates_once(tmp_path: Path) -> None:
    path = tmp_path / "zażółć 1" / "test.db"
    for _ in range(2):  # drugie otwarcie nie może powtórzyć migracji
        store = Store(path)
        assert store.one("PRAGMA journal_mode")[0] == "wal"  # type: ignore[index]
        assert store.count("PRAGMA foreign_keys") == 1
        assert store.count("SELECT count(*) FROM goose_db_version") == 8
        store.close()


def test_transaction_rolls_back_on_error(tmp_path: Path) -> None:
    store = Store(tmp_path / "test.db")
    with pytest.raises(ZeroDivisionError), store.tx():
        add_user(store, "u")
        1 / 0  # noqa: B018
    assert store.count("SELECT count(*) FROM users") == 0
    with pytest.raises(sqlite3.IntegrityError), store.tx():
        store.run("PRAGMA defer_foreign_keys = ON")
        store.run("INSERT INTO discord_guilds (user_id, guild_id, name) VALUES ('nikt', '1', 'x')")
    assert not store.db.in_transaction
    store.close()
