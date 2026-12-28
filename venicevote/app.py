"""Aplikacja FastAPI."""

from collections.abc import AsyncIterator
from contextlib import asynccontextmanager

from fastapi import FastAPI, Request
from fastapi.exceptions import RequestValidationError
from starlette.exceptions import HTTPException
from starlette.responses import Response

from venicevote.accounts import routes as accounts
from venicevote.container import Services, Tuning
from venicevote.core.config import Config
from venicevote.core.errors import AppError, Internal, NotFound
from venicevote.discord import routes as discord
from venicevote.erasure import routes as erasure
from venicevote.live import routes as live
from venicevote.moderation import routes as moderation
from venicevote.polls import routes as polls
from venicevote.rooms import routes as rooms
from venicevote.templates import routes as templates
from venicevote.web import health
from venicevote.web.gate import Gate
from venicevote.web.responses import bad_request, error_response

PARTS = (health, accounts, polls, templates, live, rooms, discord, moderation, erasure)


def create_app(config: Config, tuning: Tuning | None = None) -> FastAPI:
    services = Services(config, tuning or Tuning())

    @asynccontextmanager
    async def lifespan(_: FastAPI) -> AsyncIterator[None]:
        async with services.running():
            yield

    # Kontrakt opisuje api/openapi.yaml, więc drugiego, generowanego, nie wystawiamy.
    app = FastAPI(lifespan=lifespan, openapi_url=None, redirect_slashes=False)
    app.state.services = services
    for part in PARTS:
        app.include_router(part.router)
    app.add_middleware(Gate, sessions=services.sessions, public_url=config.public_url)
    app.add_exception_handler(AppError, _app_error)
    app.add_exception_handler(RequestValidationError, _bad_request)
    app.add_exception_handler(HTTPException, _http_error)
    app.add_exception_handler(Exception, _unknown_error)
    return app


async def _app_error(_: Request, error: Exception) -> Response:
    assert isinstance(error, AppError)
    return error_response(error)


async def _bad_request(_: Request, __: Exception) -> Response:
    return error_response(bad_request())


async def _http_error(_: Request, error: Exception) -> Response:
    assert isinstance(error, HTTPException)
    if error.status_code == 404:
        return error_response(NotFound())
    if error.status_code == 405:
        return error_response(AppError(405, "method_not_allowed", "Nieobsługiwana metoda."))
    return error_response(bad_request())


async def _unknown_error(_: Request, __: Exception) -> Response:
    return error_response(Internal())  # sam błąd zapisuje w logu uvicorn
