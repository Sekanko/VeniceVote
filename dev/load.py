"""Gra naraz w wielu pokojach i mierzy, jak równo dociera start koła: `python -m dev.load`.

Wymaga uruchomionego backendu i `make auth`. Pamięć procesu odczytaj w tym czasie z ps albo docker stats.
"""

import argparse
import asyncio
import json
import time
from collections.abc import Callable
from dataclasses import dataclass
from statistics import median
from typing import Any
from urllib.parse import urlsplit

import httpx
from websockets.asyncio.client import ClientConnection, connect

from .__main__ import player_id


@dataclass
class Player:
    http: httpx.AsyncClient
    id: str
    ws: ClientConnection | None = None

    async def post(self, path: str, data: Any) -> Any:
        response = await self.http.post(path, json=data)
        response.raise_for_status()
        return response.json()

    async def send(self, **message: Any) -> None:
        assert self.ws
        await self.ws.send(json.dumps(message))

    async def wait(self, match: Callable[[Any], Any]) -> Any:
        assert self.ws
        while True:
            message = json.loads(await self.ws.recv())
            if match(message):
                return message


async def login(base: str, user_id: str, gate: asyncio.Semaphore) -> Player:
    """Przechodzi przez zastępcze logowanie, które przy parametrze user nie pyta o wybór osoby."""
    async with gate:
        http = httpx.AsyncClient(base_url=base, timeout=30, headers={"Origin": base})
        authorize = (await http.get("/api/auth/login")).headers["Location"]
        callback = (await http.get(f"{authorize}&user={user_id}")).headers["Location"]
        await http.get(callback)
        return Player(http, (await http.get("/api/me")).raise_for_status().json()["id"])


async def play(base: str, players: list[Player], hold: float) -> list[float]:
    """Rozgrywa jedną ankietę. Zwraca czas od ostatniej gotowości do odebrania startu przez każdą osobę."""
    poll = await players[0].post(
        "/api/polls",
        {
            "title": "Test obciążenia",
            "participants": [{"userId": player.id} for player in players],
            "voteRule": {"counts": [1], "all": False},
            "options": [{"label": "Tak", "kind": "basic"}, {"label": "Nie", "kind": "basic"}],
        },
    )
    for i, player in enumerate(players):
        await player.post(f"/api/polls/{poll['id']}/vote", {"optionIds": [poll["options"][i % 2]["id"]]})
        cookie = "; ".join(f"{name}={value}" for name, value in player.http.cookies.items())
        url = f"ws{base.removeprefix('http')}/api/polls/{poll['id']}/room"
        player.ws = await connect(url, additional_headers={"Cookie": cookie, "Origin": base}, proxy=None)
        await player.wait(lambda message: message["type"] == "snapshot")
    first, *others = players
    for player in players:
        await player.send(type="chat", body="Cześć!")
    for player in others:
        await player.send(type="ready", ready=True)

    started = time.perf_counter()

    async def receive(player: Player) -> tuple[float, str]:
        message = await player.wait(lambda message: message.get("poll", {}).get("spin"))
        return time.perf_counter() - started, message["poll"]["spin"]["winnerOptionId"]

    receiving = [asyncio.create_task(receive(player)) for player in players]
    await first.send(type="ready", ready=True)
    results = await asyncio.gather(*receiving)
    if len({winner for _, winner in results}) != 1:
        raise RuntimeError(f"pokój {poll['id']}: różni zwycięzcy")
    await asyncio.sleep(hold)
    for player in players:
        if player.ws:
            await player.ws.close()
    return [delay for delay, _ in results]


async def main() -> None:
    options = argparse.ArgumentParser()
    options.add_argument("--url", default="http://localhost:4200", help="PUBLIC_URL sprawdzanego backendu")
    options.add_argument("--rooms", type=int, default=20, help="liczba pokoi")
    options.add_argument("--size", type=int, default=10, help="liczba osób w pokoju")
    options.add_argument("--hold", type=float, default=10, help="ile sekund trzymać połączenia po starcie kół")
    args = options.parse_args()
    if not urlsplit(args.url).netloc:
        options.error("--url musi być pełnym adresem")

    gate = asyncio.Semaphore(10)
    ids = [player_id(1000 + n) for n in range(args.rooms * args.size)]
    players = await asyncio.gather(*(login(args.url, user_id, gate) for user_id in ids))
    print(f"zalogowano {len(players)} osób", flush=True)
    rooms = [players[start : start + args.size] for start in range(0, len(players), args.size)]
    delays = await asyncio.gather(*(play(args.url, room, args.hold) for room in rooms))
    every = [delay for room in delays for delay in room]
    spread = max(max(room) - min(room) for room in delays)
    print(
        f"start koła dotarł do {len(every)} graczy: mediana {median(every) * 1000:.1f} ms, "
        f"najwolniej {max(every) * 1000:.1f} ms; największy rozrzut w pokoju {spread * 1000:.1f} ms"
    )
    await asyncio.gather(*(player.http.aclose() for player in players))


if __name__ == "__main__":
    asyncio.run(main())
