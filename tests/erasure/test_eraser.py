import asyncio
from datetime import UTC, datetime, timedelta
from pathlib import Path

from tests.support.data import add_user
from venicevote.database.store import Store
from venicevote.erasure.eraser import Eraser
from venicevote.maintenance.backups import backup

NOON = datetime(2026, 12, 10, 12, tzinfo=UTC)


def test_erased_accounts_stay_erased_after_a_restore(tmp_path: Path) -> None:
    journal = tmp_path / "usuniete-konta.jsonl"
    store = Store(tmp_path / "live.db")
    eraser = Eraser(store, journal)
    for user_id in ("anna", "bartek"):
        add_user(store, user_id)
    asyncio.run(backup(store, eraser, tmp_path, 14, NOON))
    eraser.erase("bartek", "j1")
    store.truncate_wal()
    for file in ("live.db", "live.db-wal"):
        assert b"Tajna nazwa bartek" not in (tmp_path / file).read_bytes()

    # Urwany wpis nie może przeszkodzić ani w następnym zapisie, ani w odczycie.
    with journal.open("a") as torn:
        torn.write('{"userId":"cel')
    eraser.erase("celina", "j2")
    assert [entry.user_id for entry in eraser._read()] == ["bartek", "celina"]

    restored = Store(tmp_path / "venicevote-2026-12-10.db")
    assert restored.count("SELECT count(*) FROM users") == 2
    Eraser(restored, journal).replay()
    assert [row["id"] for row in restored.all("SELECT id FROM users")] == ["anna"]
    restored.close()

    asyncio.run(backup(store, eraser, tmp_path, 14, datetime.now(UTC) + timedelta(days=16)))
    assert list(eraser._read()) == []
    store.close()


def test_journal_written_by_the_go_version_is_understood(tmp_path: Path) -> None:
    journal = tmp_path / "usuniete-konta.jsonl"
    journal.write_text('\n{"userId":"anna","jti":"j","at":"2026-12-10T12:00:00.123456789+01:00"}\n')
    store = Store(tmp_path / "live.db")
    add_user(store, "anna")
    Eraser(store, journal).replay()
    assert store.count("SELECT count(*) FROM users") == 0
    store.close()
