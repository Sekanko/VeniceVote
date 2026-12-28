import time
from concurrent.futures import ThreadPoolExecutor
from urllib.parse import parse_qs, quote, urlsplit

import httpx
import pytest
from cryptography.hazmat.primitives.asymmetric import rsa

from dev.fake_auth import FakeAuth
from tests.support.harness import App
from venicevote.accounts.login import safe_return_to


def state_of(authorize: str) -> str:
    return quote(parse_qs(urlsplit(authorize).query)["state"][0])


def test_login_returns_to_the_original_page(app: App) -> None:
    client = app.browser()
    assert client.login_via("/polls/1?x=2", "anna") == "/polls/1?x=2"
    me = client.must(200, "GET", "/api/me")
    assert (me.id, me.name, me.admin) == ("anna", "Anna", None)
    assert me.avatarUrl == "https://cdn.discordapp.com/avatars/1/a.png"
    assert app.login("doge").must(200, "GET", "/api/me").admin


EVIL = [
    "https://zly.example",
    "//zly.example",
    r"/\zly.example",
    "/\t/zly.example",
    "/\n/zly.example",
    "//[zly",
    "/api/auth/login",
    "/%61pi/auth/login",
    "zly",
    "javascript:alert(1)",
    "",
]


@pytest.mark.parametrize("evil", EVIL)
def test_return_address_stays_in_the_app(evil: str) -> None:
    assert safe_return_to(evil) == "/"


def test_login_never_leaves_the_app(app: App) -> None:
    for evil in ("https://zly.example", "/\t/zly.example"):
        assert app.browser().login_via(evil, "anna") == "/"


def test_callback_needs_the_same_browser(app: App) -> None:
    victim, attacker = app.browser(), app.browser()
    callback = attacker.redirect(attacker.redirect("/api/auth/login") + "&user=bartek")
    assert victim.redirect(callback) == "/login?error=expired"
    victim.must(401, "GET", "/api/me")


def test_denied_login_keeps_the_original_page(app: App) -> None:
    client = app.browser()
    for query, expected in {
        "": "/login?error=access_denied",
        "?returnTo=%2Finvite%2Fabc": "/login?error=access_denied&returnTo=%2Finvite%2Fabc",
    }.items():
        state = state_of(client.redirect(f"/api/auth/login{query}"))
        assert client.redirect(f"/api/auth/callback?error=access_denied&state={state}") == expected


def test_login_during_an_outage(app: App) -> None:
    app.auth.down = True
    assert app.browser().redirect("/api/auth/login?returnTo=%2Fx") == "/login?error=unavailable&returnTo=%2Fx"


def bearer(app: App, token: str) -> int:
    return httpx.get(f"{app.url}/api/me", headers={"Authorization": f"Bearer {token}"}).status_code


def test_session_token_is_stored_hashed_and_works_as_bearer(app: App) -> None:
    token = app.login("anna").cookie("vv_session")
    query = "SELECT count(*) FROM sessions WHERE token_hash = ? OR instr(refresh_token, ?) > 0"
    assert app.value(query, token, token) == 0
    assert bearer(app, token) == 200


def test_parallel_requests_refresh_once(app: App) -> None:
    client = app.login("anna")
    app.expire_checks()
    with ThreadPoolExecutor(30) as pool:
        assert set(pool.map(lambda _: client.status("GET", "/api/me"), range(30))) == {200}
    assert app.auth.refreshes == 1
    app.expire_checks()  # zapisany nowy token musi działać następnym razem
    client.must(200, "GET", "/api/me")


def test_blocked_account_is_logged_out(app: App) -> None:
    client = app.login("anna")
    assert app.value("SELECT checked_until FROM sessions") <= (time.time() + 15 * 60) * 1000
    app.auth.blocked.add("anna")
    app.expire_checks()
    client.must(401, "GET", "/api/me")


def test_auth_outage_does_not_log_out(app: App) -> None:
    client = app.login("anna")
    for down in (True, False):
        app.auth.down = down
        app.expire_checks()
        client.must(200, "GET", "/api/me")


def test_logout(app: App) -> None:
    client = app.login("anna")
    token = client.cookie("vv_session")
    assert "/connect/logout?id_token_hint=ey" in client.must(200, "POST", "/api/auth/logout").logoutUrl
    assert not client.cookie("vv_session")
    assert bearer(app, token) == 401


@pytest.mark.parametrize(
    "headers",
    [{"Origin": "https://zly.example"}, {"Sec-Fetch-Site": "same-site"}, {"Sec-Fetch-Site": "cross-site"}],
)
def test_mutations_from_other_origins_are_refused(app: App, headers: dict[str, str]) -> None:
    client = app.login("anna")
    assert client.http.post("/api/auth/logout", headers=headers).status_code == 403
    client.must(200, "GET", "/api/me")
    assert client.http.post("/api/auth/logout", headers={"Origin": app.url}).status_code == 200


def test_forged_deletion_events_are_refused(app: App) -> None:
    client = app.login("anna")
    stranger = FakeAuth("x", "x", "x", [], lambda: rsa.generate_private_key(65537, 2048))
    now = int(time.time())
    changes = {
        "z nonce": {"nonce": "n"},
        "bez events": {"events": None},
        "inne zdarzenie": {"events": {"x": 1}},
        "inna aplikacja": {"aud": "hoi4dle"},
        "inny wystawca": {"iss": "https://zly.example"},
        "stare": {"iat": now - 3600},
        "bez iat": {"iat": None},
        "bez jti": {"jti": None},
    }
    tokens = {
        name: app.auth.sign("secevent+jwt", {k: v for k, v in (app.deletion("anna") | change).items() if v is not None})
        for name, change in changes.items()
    } | {
        "typ zwykłego JWT": app.auth.sign("JWT", app.deletion("anna")),
        "cudzy klucz": stranger.sign("secevent+jwt", app.deletion("anna")),
        "śmieci": "abc",
    }
    assert {name: app.notify(token) for name, token in tokens.items()} == dict.fromkeys(tokens, 400)
    client.must(200, "GET", "/api/me")


def test_account_deletion_ends_sessions(app: App) -> None:
    client = app.login("anna")
    for _ in range(2):  # powtórka też dostaje 202
        app.delete_account("anna")
    client.must(401, "GET", "/api/me")
