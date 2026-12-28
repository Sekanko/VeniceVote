"""Przebieg logowania: od wyjścia do SekankoAuth do założenia sesji."""

import json
import secrets
from dataclasses import asdict, dataclass
from urllib.parse import unquote, urlsplit

from venicevote.accounts.oidc import SekankoAuth, Unusable
from venicevote.accounts.sessions import Sessions
from venicevote.core.clock import now_ms
from venicevote.core.config import Config
from venicevote.core.seal import BadSeal, Sealer, b64, unb64

LOGIN_TTL = 3600  # w tym czasie trzeba zdążyć także założyć konto, jeśli ktoś przychodzi z linku z zaproszeniem
LABEL = "login"  # etykieta szyfrogramu


@dataclass(frozen=True)
class Attempt:
    """Rozpoczęte logowanie. Czeka w zaszyfrowanym ciasteczku, więc porzucone nie zajmują bazy."""

    state: str
    nonce: str
    verifier: str
    return_to: str
    expires_at: int


class Login:
    def __init__(self, config: Config, auth: SekankoAuth, sessions: Sessions) -> None:
        self._auth, self._sessions = auth, sessions
        self._sealer = Sealer(config.secret_key)

    async def start(self, return_to: str) -> tuple[str, str]:
        """Zwraca adres logowania w SekankoAuth i treść ciasteczka z rozpoczętą próbą."""
        attempt = Attempt(
            state=secrets.token_urlsafe(32),
            nonce=secrets.token_urlsafe(32),
            verifier=secrets.token_urlsafe(32),
            return_to=return_to,
            expires_at=now_ms() + LOGIN_TTL * 1000,
        )
        target = await self._auth.authorize_url(attempt.state, attempt.nonce, attempt.verifier)
        return target, b64(self._sealer.seal(LABEL, json.dumps(asdict(attempt)).encode()))

    def read(self, cookie: str) -> Attempt | None:
        try:
            return Attempt(**json.loads(self._sealer.open(LABEL, unb64(cookie))))
        except (BadSeal, ValueError, TypeError):  # TypeError: zaczęte w innej wersji aplikacji
            return None

    async def finish(self, attempt: Attempt, code: str) -> str:
        """Zakłada sesję i zwraca jej token."""
        tokens = await self._auth.exchange(code, attempt.verifier)
        claims = await self._auth.verify(tokens.id, audience=self._auth.client_id)
        if claims.get("nonce") != attempt.nonce:
            raise Unusable("nonce się nie zgadza")
        if not tokens.refresh:
            raise Unusable("SekankoAuth nie wydał refresh tokena: klient musi być poufny")
        return await self._sessions.start(tokens, claims["sub"])


def safe_return_to(raw: str) -> str:
    """Przepuszcza tylko ścieżki wewnątrz aplikacji."""
    try:
        path = unquote(urlsplit(raw).path)
    except ValueError:
        return "/"
    # Znaki sterujące przeglądarka pomija, więc „/<tab>/obca.strona” stałoby się adresem obcej strony.
    hidden = any(ord(char) < 32 or ord(char) == 127 for char in raw)
    if hidden or not raw.startswith("/") or raw.startswith("//") or "\\" in raw or path.startswith("/api/"):
        return "/"
    return raw
