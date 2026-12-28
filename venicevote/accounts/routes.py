"""Logowanie, wylogowanie, własny profil i szukanie osób."""

import logging
from typing import Annotated
from urllib.parse import urlencode

from fastapi import APIRouter, Depends, Request
from fastapi.responses import RedirectResponse, Response

from venicevote.accounts.access import CurrentSession, Me
from venicevote.accounts.login import LOGIN_TTL, Login, safe_return_to
from venicevote.accounts.models import LogoutResult, User
from venicevote.accounts.oidc import Refused
from venicevote.accounts.sessions import OUTAGE, SESSION_TTL, Sessions
from venicevote.accounts.users import UserSearch
from venicevote.core.clock import now_ms
from venicevote.web.routing import Route, provided

log = logging.getLogger(__name__)

router = APIRouter(prefix="/api", route_class=Route)

type LoginSvc = Annotated[Login, Depends(provided(Login))]
type SessionsSvc = Annotated[Sessions, Depends(provided(Sessions))]
type UserSearchSvc = Annotated[UserSearch, Depends(provided(UserSearch))]


@router.get("/me")
async def me(session: CurrentSession) -> User:
    return session.user.model_copy(update={"admin": session.admin or None})


@router.get("/users")
async def users(q: str, search: UserSearchSvc, me: Me) -> list[User]:
    return search.find(me.id, q)


@router.get("/auth/login")
async def login(logins: LoginSvc, sessions: SessionsSvc, returnTo: str = "") -> Response:
    return_to = safe_return_to(returnTo)
    try:
        target, attempt = await logins.start(return_to)
    except OUTAGE as error:
        log.error("logowanie niedostępne: %r", error)
        return _failed("unavailable", return_to)
    response = RedirectResponse(target, 302)
    _set_cookie(response, sessions, "vv_login", attempt, LOGIN_TTL)
    return response


@router.get("/auth/callback")
async def callback(
    request: Request, logins: LoginSvc, sessions: SessionsSvc, state: str = "", code: str = "", error: str = ""
) -> Response:
    attempt = logins.read(request.cookies.get(sessions.cookie_name("vv_login"), ""))
    return_to = attempt.return_to if attempt else "/"
    if not attempt or attempt.expires_at < now_ms() or state != attempt.state:
        response = _failed("expired", return_to)
    elif error:
        if error != "access_denied":
            log.warning("SekankoAuth odmówił logowania: %s", error)
        response = _failed(error if error == "access_denied" else "failed", return_to)
    else:
        try:
            token = await logins.finish(attempt, code)
        except (*OUTAGE, Refused) as problem:
            log.error("logowanie nieudane: %r", problem)
            response = _failed("failed", return_to)
        else:
            response = RedirectResponse(return_to, 302)
            _set_cookie(response, sessions, "vv_session", token, SESSION_TTL)
    _set_cookie(response, sessions, "vv_login", "", 0)
    return response


@router.post("/auth/logout")
async def logout(request: Request, response: Response, sessions: SessionsSvc) -> LogoutResult:
    token = sessions.token_of(request)
    target = await sessions.logout(token) if token else "/"
    _set_cookie(response, sessions, "vv_session", "", 0)
    return LogoutResult(logout_url=target)


def _failed(reason: str, return_to: str) -> Response:
    """Zachowuje adres powrotu, żeby druga próba zaprowadziła tam, gdzie miała pierwsza."""
    query = {"error": reason} | ({"returnTo": return_to} if return_to != "/" else {})
    return RedirectResponse(f"/login?{urlencode(query)}", 302)


def _set_cookie(response: Response, sessions: Sessions, name: str, value: str, ttl: int) -> None:
    """ttl 0 usuwa ciasteczko."""
    response.set_cookie(
        sessions.cookie_name(name), value, max_age=ttl, httponly=True, secure=sessions.secure, samesite="lax"
    )
