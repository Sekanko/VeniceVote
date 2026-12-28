"""To, co przejmujemy z konta w SekankoAuth: nazwa i awatar."""

from dataclasses import dataclass
from typing import Any
from urllib.parse import urlsplit


@dataclass(frozen=True)
class Profile:
    id: str
    name: str
    avatar_url: str

    @classmethod
    def of(cls, claims: dict[str, Any]) -> "Profile":
        candidates = (str(claims.get(key) or "").strip() for key in ("nickname", "name", "preferred_username"))
        name = next(filter(None, candidates), "Gracz")
        return cls(str(claims["sub"]), name, safe_avatar(str(claims.get("picture") or "")))

    @property
    def search_name(self) -> str:
        return self.name.lower()  # tylko to, co i tak widać: nazwa użytkownika bywa loginem


def safe_avatar(url: str) -> str:
    """Przepuszcza tylko awatary z Discorda: innych SekankoAuth nie wystawia, a CSP i tak je blokuje."""
    try:
        parts = urlsplit(url)
    except ValueError:
        return ""
    return url if parts.scheme == "https" and parts.netloc == "cdn.discordapp.com" else ""
