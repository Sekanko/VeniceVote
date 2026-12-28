"""Codzienne kopie bazy."""

import asyncio
import logging
from datetime import datetime, timedelta
from pathlib import Path

from venicevote.database.store import Store
from venicevote.erasure.eraser import Eraser

log = logging.getLogger(__name__)

PREFIX, SUFFIX = "venicevote-", ".db"


async def keep_backups(store: Store, eraser: Eraser, folder: Path, days: int) -> None:
    """Robi jedną kopię dziennie. Pierwszą od razu, jeśli dzisiejszej brakuje."""
    while True:
        try:
            await backup(store, eraser, folder, days, datetime.now().astimezone())
        except Exception:
            log.exception("kopia zapasowa nie powstała")
        try:
            await asyncio.to_thread(store.truncate_wal)
        except Exception:
            log.exception("nie udało się skrócić WAL")
        await asyncio.sleep(3600)


async def backup(store: Store, eraser: Eraser, folder: Path, days: int, now: datetime) -> None:
    """Zapisuje spójną kopię bazy z dnia now, jeśli jej nie ma, i kasuje kopie starsze niż days dni.

    Stare kopie znikają także wtedy, gdy nowa się nie uda: ten termin obiecuje polityka prywatności.
    """
    oldest = now - timedelta(days=days)
    try:
        await asyncio.to_thread(_write, store, folder, now)
    finally:
        try:
            _prune(folder, oldest)
        finally:
            eraser.prune(oldest - timedelta(days=1))


def _write(store: Store, folder: Path, now: datetime) -> None:
    folder.mkdir(mode=0o700, parents=True, exist_ok=True)
    target = folder / f"{PREFIX}{now:%Y-%m-%d}{SUFFIX}"
    if target.exists():
        return
    # Pod docelową nazwą pojawia się dopiero gotowy plik, więc przerwana kopia nie udaje dobrej.
    tmp = folder / "niedokończona.tmp"
    tmp.unlink(missing_ok=True)
    store.copy_to(tmp)
    tmp.chmod(0o600)
    tmp.rename(target)
    log.info("zapisano kopię zapasową %s", target)


def _prune(folder: Path, oldest: datetime) -> None:
    limit = f"{PREFIX}{oldest:%Y-%m-%d}{SUFFIX}"
    for file in folder.glob(f"{PREFIX}*{SUFFIX}"):
        if file.name <= limit:  # data w nazwie, więc kolejność nazw to kolejność dni
            file.unlink()
