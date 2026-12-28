"""Rozmowa z SekankoAuth: authorization code + PKCE, odświeżanie, profil i sprawdzanie podpisów."""

import asyncio
import hashlib
import logging
import time
from collections.abc import Callable, Coroutine
from dataclasses import dataclass
from typing import Any
from urllib.parse import quote, urlencode

import httpx
import jwt

from venicevote.core.config import Config
from venicevote.core.seal import b64

log = logging.getLogger(__name__)

PATIENCE = 10  # sekundy na jedną odpowiedź
CLOCK_SKEW = 60  # sekundy
KEYS_PAUSE = 5  # sekundy; nieznany podpis nie może wymuszać pobierania kluczy bez końca

# Konto zablokowane lub wylogowane oraz klient wyłączony w SekankoAuth. Inne błędy to awaria i nikogo nie wylogowują.
REFUSALS = {"invalid_grant", "unauthorized_client"}


class Refused(Exception):
    """SekankoAuth świadomie odmówiło wydania tokenów."""


class Unusable(Exception):
    """Odpowiedź albo token, którym nie można ufać."""


@dataclass(frozen=True)
class Tokens:
    access: str
    refresh: str
    id: str
    expires_in: int


class Flights:
    """Równoległe prośby o to samo czekają na jedno wykonanie. Zerwane żądanie go nie przerywa."""

    def __init__(self) -> None:
        self._tasks: dict[object, asyncio.Task[Any]] = {}

    async def do[T](self, key: object, make: Callable[[], Coroutine[Any, Any, T]]) -> T:
        task = self._tasks.get(key)
        if task is None:
            task = asyncio.create_task(make())
            self._tasks[key] = task
            task.add_done_callback(lambda _: self._tasks.pop(key, None))
        result: T = await asyncio.shield(task)
        return result


class SekankoAuth:
    def __init__(self, config: Config) -> None:
        self.client_id = config.client_id
        self._config = config
        self._redirect = config.public_url + "/api/auth/callback"
        self._http = httpx.AsyncClient(timeout=PATIENCE)
        self._flights = Flights()
        self._metadata: dict[str, Any] | None = None
        self._keys: dict[str, jwt.PyJWK] = {}
        self._keys_at = float("-inf")

    async def close(self) -> None:
        await self._http.aclose()

    async def _discover(self) -> dict[str, Any]:
        """Konfigurację pobieramy przy pierwszym użyciu, więc nasz start nie zależy od SekankoAuth."""
        if self._metadata is None:
            self._metadata = await self._flights.do("discovery", self._fetch_metadata)
        return self._metadata

    async def _fetch_metadata(self) -> dict[str, Any]:
        issuer = self._config.issuer
        found = await self._get_json(issuer.rstrip("/") + "/.well-known/openid-configuration")
        if found.get("issuer") != issuer:
            raise Unusable(f"SekankoAuth przedstawia się jako {found.get('issuer')!r}")
        return found

    async def _get_json(self, url: str, headers: dict[str, str] | None = None) -> dict[str, Any]:
        async with asyncio.timeout(PATIENCE):
            response = await self._http.get(url, headers=headers)
        response.raise_for_status()
        return _json(response)

    async def authorize_url(self, state: str, nonce: str, verifier: str) -> str:
        endpoint = (await self._discover())["authorization_endpoint"]
        return f"{endpoint}?" + urlencode(
            {
                "response_type": "code",
                "client_id": self._config.client_id,
                "redirect_uri": self._redirect,
                "scope": "openid profile",
                "state": state,
                "nonce": nonce,
                "code_challenge": b64(hashlib.sha256(verifier.encode()).digest()),
                "code_challenge_method": "S256",
            }
        )

    async def logout_url(self, id_token: str) -> str:
        endpoint = (await self._discover())["end_session_endpoint"]
        after = self._config.public_url + "/"
        return f"{endpoint}?" + urlencode({"id_token_hint": id_token, "post_logout_redirect_uri": after})

    async def exchange(self, code: str, verifier: str) -> Tokens:
        return await self._token(
            {
                "grant_type": "authorization_code",
                "code": code,
                "redirect_uri": self._redirect,
                "code_verifier": verifier,
            }
        )

    async def refresh(self, refresh_token: str) -> Tokens:
        return await self._token({"grant_type": "refresh_token", "refresh_token": refresh_token})

    async def _token(self, form: dict[str, str]) -> Tokens:
        endpoint = (await self._discover())["token_endpoint"]
        credentials = (quote(self._config.client_id, safe=""), quote(self._config.client_secret, safe=""))
        async with asyncio.timeout(PATIENCE):
            response = await self._http.post(endpoint, data=form, auth=credentials)
        found = _json(response)
        if response.status_code != 200:
            error = found.get("error")
            raise (Refused if error in REFUSALS else Unusable)(f"{response.status_code} {error}")
        try:
            return Tokens(
                access=str(found["access_token"]),
                refresh=str(found.get("refresh_token") or form.get("refresh_token", "")),
                id=str(found.get("id_token") or ""),
                expires_in=int(found.get("expires_in", 0)),
            )
        except (KeyError, TypeError, ValueError) as error:
            raise Unusable("niepełna odpowiedź z tokenami") from error

    async def profile(self, access_token: str, subject: str) -> dict[str, Any]:
        endpoint = (await self._discover())["userinfo_endpoint"]
        found = await self._get_json(endpoint, {"Authorization": f"Bearer {access_token}"})
        if found.get("sub") != subject:
            raise Unusable("userinfo dotyczy innego konta")
        return found

    async def verify(self, token: str, *, audience: str | None, expires: bool = True) -> dict[str, Any]:
        """Sprawdza podpis, wystawcę, odbiorcę i ważność. Zwraca treść tokenu."""
        try:
            key = await self._key(str(jwt.get_unverified_header(token).get("kid")))
            claims: dict[str, Any] = jwt.decode(
                token,
                key,
                algorithms=["RS256"],
                issuer=self._config.issuer,
                audience=audience,
                leeway=CLOCK_SKEW,
                options={
                    "verify_aud": audience is not None,
                    "verify_exp": expires,
                    "require": ["iss", "sub", *(["exp"] if expires else []), *(["aud"] if audience else [])],
                },
            )
        except jwt.PyJWTError as error:
            raise Unusable(str(error)) from error
        return claims

    async def _key(self, kid: str) -> jwt.PyJWK:
        if kid not in self._keys and time.monotonic() - self._keys_at > KEYS_PAUSE:
            await self._flights.do("keys", self._fetch_keys)
        if kid not in self._keys:
            raise Unusable("nieznany klucz podpisu")
        return self._keys[kid]

    async def _fetch_keys(self) -> None:
        found = await self._get_json((await self._discover())["jwks_uri"])
        self._keys = {str(key.key_id): key for key in jwt.PyJWKSet.from_dict(found).keys}
        self._keys_at = time.monotonic()


def _json(response: httpx.Response) -> dict[str, Any]:
    try:
        found = response.json()
    except ValueError:
        found = None
    if not isinstance(found, dict):
        raise Unusable(f"nieoczekiwana odpowiedź {response.status_code} z {response.url.path}")
    return found
