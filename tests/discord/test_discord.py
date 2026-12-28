import time
from typing import Any

import pytest

from dev.fake_discord import READ_ONLY
from tests.support.harness import App, Client, basic, dinner, eventually, path_of
from venicevote.discord.message import render
from venicevote.polls.models import Poll


def add_bot(client: Client, guild_id: str = "101") -> str:
    """Przechodzi dodawanie bota i zwraca adres, na który trafia użytkownik."""
    return client.redirect(client.redirect(client.redirect("/api/discord/connect") + f"&guild_id={guild_id}"))


def servers(client: Client) -> list[Any]:
    return client.must(200, "GET", "/api/discord").servers


def discord_poll(title: str, channel: str = "", auto: bool = True, message: str = "") -> dict[str, Any]:
    target = {"guildId": "101", "channelId": channel, "auto": auto, "message": message}
    return dinner(
        "anna",
        "bartek",
        title=title,
        options=basic("Pizza", "Sushi"),
        voteRule={"counts": [1], "all": False},
        **({"discord": target} if channel else {}),
    )


def spin(client: Client, poll: Any) -> None:
    client.vote(poll, 0)
    client.must(200, "POST", f"/api/polls/{poll.id}/spin")


def stop_wheel(app: App, poll: Any) -> None:
    app.db.execute("UPDATE spins SET start_at = start_at - 20000 WHERE poll_id = ?", (poll.id,))


def spun(client: Client, data: dict[str, Any]) -> Any:
    """Ankieta, w której koło już stanęło."""
    poll = client.create(data)
    spin(client, poll)
    stop_wheel(client.app, poll)
    return poll


def test_connecting_a_server(app: App) -> None:
    anna, bartek = app.login("anna"), app.login("bartek")
    assert add_bot(anna) == "/discord?added=101"
    (server,) = servers(anna)
    assert (server.name, server.channelId) == ("Rada Dziesięciu", None)
    # Bez głosowych, w kolejności Discorda.
    assert [channel.name for channel in server.channels] == ["ogólny", "wyniki", "tylko-do-odczytu"]

    anna.must(422, "POST", "/api/discord/101/test")  # jeszcze bez kanału
    anna.must(422, "PUT", "/api/discord/101", {"channelId": "211"})
    anna.must(204, "PUT", "/api/discord/101", {"channelId": "202"})
    assert servers(anna)[0].channelId == "202"
    anna.must(204, "POST", "/api/discord/101/test")
    assert [message.channel for message in app.discord.messages] == ["wyniki"]

    # Cudzy serwer nie istnieje: ani na liście, ani jako cel.
    assert servers(bartek) == []
    bartek.must(422, "PUT", "/api/discord/101", {"channelId": "202"})
    bartek.must(422, "POST", "/api/discord/101/test")
    bartek.must(404, "DELETE", "/api/discord/101")
    bartek.must(422, "POST", "/api/polls", discord_poll("Cudzy kanał", "202"))

    app.discord.joined.clear()  # ktoś wyrzucił bota
    app.services.connections._cache.clear()
    assert "Nie ma już tego kanału" in servers(anna)[0].problem
    anna.must(204, "DELETE", "/api/discord/101")
    assert servers(anna) == []


def test_refused_connections(app: App) -> None:
    anna, bartek = app.login("anna"), app.login("bartek")
    callback = bartek.redirect(bartek.redirect("/api/discord/connect") + "&guild_id=101")
    # Link Bartka otwarty przez Annę nie podłącza jej cudzego serwera.
    assert anna.redirect(callback) == "/discord?error=expired"
    path = path_of(callback)
    start, rest = path.split("code=")
    assert bartek.redirect(f"{start}code=x{rest}") == "/discord?error=failed"
    assert bartek.redirect(f"{start}error=access_denied&x={rest}") == "/discord?error=access_denied"
    assert bartek.redirect("/api/discord/callback?state=zmyslony") == "/discord?error=expired"
    assert servers(anna) == servers(bartek) == []
    app.browser().must(401, "GET", "/api/discord/connect")


def test_result_is_sent_when_the_wheel_stops(app: App) -> None:
    anna, bartek = app.login("anna"), app.login("bartek")
    add_bot(anna)
    poll = anna.create(discord_poll("Co jemy?", "202"))
    assert poll.discord.channelName == "wyniki" and poll.resultOnDiscord
    seen = bartek.poll(poll.id)
    assert seen.discord is None and seen.resultOnDiscord  # reszta wie tylko, że wynik trafi na Discorda
    spin(anna, poll)
    time.sleep(0.2)
    assert app.discord.messages == []
    anna.must(409, "POST", f"/api/polls/{poll.id}/discord", {"guildId": "101", "channelId": "202", "message": ""})

    app.discord.failures = [429]  # prośba o chwilę przerwy to nie porażka
    stop_wheel(app, poll)
    eventually("wysłanie", lambda: anna.poll(poll.id).discord.sentAt)
    time.sleep(0.2)
    want = "🎡 **Co jemy?**\nWygrywa: **Pizza** (100%)\nFrekwencja: 50% (1 z 2 uprawnionych)"
    assert [(m.channel, m.content) for m in app.discord.messages] == [("wyniki", want)]


def test_failed_announcements(app: App) -> None:
    anna, bartek = app.login("anna"), app.login("bartek")
    add_bot(anna)

    def problem(poll: Any) -> str:
        return anna.poll(poll.id).discord.problem or ""

    silent = spun(anna, discord_poll("Bez uprawnień", READ_ONLY))
    eventually("opis braku uprawnień", lambda: "uprawnienia" in problem(silent))

    # Właścicielka naprawia to z pokoju: inny kanał i własna treść.
    path = f"/api/polls/{silent.id}/discord"
    send = {"guildId": "101", "channelId": "201", "message": "Mamy to: {wynik}!"}
    bartek.must(403, "POST", path, send)
    sent = anna.must(200, "POST", path, send).discord
    assert sent.sentAt and sent.problem is None and sent.channelName == "ogólny"
    assert [m.content for m in app.discord.messages] == ["Mamy to: Pizza!"]

    # Nieudana powtórka nie udaje wysłanej i nie zaciera poprzedniej.
    anna.must(409, "POST", path, send | {"channelId": READ_ONLY})
    assert anna.poll(silent.id).discord == sent

    # Awaria Discorda: próba zostanie ponowiona.
    app.discord.failures = [500]
    later = spun(anna, discord_poll("Awaria", "202"))
    eventually("zapis awarii", lambda: "nie odpowiada" in problem(later))
    app.db.execute("UPDATE poll_announcements SET next_try_at = 0")
    eventually("ponowienie", lambda: anna.poll(later.id).discord.sentAt)

    # Odłączony serwer nie dostanie już nic.
    waiting = anna.create(discord_poll("Odłączony", "202"))
    anna.must(204, "DELETE", "/api/discord/101")
    spin(anna, waiting)
    stop_wheel(app, waiting)
    eventually("opis odłączenia", lambda: "nie jest podłączony" in problem(waiting))
    assert len(app.discord.messages) == 2


def test_settings(app: App) -> None:
    anna = app.login("anna")
    app.login("bartek")
    add_bot(anna)
    poll = anna.create(discord_poll("Ręcznie", "202", auto=False, message="Wygrało {wynik}"))
    anna.must(422, "POST", "/api/polls", discord_poll("Za długo", "202", message="ż" * 1001))
    anna.must(422, "POST", "/api/polls", discord_poll("Zły kanał", "../../x"))

    path = f"/api/polls/{poll.id}"
    changed = anna.must(200, "PUT", path, discord_poll("Ręcznie", "201", auto=False)).discord
    assert (changed.channelName, changed.message, changed.auto) == ("ogólny", "", False)
    off = anna.must(200, "PUT", path, discord_poll("Bez Discorda"))
    assert off.discord is None and not off.resultOnDiscord

    config = discord_poll("", "202", message="{koło}")
    template = anna.call("POST", "/api/templates", {"name": "Obiad", "config": config}).json()
    assert template["config"]["discord"] == config["discord"]

    manual = spun(anna, discord_poll("Ręczna", "202", auto=False))
    time.sleep(0.25)
    assert app.discord.messages == [] and anna.poll(manual.id).discord.problem is None


def finished(extra: int = 0) -> Poll:
    person = {"user": {"id": "x", "name": "X"}, "hasVoted": True}
    parts = [("b", "Sushi", 0.125), ("a", "{link}", 0.5), ("c", "@everyone", 0.375)] + [("x", "Inna", 0.01)] * extra
    return Poll.model_validate(
        {
            "id": "p",
            "title": "Co *jemy*?",
            "status": "finished",
            "owner": person["user"],
            "createdAt": 0,
            "options": [],
            "voteRule": {"counts": [1], "all": False},
            "participants": [person, person, person | {"hasVoted": False}],
            "observers": [],
            "eligibleCount": 3,
            "public": False,
            "entriesOpen": True,
            "spin": {
                "winnerOptionId": "a",
                "targetAngle": 1.0,
                "startAt": 0,
                "durationMs": 1,
                "slices": [{"optionId": i, "label": label, "kind": "basic", "weight": w} for i, label, w in parts],
            },
        }
    )


READY = "🎡 **Co \\*jemy\\*?**\nWygrywa: **{link}** (50%)\nFrekwencja: 66,7% (2 z 3 uprawnionych)"


@pytest.mark.parametrize(
    ("message", "want"),
    [
        ("", READY),
        ("  \n", READY),
        ("**{koło}**", "**{link} 50%, \\@everyone 37,5%, Sushi 12,5%**"),
        ("{wynik}: {link} {inne}", "{link}: https://vv/p {inne}"),
    ],
)
def test_render(message: str, want: str) -> None:
    assert render(message, finished(), "https://vv/p") == want


def test_render_shortens_a_long_wheel() -> None:
    assert render("{koło}", finished(extra=20), "").endswith(", i jeszcze 13")
