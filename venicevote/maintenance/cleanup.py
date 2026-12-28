"""Cogodzinne sprzątanie bazy."""

import asyncio
import logging
from collections.abc import Callable

log = logging.getLogger(__name__)


async def keep_clean(*jobs: Callable[[], None]) -> None:
    """Każdy pakiet sam wie, co ma do usunięcia. Kłopot z jednym nie zatrzymuje pozostałych."""
    while True:
        for job in jobs:
            try:
                job()
            except Exception:
                log.exception("sprzątanie bazy")
        await asyncio.sleep(3600)
