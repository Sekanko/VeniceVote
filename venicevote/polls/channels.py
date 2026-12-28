"""Kanał Discorda, na który trafi wynik ankiety."""

from dataclasses import dataclass
from typing import Protocol


class Channels(Protocol):
    """Tyle ankiety wiedzą o Discordzie. Resztą zajmuje się pakiet discord."""

    async def resolve(self, user_id: str, guild_id: str, channel_id: str) -> tuple[str, str]:
        """Sprawdza, czy ta osoba może wysyłać na ten kanał. Zwraca nazwy serwera i kanału."""


@dataclass(frozen=True)
class Announcement:
    guild_id: str
    guild_name: str
    channel_id: str
    channel_name: str
    auto: bool
    message: str
