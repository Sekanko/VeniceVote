"""Udaje SekankoAuth w testach i przy pracy lokalnej (`python -m dev`).

Odtwarza to, na czym polegamy: PKCE, client_secret_basic, jednorazowe refresh tokeny, /userinfo, wylogowanie
i powiadomienie o usunięciu konta. Hasła nie ma: konto wybiera się z listy.
"""

import asyncio
import base64
import hashlib
import json
import secrets
import time
from collections.abc import Callable
from dataclasses import dataclass
from functools import cache
from html import escape
from typing import Any
from urllib.parse import parse_qsl, urlencode

import jwt
from cryptography.hazmat.primitives.asymmetric import rsa
from jwt.algorithms import RSAAlgorithm
from starlette.applications import Starlette
from starlette.requests import Request
from starlette.responses import HTMLResponse, JSONResponse, PlainTextResponse, RedirectResponse, Response
from starlette.routing import Route
from starlette.types import Receive, Scope, Send

ACCESS_TTL = 900


@dataclass(frozen=True)
class Account:
    id: str
    name: str
    picture: str = ""
    admin: bool = False


@dataclass(frozen=True)
class Grant:
    account: Account
    nonce: str
    challenge: str
    redirect: str


@cache
def signing_key() -> rsa.RSAPrivateKey:
    return rsa.generate_private_key(65537, 2048)


async def form(request: Request) -> dict[str, str]:
    return dict(parse_qsl((await request.body()).decode()))


def basic(request: Request, client_id: str, client_secret: str) -> bool:
    expected = base64.b64encode(f"{client_id}:{client_secret}".encode()).decode()
    return request.headers.get("Authorization") == f"Basic {expected}"


class FakeAuth:
    def __init__(
        self,
        issuer: str,
        client_id: str,
        client_secret: str,
        accounts: list[Account],
        make_key: Callable[[], rsa.RSAPrivateKey] = signing_key,
    ) -> None:
        self.issuer, self.client_id, self.client_secret = issuer, client_id, client_secret
        self.accounts = {account.id: account for account in accounts}
        self.blocked: set[str] = set()  # odświeżenie tokenu kończy się odmową, jak dla zablokowanego konta
        self.down = False  # awaria całego serwera
        self.hanging = False  # żądania czekają, aż to się zmieni
        self.refreshes = 0  # udane odświeżenia
        self._key = make_key()
        self._codes: dict[str, Grant] = {}
        self._refresh: dict[str, Account] = {}
        self._access: dict[str, Account] = {}
        self._app = Starlette(
            routes=[
                Route("/.well-known/openid-configuration", self._configuration),
                Route("/oauth2/jwks", self._jwks),
                Route("/oauth2/authorize", self._authorize),
                Route("/oauth2/token", self._token, methods=["POST"]),
                Route("/userinfo", self._userinfo),
                Route("/connect/logout", self._logout),
            ]
        )

    async def __call__(self, scope: Scope, receive: Receive, send: Send) -> None:
        if scope["type"] == "http":
            while self.hanging:
                await asyncio.sleep(0.01)
            if self.down:
                await Response(status_code=503)(scope, receive, send)
                return
        await self._app(scope, receive, send)

    def sign(self, kind: str, claims: dict[str, Any]) -> str:
        """Podpisuje dowolny token kluczem serwera."""
        return jwt.encode(claims, self._key, "RS256", {"typ": kind, "kid": "test"})

    async def _configuration(self, _: Request) -> Response:
        return JSONResponse(
            {
                "issuer": self.issuer,
                "authorization_endpoint": f"{self.issuer}/oauth2/authorize",
                "token_endpoint": f"{self.issuer}/oauth2/token",
                "jwks_uri": f"{self.issuer}/oauth2/jwks",
                "userinfo_endpoint": f"{self.issuer}/userinfo",
                "end_session_endpoint": f"{self.issuer}/connect/logout",
                "id_token_signing_alg_values_supported": ["RS256"],
            }
        )

    async def _jwks(self, _: Request) -> Response:
        key = json.loads(RSAAlgorithm.to_jwk(self._key.public_key()))
        return JSONResponse({"keys": [key | {"kid": "test", "alg": "RS256", "use": "sig"}]})

    async def _authorize(self, request: Request) -> Response:
        query = request.query_params
        if (query.get("client_id"), query.get("response_type"), query.get("code_challenge_method")) != (
            self.client_id,
            "code",
            "S256",
        ):
            return PlainTextResponse("invalid_request", 400)
        account = self.accounts.get(query.get("user", ""))
        if account is None:
            links = "".join(
                f'<p><a href="?{escape(urlencode({**query, "user": a.id}))}">{escape(a.name)}</a></p>'
                for a in self.accounts.values()
            )
            return HTMLResponse(f"""<!doctype html><html lang="pl"><meta charset="utf-8">
<title>Zastępcze logowanie</title><body style="font:18px sans-serif;max-width:28rem;margin:4rem auto">
<h1>Zastępcze logowanie</h1><p>Tylko do pracy lokalnej. Wybierz konto:</p>{links}""")
        code = secrets.token_urlsafe()
        self._codes[code] = Grant(account, query.get("nonce", ""), query["code_challenge"], query["redirect_uri"])
        back = urlencode({"code": code, "state": query.get("state", "")})
        return RedirectResponse(f"{query['redirect_uri']}?{back}", 302)

    async def _token(self, request: Request) -> Response:
        if not basic(request, self.client_id, self.client_secret):
            return JSONResponse({"error": "invalid_client"}, 401)
        data = await form(request)
        nonce = {}
        match data.get("grant_type"):
            case "authorization_code":
                grant = self._codes.pop(data.get("code", ""), None)
                digest = hashlib.sha256(data.get("code_verifier", "").encode()).digest()
                challenge = base64.urlsafe_b64encode(digest).rstrip(b"=").decode()
                if grant is None or (challenge, data.get("redirect_uri")) != (grant.challenge, grant.redirect):
                    return JSONResponse({"error": "invalid_grant"}, 400)
                account, nonce = grant.account, {"nonce": grant.nonce} if grant.nonce else {}
            case "refresh_token":
                known = self._refresh.pop(data.get("refresh_token", ""), None)
                if known is None or known.id in self.blocked:
                    return JSONResponse({"error": "invalid_grant"}, 400)
                account = known
                self.refreshes += 1
            case _:
                return JSONResponse({"error": "unsupported_grant_type"}, 400)
        now = int(time.time())
        claims = {"iss": self.issuer, "sub": account.id, "aud": self.client_id, "iat": now, "exp": now + ACCESS_TTL}
        roles = ["ROLE_USER", *(["ROLE_ADMIN"] if account.admin else [])]
        access = self.sign("at+jwt", claims | {"jti": secrets.token_urlsafe(), "roles": roles})
        refresh = secrets.token_urlsafe()
        self._access[access] = self._refresh[refresh] = account
        return JSONResponse(
            {
                "access_token": access,
                "refresh_token": refresh,
                "id_token": self.sign("JWT", claims | nonce),
                "token_type": "Bearer",
                "expires_in": ACCESS_TTL,
            }
        )

    async def _userinfo(self, request: Request) -> Response:
        account = self._access.get(request.headers.get("Authorization", "").removeprefix("Bearer "))
        if account is None:
            return Response(status_code=401)
        return JSONResponse(
            {
                "sub": account.id,
                "name": account.name,
                "preferred_username": account.name,
                "picture": account.picture,
            }
        )

    async def _logout(self, request: Request) -> Response:
        return RedirectResponse(request.query_params["post_logout_redirect_uri"], 302)
