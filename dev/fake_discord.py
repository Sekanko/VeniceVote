"""Udaje Discorda w testach i przy pracy lokalnej: dodawanie bota do serwera, kanały i wiadomości.

Wysłane wiadomości pokazuje na stronie głównej.
"""

import secrets
from dataclasses import dataclass
from html import escape
from typing import Any
from urllib.parse import urlencode

from starlette.applications import Starlette
from starlette.requests import Request
from starlette.responses import HTMLResponse, JSONResponse, PlainTextResponse, RedirectResponse, Response
from starlette.routing import Route
from starlette.types import Receive, Scope, Send

from .fake_auth import basic, form

READ_ONLY = "203"  # kanał, na którym bot nie ma prawa pisać; do sprawdzania komunikatu o błędzie


@dataclass(frozen=True)
class Channel:
    id: str
    name: str
    position: int = 0
    type: int = 0


@dataclass(frozen=True)
class Guild:
    id: str
    name: str
    channels: tuple[Channel, ...]


@dataclass(frozen=True)
class Message:
    channel: str  # nazwa kanału
    content: str
    nonce: str


GUILDS = {
    guild.id: guild
    for guild in (
        Guild(
            "101",
            "Rada Dziesięciu",
            (
                Channel("202", "wyniki", 2),
                Channel("201", "ogólny", 1),
                Channel(READ_ONLY, "tylko-do-odczytu", 3),
                Channel("204", "Głosowy", type=2),
            ),
        ),
        Guild("102", "Gildia Gondolierów", (Channel("211", "ogłoszenia", type=5),)),
        Guild("103", "Bractwo Szklarzy", (Channel("221", "piec", 1), Channel("222", "wystawa", 2))),
    )
}


class FakeDiscord:
    def __init__(self, client_id: str, client_secret: str, bot_token: str) -> None:
        self.client_id, self.client_secret, self.bot_token = client_id, client_secret, bot_token
        self.messages: list[Message] = []
        self.joined: set[str] = set()  # serwery, na których jest bot
        self.failures: list[int] = []  # statusy najbliższych odpowiedzi na wysłanie wiadomości
        self._codes: dict[str, Guild] = {}
        self._app = Starlette(
            routes=[
                Route("/", self._home),
                Route("/messages", self._list),
                Route("/oauth2/authorize", self._authorize),
                Route("/api/oauth2/token", self._token, methods=["POST"]),
                Route("/api/v10/guilds/{id}/channels", self._channels),
                Route("/api/v10/channels/{id}/messages", self._post, methods=["POST"]),
            ]
        )

    async def __call__(self, scope: Scope, receive: Receive, send: Send) -> None:
        await self._app(scope, receive, send)

    async def _home(self, _: Request) -> Response:
        return _page(
            "".join(
                f'<h2>#{escape(m.channel)}</h2><pre style="white-space:pre-wrap">{escape(m.content)}</pre>'
                for m in self.messages
            )
            or "<p>Bot nic jeszcze nie wysłał.</p>"
        )

    async def _list(self, _: Request) -> Response:
        return JSONResponse([{"channel": m.channel, "content": m.content} for m in self.messages])

    async def _authorize(self, request: Request) -> Response:
        query = dict(request.query_params)
        expected = {"client_id": self.client_id, "scope": "bot identify", "response_type": "code"}
        if not expected.items() <= query.items():
            return PlainTextResponse("nieprawidłowe żądanie", 400)

        def back(**extra: str) -> str:
            return f"{query['redirect_uri']}?{urlencode(extra | {'state': query.get('state', '')})}"

        guild = GUILDS.get(query.get("guild_id", ""))
        if guild:
            code = secrets.token_urlsafe()
            self._codes[code] = guild
            self.joined.add(guild.id)
            return RedirectResponse(back(code=code, guild_id=guild.id), 302)
        links = "".join(
            f'<p><a href="?{escape(urlencode(query | {"guild_id": g.id}))}">{escape(g.name)}</a></p>'
            for g in GUILDS.values()
        )
        cancel = escape(back(error="access_denied"))
        return _page(f'<p>Do którego serwera dodać bota?</p>{links}<p><a href="{cancel}">Anuluj</a></p>')

    async def _token(self, request: Request) -> Response:
        data = await form(request)
        guild = self._codes.pop(data.get("code", ""), None)
        allowed = basic(request, self.client_id, self.client_secret)
        if guild is None or not allowed or data.get("grant_type") != "authorization_code":
            return JSONResponse({"error": "invalid_grant"}, 400)
        return JSONResponse(
            {"access_token": "nieużywany", "token_type": "Bearer", "guild": {"id": guild.id, "name": guild.name}}
        )

    def _is_bot(self, request: Request) -> bool:
        return request.headers.get("Authorization") == f"Bot {self.bot_token}"

    async def _channels(self, request: Request) -> Response:
        if not self._is_bot(request):
            return JSONResponse({"message": "401: Unauthorized"}, 401)
        guild = GUILDS.get(request.path_params["id"])
        if guild is None or guild.id not in self.joined:
            return JSONResponse({"message": "Unknown Guild"}, 404)
        return JSONResponse([vars(channel) for channel in guild.channels])

    async def _post(self, request: Request) -> Response:
        if not self._is_bot(request):
            return JSONResponse({"message": "401: Unauthorized"}, 401)
        if self.failures:
            return JSONResponse({"message": "błąd na życzenie testu", "retry_after": 0.05}, self.failures.pop(0))
        data: dict[str, Any] = await request.json()
        content, nonce = data.get("content"), data.get("nonce", "")
        if not content or len(nonce) > 25 or data.get("allowed_mentions") != {"parse": []}:
            return JSONResponse({"message": "Invalid Form Body"}, 400)
        joined = [channel for guild in GUILDS.values() if guild.id in self.joined for channel in guild.channels]
        channel = next((c for c in joined if c.id == request.path_params["id"]), None)
        if channel is None:
            return JSONResponse({"message": "Unknown Channel"}, 404)
        if channel.id == READ_ONLY:
            return JSONResponse({"message": "Missing Permissions"}, 403)
        if all(message.nonce != nonce for message in self.messages):
            self.messages.append(Message(channel.name, content, nonce))
        return JSONResponse({"id": "1"})


def _page(body: str) -> Response:
    return HTMLResponse(f"""<!doctype html><html lang="pl"><meta charset="utf-8">
<meta name="viewport" content="width=device-width"><title>Zastępczy Discord</title>
<body style="font:18px system-ui;max-width:40rem;margin:3rem auto;padding:0 1rem">
<h1>Zastępczy Discord</h1>{body}""")
