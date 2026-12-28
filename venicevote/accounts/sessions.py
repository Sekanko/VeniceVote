"""Własne sesje aplikacji.

Klient dostaje wyłącznie losowy token sesji. Tokeny SekankoAuth zostają w bazie, zaszyfrowane.
"""

import asyncio
import logging
import secrets
import sqlite3
from dataclasses import dataclass

import httpx
from starlette.requests import HTTPConnection

from venicevote.accounts.models import User
from venicevote.accounts.oidc import Flights, Refused, SekankoAuth, Tokens, Unusable
from venicevote.accounts.profile import Profile
from venicevote.accounts.users import user_of
from venicevote.core.clock import now_ms
from venicevote.core.config import Config
from venicevote.core.errors import Unauthenticated
from venicevote.core.seal import BadSeal, Sealer, hash_token
from venicevote.database.store import Store

log = logging.getLogger(__name__)

SESSION_TTL = 30 * 24 * 3600
RECHECK_AFTER = 15 * 60  # najdłuższy czas, przez który zablokowane konto może jeszcze działać
RETRY_AFTER = 60  # przerwa między próbami, gdy SekankoAuth nie odpowiada
ADMIN_ROLE = "ROLE_ADMIN"  # rola z SekankoAuth; pozwala rozpatrywać zgłoszenia treści

REFRESH, ID = "refresh", "id"  # etykiety szyfrogramów

OUTAGE = (httpx.HTTPError, TimeoutError, Unusable, KeyError)


@dataclass(frozen=True)
class Session:
    user: User
    admin: bool
    hash: bytes  # skrót tokenu, którym przedstawiła się ta osoba

    @property
    def user_id(self) -> str:
        return self.user.id


class Sessions:
    def __init__(self, config: Config, store: Store, auth: SekankoAuth, recheck_every: float = 60) -> None:
        """recheck_every: co tyle sekund sprawdzamy, czy sesja otwartego połączenia nadal obowiązuje."""
        self.secure = config.secure
        self._store, self._auth, self._recheck_every = store, auth, recheck_every
        self._sealer = Sealer(config.secret_key)
        self._flights = Flights()

    def cookie_name(self, name: str) -> str:
        """Prefiks __Host- sprawia, że sąsiednia subdomena nie podrzuci nam swojego ciasteczka."""
        return "__Host-" + name if self.secure else name

    def token_of(self, conn: HTTPConnection) -> str:
        header = conn.headers.get("Authorization", "")
        if header.startswith("Bearer "):
            return header.removeprefix("Bearer ")
        return conn.cookies.get(self.cookie_name("vv_session"), "")

    async def authenticate(self, conn: HTTPConnection) -> Session:
        token = self.token_of(conn)
        if not token:
            raise Unauthenticated
        return await self._resolve(hash_token(token))

    async def wait_for_end(self, session: Session) -> None:
        """Kończy się, gdy sesja wygaśnie. Używają tego długie połączenia WebSocket."""
        while True:
            await asyncio.sleep(self._recheck_every)
            try:
                await self._resolve(session.hash)
            except Unauthenticated:
                return
            except Exception:
                log.exception("sprawdzanie sesji")

    async def _resolve(self, token_hash: bytes) -> Session:
        row = self._load(token_hash)
        if row["checked_until"] <= now_ms():
            # Refresh token jest jednorazowy, więc równoległe żądania tej sesji czekają na jedno odświeżenie.
            await self._flights.do(token_hash, lambda: self._refresh(token_hash))
            row = self._load(token_hash)
        return Session(user_of(row), bool(row["admin"]), token_hash)

    def _load(self, token_hash: bytes) -> sqlite3.Row:
        row = self._store.one(
            """SELECT sessions.*, users.* FROM sessions JOIN users ON users.id = sessions.user_id
               WHERE token_hash = ? AND expires_at > ?""",
            (token_hash, now_ms()),
        )
        if row is None:
            raise Unauthenticated
        return row

    async def _refresh(self, token_hash: bytes) -> None:
        row = self._load(token_hash)
        if row["checked_until"] > now_ms():
            return  # ktoś odświeżył sesję między odczytem a wejściem tutaj
        try:
            tokens = await self._auth.refresh(self._sealer.open(REFRESH, row["refresh_token"]).decode())
        except BadSeal:  # zmieniony SECRET_KEY
            log.warning("sesji nie da się odszyfrować, wylogowuję")
            self.end(token_hash)
            raise Unauthenticated from None
        except Refused:
            self.end(token_hash)
            raise Unauthenticated from None
        except OUTAGE as error:
            log.warning("SekankoAuth nie odpowiada, sesja zostaje: %r", error)
            self._store.run(
                "UPDATE sessions SET checked_until = ? WHERE token_hash = ?",
                (now_ms() + RETRY_AFTER * 1000, token_hash),
            )
            return

        # Nowy token zapisujemy od razu, zanim zapytamy o cokolwiek więcej: stary już nie działa.
        self._store.run(
            "UPDATE sessions SET refresh_token = ?, id_token = ?, checked_until = ? WHERE token_hash = ?",
            (
                self._sealer.seal(REFRESH, tokens.refresh.encode()),
                self._sealer.seal(ID, tokens.id.encode()) if tokens.id else row["id_token"],
                _checked_until(tokens),
                token_hash,
            ),
        )
        admin = await self._is_admin(tokens)
        self._store.run("UPDATE sessions SET admin = ? WHERE token_hash = ?", (admin, token_hash))
        # Nazwa i awatar są miłym dodatkiem; ich brak nie może nikogo wylogować.
        try:
            fresh = Profile.of(await self._auth.profile(tokens.access, row["user_id"]))
        except OUTAGE as error:
            log.warning("nie udało się odświeżyć profilu: %r", error)
            return
        # Brakującego wiersza nie wstawiamy: konto mogło zostać usunięte w trakcie odświeżania.
        self._store.run(
            "UPDATE users SET display_name = ?, search_name = ?, avatar_url = ? WHERE id = ?",
            (fresh.name, fresh.search_name, fresh.avatar_url, fresh.id),
        )

    async def _is_admin(self, tokens: Tokens) -> bool:
        """Czyta role z access tokenu: SekankoAuth nie podaje ich nigdzie indziej."""
        try:
            claims = await self._auth.verify(tokens.access, audience=None)
        except OUTAGE as error:
            log.warning("nie udało się odczytać ról: %r", error)
            return False
        roles = claims.get("roles")
        return isinstance(roles, list) and ADMIN_ROLE in roles

    async def start(self, tokens: Tokens, subject: str) -> str:
        """Zakłada sesję po udanym logowaniu i zwraca jej token."""
        user = Profile.of(await self._auth.profile(tokens.access, subject))
        admin = await self._is_admin(tokens)
        token = secrets.token_urlsafe(32)
        with self._store.tx():
            self._store.run(
                """INSERT INTO users (id, display_name, search_name, avatar_url) VALUES (?, ?, ?, ?)
                   ON CONFLICT (id) DO UPDATE SET display_name = excluded.display_name,
                       search_name = excluded.search_name, avatar_url = excluded.avatar_url""",
                (user.id, user.name, user.search_name, user.avatar_url),
            )
            self._store.run(
                """INSERT INTO sessions (token_hash, user_id, refresh_token, id_token, checked_until, expires_at, admin)
                   VALUES (?, ?, ?, ?, ?, ?, ?)""",
                (
                    hash_token(token),
                    user.id,
                    self._sealer.seal(REFRESH, tokens.refresh.encode()),
                    self._sealer.seal(ID, tokens.id.encode()),
                    _checked_until(tokens),
                    now_ms() + SESSION_TTL * 1000,
                    admin,
                ),
            )
        return token

    def end(self, token_hash: bytes) -> None:
        self._store.run("DELETE FROM sessions WHERE token_hash = ?", (token_hash,))

    def clean_up(self) -> None:
        """Usuwa wygasłe sesje."""
        self._store.run("DELETE FROM sessions WHERE expires_at <= ?", (now_ms(),))

    async def logout(self, token: str) -> str:
        """Kończy sesję i zwraca adres, pod którym kończy się też sesja w SekankoAuth."""
        target, token_hash = "/", hash_token(token)
        try:
            id_token = self._sealer.open(ID, self._load(token_hash)["id_token"]).decode()
            target = await self._auth.logout_url(id_token)
        except Unauthenticated:
            pass
        except (BadSeal, *OUTAGE) as error:
            log.warning("wylogowanie tylko lokalne: %r", error)
        self.end(token_hash)
        return target


def _checked_until(tokens: Tokens) -> int:
    seconds = min(RECHECK_AFTER, tokens.expires_in) if tokens.expires_in > 0 else RECHECK_AFTER
    return now_ms() + seconds * 1000
