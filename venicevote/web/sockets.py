"""Wspólne części połączeń WebSocket."""

import asyncio
from collections.abc import Coroutine
from typing import Any

# Kody zamknięcia. Po nich klient nie próbuje wracać.
BAD_MESSAGE = 1007
SESSION_ENDED = 4401
NO_ACCESS = 4403


async def race(*jobs: Coroutine[Any, Any, Any]) -> None:
    """Wykonuje wszystko naraz, a gdy pierwsze się skończy, przerywa resztę."""
    tasks = [asyncio.create_task(job) for job in jobs]
    try:
        done, _ = await asyncio.wait(tasks, return_when=asyncio.FIRST_COMPLETED)
    finally:
        for task in tasks:
            task.cancel()
        await asyncio.gather(*tasks, return_exceptions=True)
    for task in done:
        task.result()
