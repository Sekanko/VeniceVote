"""Zastępczy serwer logowania i zastępczy Discord (pod /discord/) do pracy lokalnej: `python -m dev`.

Nie wdrażaj go: wpuszcza każdego bez hasła. Dlatego słucha tylko na 127.0.0.1.
"""

import uvicorn
from starlette.applications import Starlette
from starlette.routing import Mount

from .fake_auth import Account, FakeAuth
from .fake_discord import FakeDiscord

URL = "http://localhost:8090"
PLAYERS = 200  # dodatkowe osoby dla testu obciążenia


def player_id(n: int) -> str:
    return f"00000000-0000-4000-8000-{n:012}"


def main() -> None:
    names = ("Anna Contarini", "Bartek Dandolo", "Celina Łoredan", "Dawid Mocenigo")
    accounts = [Account(player_id(n), name) for n, name in enumerate(names, 1)]
    accounts.append(Account(player_id(5), "Marco Foscari", admin=True))  # rozpatruje zgłoszenia
    accounts += [Account(player_id(1000 + n), f"Gracz {n + 1:03}") for n in range(PLAYERS)]
    app = Starlette(
        routes=[
            Mount("/discord", FakeDiscord("venicevote", "discord-secret", "discord-bot")),
            Mount("/", FakeAuth(URL, "venicevote", "venicevote-secret", accounts)),
        ]
    )
    print(f"zastępcze logowanie: {URL}, zastępczy Discord: {URL}/discord/", flush=True)
    uvicorn.run(app, host="127.0.0.1", port=8090, log_level="warning")


if __name__ == "__main__":
    main()
