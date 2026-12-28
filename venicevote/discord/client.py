"""Wąski klient API Discorda: dodanie bota do serwera, lista kanałów, wysłanie wiadomości.

Bot nie łączy się z bramką na żywo. Używa tylko zwykłych żądań HTTP.
"""

import asyncio
import logging
import uuid
from typing import Any
from urllib.parse import quote, urlencode

import httpx

from venicevote.core import config
from venicevote.core.errors import AppError, Conflict
from venicevote.core.seal import b64
from venicevote.discord.models import DiscordChannel

log = logging.getLogger(__name__)

PERMISSIONS = 1 << 10 | 1 << 11  # VIEW_CHANNEL i SEND_MESSAGES; o nic więcej nie prosimy
WRITABLE = (0, 5)  # kanały, na których da się pisać: tekstowe i ogłoszeń
SUPPRESS_EMBEDS = 1 << 2  # link w wiadomości nie rozwija się w podgląd

MAX_CONTENT = 2000
TIMEOUT = 10  # sekundy na jedną odpowiedź
PATIENCE = 3  # tyle najdłużej czekamy na prośbę Discorda o zwolnienie, zanim oddamy błąd


class NoPermission(Conflict):
    def __init__(self) -> None:
        super().__init__(
            "discord_forbidden",
            "Bot nie może pisać na tym kanale. "
            "Nadaj mu tam uprawnienia „Wyświetlanie kanału” i „Wysyłanie wiadomości”.",
        )


class Gone(Conflict):
    def __init__(self) -> None:
        super().__init__("discord_gone", "Nie ma już tego kanału albo bota na tym serwerze Discorda.")


class Unavailable(AppError):
    def __init__(self) -> None:
        super().__init__(503, "discord_unavailable", "Discord nie odpowiada. Spróbuj za chwilę.")


class Client:
    def __init__(self, settings: config.Discord, public_url: str) -> None:
        self._settings = settings
        self._redirect = public_url + "/api/discord/callback"
        # Takiego User-Agent wymaga Discord.
        self._http = httpx.AsyncClient(timeout=TIMEOUT, headers={"User-Agent": f"DiscordBot ({public_url}, 1.0)"})

    async def close(self) -> None:
        await self._http.aclose()

    def invite_url(self, state: str) -> str:
        """Strona Discorda, na której wybiera się serwer dla bota.

        Zakres identify jest potrzebny tylko po to, żeby Discord oddał kod. Bez kodu znalibyśmy serwer jedynie
        z adresu w przeglądarce, który każdy może podrobić.
        """
        return f"{self._settings.url}/oauth2/authorize?" + urlencode(
            {
                "client_id": self._settings.client_id,
                "scope": "bot identify",
                "permissions": PERMISSIONS,
                "response_type": "code",
                "redirect_uri": self._redirect,
                "state": state,
            }
        )

    async def exchange(self, code: str) -> tuple[str, str]:
        """Zamienia kod na id i nazwę serwera, do którego właśnie dodano bota. Tokenu tej osoby nie zapisujemy."""
        found = await self._send(
            self._http.build_request(
                "POST",
                f"{self._settings.url}/api/oauth2/token",
                data={"grant_type": "authorization_code", "code": code, "redirect_uri": self._redirect},
            ),
            auth=httpx.BasicAuth(self._settings.client_id, self._settings.client_secret),
        )
        guild = found.get("guild") or {}
        if not guild.get("id"):
            raise ValueError("Discord nie podał serwera")
        return str(guild["id"]), str(guild.get("name", ""))

    async def channels(self, guild_id: str) -> list[DiscordChannel]:
        """Kanały, które bot widzi i na których da się pisać, w kolejności z Discorda."""
        found = await self._bot("GET", f"/guilds/{quote(guild_id, safe='')}/channels")
        writable = sorted((c for c in found if c["type"] in WRITABLE), key=lambda c: c.get("position", 0))
        return [DiscordChannel(id=c["id"], name=c["name"]) for c in writable]

    async def send(self, channel_id: str, content: str, nonce: str) -> None:
        """Wysyła wiadomość. Powtórka z tym samym nonce w ciągu kilku minut nie tworzy drugiej."""
        message = {
            "content": _truncate(content, MAX_CONTENT),
            "flags": SUPPRESS_EMBEDS,
            "nonce": nonce,
            "enforce_nonce": True,
            "allowed_mentions": {"parse": []},  # nikt nie wywoła @everyone tytułem ankiety
        }
        await self._bot("POST", f"/channels/{quote(channel_id, safe='')}/messages", message)

    async def _bot(self, method: str, path: str, message: dict[str, Any] | None = None) -> Any:
        headers = {"Authorization": f"Bot {self._settings.bot_token}"}
        url = f"{self._settings.url}/api/v10{path}"
        return await self._send(self._http.build_request(method, url, json=message, headers=headers))

    async def _send(self, request: httpx.Request, auth: httpx.BasicAuth | None = None) -> Any:
        response = await self._try(request, auth)
        if response.status_code == 429:
            wait = _retry_after(response)
            if wait <= PATIENCE:
                await asyncio.sleep(wait)
                response = await self._try(request, auth)
        if response.is_success:
            return response.json()
        match response.status_code:
            case 429:
                raise Unavailable
            case 403:
                raise NoPermission
            case 404:
                raise Gone
        # Np. 401 to zły token bota: użytkownik nic z tym nie zrobi, więc szczegóły idą do logu.
        log.error(
            "Discord odmówił: %s %s %d %s",
            request.method,
            request.url.path,
            response.status_code,
            _truncate(response.text, 300),
        )
        raise Unavailable

    async def _try(self, request: httpx.Request, auth: httpx.BasicAuth | None) -> httpx.Response:
        try:
            async with asyncio.timeout(TIMEOUT):
                return await self._http.send(request, auth=auth)
        except (httpx.HTTPError, TimeoutError) as error:
            log.warning("Discord nie odpowiada: %r", error)
            raise Unavailable from error


def _retry_after(response: httpx.Response) -> float:
    try:
        return max(float(response.json()["retry_after"]), 0.1)
    except (ValueError, KeyError, TypeError):
        return 0.1


def nonce_of(value: uuid.UUID) -> str:
    """Discord przyjmuje najwyżej 25 znaków, a UUID zapisany w base64 ma 22."""
    return b64(value.bytes)


def _truncate(text: str, limit: int) -> str:
    return text if len(text) <= limit else text[: limit - 1] + "…"
