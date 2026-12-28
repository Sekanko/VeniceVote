"""Bramka HTTP: przez nią przechodzi każde żądanie, zanim trafi do właściwej funkcji.

Sprawdza pochodzenie i sesję, pilnuje limitów i czyta treść żądania. Trasa, której nie ma na liście PUBLIC, wymaga
zalogowania, więc nowej nie da się przypadkiem zostawić otwartej.
"""

import logging
from contextlib import AsyncExitStack
from typing import Protocol
from urllib.parse import urlsplit

from starlette.requests import HTTPConnection
from starlette.types import ASGIApp, Receive, Scope, Send

from venicevote.core.errors import AppError, Forbidden, TooMany
from venicevote.core.limits import Pace, Slots
from venicevote.web.origin import client_ip, netloc, network, same_origin
from venicevote.web.responses import error_response
from venicevote.web.transfer import TooSlow, deliver, read, replay

log = logging.getLogger(__name__)

REPORTS = ("POST", "/api/reports")
ACCOUNT_DELETED = ("POST", "/api/auth/account-deleted")
TEMPLATES = ("GET", "/api/templates")
PUBLIC = {
    ("GET", "/api/health"),
    ("GET", "/api/auth/login"),
    ("GET", "/api/auth/callback"),
    ("POST", "/api/auth/logout"),
    ACCOUNT_DELETED,
    REPORTS,  # zgłosić treść może każdy, także bez konta
}

MAX_BODY = 256 << 10
MAX_BODIES = {REPORTS: 32 << 10, ACCOUNT_DELETED: 16 << 10}
WRITE_TIMEOUT = 60  # sekundy na odebranie odpowiedzi

MAX_WAIT = 8  # krótsze niż limit przeglądarki (10 s), żeby zdążyła dostać odpowiedź
MAX_AT_ONCE = 6
# Lista szablonów bywa wielka: tyle takich odpowiedzi powstaje naraz w całej aplikacji. Kto odbiera ją wolniej niż
# HEAVY_WRITE_TIMEOUT, zwalnia miejsce innym.
MAX_HEAVY = 2
HEAVY_WRITE_TIMEOUT = 2


class Session(Protocol):
    @property
    def user_id(self) -> str: ...


class Sessions(Protocol):
    async def authenticate(self, conn: HTTPConnection) -> Session:
        """Zwraca sesję osoby, która przysłała żądanie, albo zgłasza Unauthenticated."""


class Gate:
    def __init__(self, app: ASGIApp, sessions: Sessions, public_url: str) -> None:
        self._app, self._sessions = app, sessions
        self._host = urlsplit(public_url).netloc
        self._reads, self._writes = Pace(10, 100), Pace(5, 60)
        self._at_once = Slots(MAX_AT_ONCE, MAX_WAIT)
        self._heavy, self._all_heavy = Slots(1, MAX_WAIT), Slots(MAX_HEAVY, MAX_WAIT)
        # Pięć zgłoszeń od razu, potem jedno na 10 minut z tego samego łącza. Każde może wysłać e-mail. Kto ma większą
        # pulę adresów IPv6, trafia dodatkowo na wspólny limit całej puli.
        self._reports, self._report_pools = Pace(1 / 600, 5), Pace(1 / 120, 20)

    async def __call__(self, scope: Scope, receive: Receive, send: Send) -> None:
        if scope["type"] == "lifespan":
            await self._app(scope, receive, send)
            return
        try:
            async with AsyncExitStack() as held:
                await self._admit(HTTPConnection(scope), held)
                if scope["type"] == "http":
                    route = (scope["method"], scope["path"])
                    body = await read(receive, MAX_BODIES.get(route, MAX_BODY))
                    receive = replay(body, receive)
                    send = deliver(send, HEAVY_WRITE_TIMEOUT if route == TEMPLATES else WRITE_TIMEOUT)
                await self._app(scope, receive, send)
        except AppError as error:
            await error_response(error)(scope, receive, send)
        except TooSlow:
            log.warning("klient za wolno odbierał %s, rozłączam", scope["path"])

    async def _admit(self, conn: HTTPConnection, held: AsyncExitStack) -> None:
        socket = conn.scope["type"] == "websocket"
        method = "GET" if socket else conn.scope["method"]
        route = (method, conn.scope["path"])
        if not (self._own_socket(conn) if socket else same_origin(conn, method)):
            raise Forbidden("cross_origin", "Żądanie z innej strony.")
        if route == REPORTS:
            self._limit_reports(client_ip(conn))
        if route in PUBLIC:
            return
        session = await self._sessions.authenticate(conn)
        conn.state.session = session
        user_id = session.user_id
        if not (self._reads if method in ("GET", "HEAD") else self._writes).allow(user_id):
            raise TooMany
        if socket:
            return  # pokój trwa godzinami, więc nie zajmuje miejsca zwykłym żądaniom
        await held.enter_async_context(self._at_once.take(user_id))
        if route == TEMPLATES:
            await held.enter_async_context(self._heavy.take(user_id))
            await held.enter_async_context(self._all_heavy.take())

    def _own_socket(self, conn: HTTPConnection) -> bool:
        origin = conn.headers.get("Origin")
        return not origin or netloc(origin) in (conn.headers.get("Host", "").lower(), self._host.lower())

    def _limit_reports(self, ip: str) -> None:
        link, pool = network(ip)
        if not self._reports.allow(link) or (pool and not self._report_pools.allow(pool)):
            raise TooMany("Zbyt wiele zgłoszeń naraz. Spróbuj za 10 minut albo napisz e-mail.")
