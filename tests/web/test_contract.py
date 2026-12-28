"""Każda trasa ma opis w kontrakcie i odwrotnie. Treść odpowiedzi sprawdza każdy test, przez harness.Client."""

from collections.abc import Iterator

import httpx

from tests.support.contract import routes
from tests.support.harness import App
from venicevote.app import PARTS


def served() -> Iterator[tuple[str, str]]:
    for part in PARTS:
        for route in part.router.routes:
            for method in getattr(route, "methods", None) or ["GET"]:  # WebSocket zaczyna się od GET
                yield method, route.path  # type: ignore[attr-defined]


def test_routes_match_the_contract() -> None:
    def shape(found: set[tuple[str, str]]) -> set[tuple[str, str]]:
        return {(m, "/".join("*" if part.startswith("{") else part for part in p.split("/"))) for m, p in found}

    assert shape(set(served())) == shape(routes())


def test_every_answer_has_the_shared_headers(app: App) -> None:
    for path in ("/api/health", "/api/me", "/api/nie-ma"):
        headers = httpx.get(app.url + path).headers
        assert (headers["Cache-Control"], headers["X-Content-Type-Options"]) == ("no-store", "nosniff")
        assert "server" not in headers
