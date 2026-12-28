"""Cały backend na prawdziwym porcie, z bazą w pliku i zastępczymi: SekankoAuth, Discordem i serwerem poczty."""

import asyncio
import contextlib
import email.policy
import json
import queue
import socket
import socketserver
import sqlite3
import threading
import time
from collections.abc import Callable
from dataclasses import dataclass
from email.message import EmailMessage
from email.parser import BytesParser
from pathlib import Path
from types import SimpleNamespace
from typing import Any
from urllib.parse import quote, urlsplit

import httpx
import uvicorn
from websockets.exceptions import ConnectionClosed
from websockets.sync.client import ClientConnection, connect

from dev.fake_auth import Account, FakeAuth
from dev.fake_discord import FakeDiscord
from tests.support.contract import check_message, check_response
from venicevote.app import create_app
from venicevote.container import Tuning
from venicevote.core.config import Config, Discord, Mail
from venicevote.rooms.service import Timing
from venicevote.web.server import server

RETURN_GRACE, ARRIVAL_GRACE, SHORT = 0.4, 2.0, 0.15
TUNING = Tuning(Timing(RETURN_GRACE, ARRIVAL_GRACE), recheck_every=0.1, announce_every=0.05, announce_pause=0)
PATIENCE = 5

ACCOUNTS = [
    Account("anna", "Anna", "https://cdn.discordapp.com/avatars/1/a.png"),
    Account("bartek", "Bartek", "https://zly.example/x.png"),
    Account("celina", "Żaneta"),
    Account("dawid", "Dawid"),
    Account("ewa", "Ewa"),
    Account("doge", "Marco", admin=True),
]


class Obj(SimpleNamespace):
    """Obiekt z JSON. Brakujące pole to None, tak jak w odpowiedzi, która pomija puste."""

    def __getattr__(self, _: str) -> Any:
        return None


def parse(raw: str | bytes) -> Any:
    return json.loads(raw, object_hook=lambda fields: Obj(**fields))


@dataclass(frozen=True)
class Letter:
    to: str
    subject: str
    body: str


class Mailbox(socketserver.ThreadingTCPServer):
    """Najprostszy serwer SMTP: przyjmuje wszystko."""

    daemon_threads = True

    def __init__(self) -> None:
        self.letters: queue.Queue[Letter] = queue.Queue()
        super().__init__(("127.0.0.1", 0), Postman)
        threading.Thread(target=self.serve_forever, args=(0.05,), daemon=True).start()

    def next(self) -> Letter:
        return self.letters.get(timeout=PATIENCE)


class Postman(socketserver.StreamRequestHandler):
    server: Mailbox

    def handle(self) -> None:
        self.wfile.write(b"220 test\r\n")
        for line in self.rfile:
            if line.upper().startswith(b"QUIT"):
                self.wfile.write(b"221 pa\r\n")
                return
            if line.upper().startswith(b"DATA"):
                self.wfile.write(b"354 dalej\r\n")
                raw = b"".join(iter(self.rfile.readline, b".\r\n"))
                parsed = BytesParser(EmailMessage, policy=email.policy.default).parsebytes(raw)
                self.server.letters.put(Letter(parsed["To"], parsed["Subject"], parsed.get_content()))
            self.wfile.write(b"250 ok\r\n")


class App:
    def __init__(self, folder: Path) -> None:
        sockets = [socket.create_server(("127.0.0.1", 0)) for _ in range(3)]
        self.url, issuer, discord = (f"http://127.0.0.1:{s.getsockname()[1]}" for s in sockets)
        self.auth = FakeAuth(issuer, "venicevote", "tajne", ACCOUNTS)
        self.discord = FakeDiscord("bot", "sekret", "token")
        self.mails = Mailbox()
        config = Config(
            public_url=self.url,
            issuer=issuer,
            client_id="venicevote",
            client_secret="tajne",
            secret_key=bytes([7]) * 32,
            db_path=str(folder / "test.db"),
            discord=Discord(discord, "bot", "sekret", "token"),
            mail=Mail("127.0.0.1", self.mails.server_address[1], contact="kontakt@example.pl"),
        )
        self._closers: list[Callable[[], object]] = [self.mails.server_close, self.mails.shutdown]
        started, self._stop = threading.Event(), threading.Event()
        self.problem: BaseException | None = None

        async def serve() -> None:
            self._loop = asyncio.get_running_loop()
            self.backend = create_app(config, TUNING)
            self.services = self.backend.state.services
            quiet = {"log_config": None, "access_log": False}
            servers = [
                server(self.backend, "", 0),
                uvicorn.Server(uvicorn.Config(self.auth, **quiet)),
                uvicorn.Server(uvicorn.Config(self.discord, **quiet)),
            ]
            tasks = [asyncio.create_task(s.serve([sock])) for s, sock in zip(servers, sockets, strict=True)]
            while not all(s.started for s in servers):
                await asyncio.sleep(0.005)
            started.set()
            while not self._stop.is_set():
                await asyncio.sleep(0.02)
            self.auth.hanging = False
            for one, task in zip(servers, tasks, strict=True):
                one.should_exit = True
                await task

        def run() -> None:
            try:
                asyncio.run(serve())
            except BaseException as error:
                self.problem = error
                started.set()

        self._thread = threading.Thread(target=run)
        self._thread.start()
        started.wait()
        if self.problem:
            raise self.problem
        self.db = sqlite3.connect(folder / "test.db", isolation_level=None, timeout=PATIENCE)

    def close(self) -> None:
        self.db.close()
        while self._closers:
            self._closers.pop()()
        self._stop.set()
        self._thread.join()
        if self.problem:
            raise self.problem

    def run(self, action: Callable[[], object]) -> None:
        """Wykonuje coś w wątku serwera, bo tylko on może używać swojej bazy."""

        async def inside() -> None:
            action()

        asyncio.run_coroutine_threadsafe(inside(), self._loop).result(PATIENCE)

    def on_exit(self, close: Callable[[], object]) -> None:
        self._closers.append(close)

    def value(self, sql: str, *params: Any) -> Any:
        return self.db.execute(sql, params).fetchone()[0]

    def browser(self) -> "Client":
        return Client(self, "")

    def login(self, user_id: str) -> "Client":
        client = Client(self, user_id)
        assert client.login_via("/", user_id) == "/"
        return client

    def expire_checks(self) -> None:
        self.db.execute("UPDATE sessions SET checked_until = 0")

    def deletion(self, user_id: str, jti: str = "j") -> dict[str, Any]:
        return {
            "iss": self.auth.issuer,
            "aud": "venicevote",
            "sub": user_id,
            "jti": jti,
            "iat": int(time.time()),
            "events": {"https://schemas.sekankodev.pl/secevent/account-deleted": {}},
        }

    def notify(self, token: str) -> int:
        headers = {"Content-Type": "application/secevent+jwt"}
        return httpx.post(f"{self.url}/api/auth/account-deleted", content=token, headers=headers).status_code

    def delete_account(self, user_id: str, jti: str = "j") -> None:
        assert self.notify(self.auth.sign("secevent+jwt", self.deletion(user_id, jti))) == 202

    def ballot(self, assigned: list[str], *voters: "Client") -> Any:
        """Tworzy ankietę pierwszej osoby i oddaje głosy: każda na kolejną opcję."""
        poll = voters[0].create(dinner(*assigned))
        for i, voter in enumerate(voters):
            assert voter.vote(poll, i) == 200
        return poll


class Client:
    """Jedna przeglądarka: ma własne ciasteczka i nie podąża sama za przekierowaniami."""

    def __init__(self, app: App, user_id: str) -> None:
        self.app, self.id = app, user_id
        self.http = httpx.Client(base_url=app.url, timeout=15)
        app.on_exit(self.http.close)

    def login_via(self, return_to: str, user_id: str) -> str:
        """Przechodzi logowanie i zwraca adres, na który trafia użytkownik."""
        authorize = self.redirect(f"/api/auth/login?returnTo={quote(return_to, safe='')}")
        return self.redirect(self.redirect(f"{authorize}&user={user_id}"))

    def redirect(self, url: str) -> str:
        response = self.http.get(url)
        assert response.status_code == 302, response.text
        return response.headers["Location"]

    def cookie(self, name: str) -> str:
        return self.http.cookies.get(name, "")

    def call(self, method: str, path: str, data: Any = None) -> httpx.Response:
        response = self.http.request(method, path, json=data)
        body = response.json() if response.content else None
        check_response(method, path, response.status_code, body)
        return response

    def status(self, method: str, path: str, data: Any = None) -> int:
        return self.call(method, path, data).status_code

    def must(self, want: int, method: str, path: str, data: Any = None) -> Any:
        response = self.call(method, path, data)
        assert response.status_code == want, f"{method} {path}: {response.status_code} {response.text}"
        return parse(response.text) if response.content else None

    # Ankiety

    def create(self, data: dict[str, Any]) -> Any:
        return self.must(201, "POST", "/api/polls", data)

    def vote(self, poll: Any, *picks: int) -> int:
        ids = [poll.options[i].id for i in picks]
        return self.status("POST", f"/api/polls/{poll.id}/vote", {"optionIds": ids})

    def poll(self, poll_id: str) -> Any:
        return self.must(200, "GET", f"/api/polls/{poll_id}")

    def list(self, scope: str) -> list[Any]:
        return self.must(200, "GET", f"/api/polls?active=true&scope={scope}").items

    # Połączenia na żywo

    def dial(self, path: str, **headers: str) -> ClientConnection:
        cookies = "; ".join(f"{name}={value}" for name, value in self.http.cookies.items())
        extra = headers | ({"Cookie": cookies} if cookies else {})
        ws = connect(self.app.url.replace("http", "ws", 1) + path, additional_headers=extra, proxy=None, legacy=True)
        self.app.on_exit(lambda: drop(ws))
        return ws

    def join(self, poll_id: str) -> "Room":
        return Room(self.dial(f"/api/polls/{poll_id}/room"))


def drop(ws: ClientConnection) -> None:
    """Zrywa połączenie bez pożegnania, jak zamknięta karta."""
    with contextlib.suppress(OSError):
        ws.socket.shutdown(socket.SHUT_RDWR)


class Room:
    def __init__(self, ws: ClientConnection) -> None:
        self.ws = ws
        self.problem: Exception | None = None
        self.first: Any = None
        try:
            self.first = self._receive(PATIENCE)  # serwer przydziela miejsce dopiero po otwarciu połączenia
        except ConnectionClosed as closed:
            self.problem = closed

    def _receive(self, timeout: float) -> Any:
        raw = self.ws.recv(timeout)
        check_message(json.loads(raw))
        return parse(raw)

    def leave(self) -> None:
        drop(self.ws)

    def send(self, **message: Any) -> None:
        self.ws.send(json.dumps(message))

    def ready(self, ready: bool = True) -> None:
        self.send(type="ready", ready=ready)

    def next(self, match: Callable[[Any], Any]) -> Any:
        deadline = time.monotonic() + PATIENCE
        while True:
            message = self._receive(max(deadline - time.monotonic(), 0))
            if match(message):
                return message

    def next_of(self, kind: str) -> Any:
        return self.next(lambda message: message.type == kind)

    def spin(self) -> Any:
        return self.next(_has_spin).poll.spin

    def no_spin(self, seconds: float) -> None:
        deadline = time.monotonic() + seconds
        while (left := deadline - time.monotonic()) > 0:
            try:
                message = self._receive(left)
            except TimeoutError:
                return
            assert not _has_spin(message), "koło ruszyło za wcześnie"

    def close_code(self) -> int:
        try:
            while not self.problem:
                self._receive(PATIENCE)
        except ConnectionClosed as closed:
            self.problem = closed
        assert isinstance(self.problem, ConnectionClosed)
        assert self.problem.rcvd, "zerwane bez kodu"
        return self.problem.rcvd.code


def _has_spin(message: Any) -> bool:
    return bool(message.poll and message.poll.spin)


def eventually(what: str, ok: Callable[[], Any]) -> None:
    deadline = time.monotonic() + PATIENCE
    while not ok():
        assert time.monotonic() < deadline, f"nie doczekano się: {what}"
        time.sleep(0.02)


# Dane wejściowe


def basic(*labels: str) -> list[dict[str, Any]]:
    return [{"label": label, "kind": "basic"} for label in labels]


def special(label: str, percent: int) -> dict[str, Any]:
    return {"label": label, "kind": "special", "percent": percent}


def people(*ids: str) -> list[dict[str, Any]]:
    return [{"userId": user_id} for user_id in ids]


def dinner(*ids: str, **changes: Any) -> dict[str, Any]:
    return {
        "title": "Co jemy?",
        "options": basic("Pizza", "Sushi", "Burger", "Kebab", "Zupa"),
        "voteRule": {"counts": [1, 3], "all": True},
        "participants": people(*ids),
        "public": False,
    } | changes


def path_of(url: str) -> str:
    parts = urlsplit(url)
    return f"{parts.path}?{parts.query}"
