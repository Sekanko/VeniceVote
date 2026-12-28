import asyncio

import pytest

from venicevote.core.errors import TooMany
from venicevote.core.limits import SWEEP_FROM, Pace, Slots


def test_crowd_does_not_renew_a_used_limit() -> None:
    pace = Pace(0.001, 1)
    assert pace.allow("anna") and not pace.allow("anna")
    for i in range(3 * SWEEP_FROM):
        pace.allow(str(i))
    assert not pace.allow("anna")


def test_recovered_limits_are_forgotten() -> None:
    pace = Pace(1e9, 1)  # odnawia się natychmiast
    for i in range(5 * SWEEP_FROM):
        pace.allow(str(i))
    assert len(pace.users) <= SWEEP_FROM


def test_slots() -> None:
    async def scenario() -> None:
        slots = Slots(1, 0.05)
        async with slots.take("anna"):
            async with slots.take("bartek"):
                pass  # inna osoba nie czeka na cudze miejsce
            with pytest.raises(TooMany):
                async with slots.take("anna"):
                    pass

        async def hold() -> None:
            async with slots.take("anna"):
                await asyncio.sleep(0.02)

        await asyncio.gather(hold(), hold())
        assert slots.users == {}

    asyncio.run(scenario())
