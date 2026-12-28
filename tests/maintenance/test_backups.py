import asyncio
from datetime import UTC, datetime
from pathlib import Path

from tests.support.data import add_user
from venicevote.database.store import Store
from venicevote.erasure.eraser import Eraser
from venicevote.maintenance.backups import backup


def test_backup_restores_and_expires(tmp_path: Path) -> None:
    store, folder = Store(tmp_path / "live.db"), tmp_path / "kopie"
    add_user(store, "anna")
    for day in range(20):
        for _ in range(2):  # druga próba tego samego dnia nic nie zmienia
            now = datetime(2026, 12, 1 + day, 12, tzinfo=UTC)
            asyncio.run(backup(store, Eraser(store), folder, 14, now))
    files = sorted(file.name for file in folder.iterdir())
    assert (len(files), files[0]) == (14, "venicevote-2026-12-07.db")
    restored = Store(folder / files[-1])
    assert restored.count("SELECT count(*) FROM users") == 1
    assert restored.one("PRAGMA integrity_check")[0] == "ok"  # type: ignore[index]
    restored.close()
    store.close()
