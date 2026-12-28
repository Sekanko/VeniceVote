from typing import Any

import pytest

from tests.support.harness import App, basic, dinner, people, special

BAD: dict[str, dict[str, Any]] = {
    "pusty tytuł": {"title": "  "},
    "jedna opcja": {"options": [*basic("Pizza"), special("Los", 5)]},
    "powtórzona opcja": {"options": basic("Pizza", " pizza ", "Sushi", "Zupa")},
    "specjalne ponad 99%": {"options": [*basic("A", "B", "C"), special("D", 50), special("E", 50)]},
    "specjalna bez %": {"options": [*basic("A", "B", "C"), {"label": "D", "kind": "special"}]},
    "nieznany rodzaj": {"options": [*basic("A", "B", "C"), {"label": "D", "kind": "x"}]},
    "brak zasady": {"voteRule": {"counts": [], "all": False}},
    "więcej głosów niż opcji": {"voteRule": {"counts": [6], "all": False}},
    "osoba dwa razy": {"participants": people("anna", "anna")},
    "nieznana osoba": {"participants": people("nikt")},
    "za długa nazwa": {"options": basic("ż" * 81, "B", "C")},
}


def test_invalid_polls_are_refused(app: App) -> None:
    client = app.login("anna")
    for name, change in BAD.items():
        assert client.status("POST", "/api/polls", dinner("anna", **change)) == 422, name
    client.create(dinner("anna", options=[*basic("ż" * 80, "B", "C"), special("D", 49), special("E", 50)]))


def test_malformed_requests_are_refused(app: App) -> None:
    client = app.login("anna")
    client.must(400, "POST", "/api/polls", dinner("anna") | {"title": 5})
    client.must(400, "POST", "/api/polls", {})
    client.must(400, "GET", "/api/polls")
    client.must(422, "GET", "/api/polls?scope=x")
    for raw in (b"{", b"\xff", b'{"name":"\\ud800","config":null}', b"[" * 100_000, b'"' + b"x" * 300_000 + b'"'):
        response = client.http.post("/api/polls", content=raw, headers={"Content-Type": "application/json"})
        assert response.status_code == 400, raw[:20]
        assert response.json()["code"] == "bad_request"
    lone = b'{"title":"\\ud800","options":[],"voteRule":{"counts":[],"all":false},"participants":[]}'
    response = client.http.post("/api/polls", content=lone, headers={"Content-Type": "application/json"})
    assert response.status_code in (400, 422)
    assert client.http.get("/api/nie-ma").status_code == 404
    assert app.browser().http.get("/api/nie-ma").status_code == 401


def test_vote_count_must_match_the_rule(app: App) -> None:
    anna, bartek = app.login("anna"), app.login("bartek")
    for count, want in {0: 422, 1: 200, 2: 422, 3: 200, 4: 422, 5: 200}.items():
        assert bartek.vote(anna.create(dinner("anna", "bartek")), *range(count)) == want, count
    assert bartek.vote(anna.create(dinner("bartek")), 0, 0, 1) == 422  # ta sama opcja dwa razy


def test_personal_rule_wins(app: App) -> None:
    anna, bartek = app.login("anna"), app.login("bartek")
    data = dinner("anna", "bartek")
    data["participants"][1]["voteRule"] = {"counts": [2], "all": False}
    poll = anna.create(data)
    assert bartek.vote(poll, 0) == 422
    assert bartek.vote(poll, 0, 1) == 200


def test_special_options_cannot_be_voted_for(app: App) -> None:
    client = app.login("anna")
    assert client.vote(client.create(dinner("anna", options=[*basic("A", "B", "C"), special("Los", 10)])), 3) == 422


def test_vote_is_final(app: App) -> None:
    client = app.login("anna")
    poll = client.create(dinner("anna"))
    assert client.vote(poll, 0) == 200
    assert client.vote(poll, 1) == 409
    client.must(409, "PUT", f"/api/polls/{poll.id}", dinner("anna"))


def test_strangers_do_not_see_the_poll(app: App) -> None:
    anna, bartek, stranger = app.login("anna"), app.login("bartek"), app.login("dawid")
    poll = anna.create(dinner("bartek"))
    path = f"/api/polls/{poll.id}"
    stranger.must(404, "GET", path)
    stranger.must(404, "POST", path + "/close")
    assert stranger.vote(poll, 0) == 404
    assert anna.vote(poll, 0) == 403  # właścicielka nie jest przypisana
    bartek.must(403, "POST", path + "/close")
    bartek.must(403, "POST", path + "/cancel")
    bartek.must(403, "PUT", path, dinner("bartek"))
    app.browser().must(401, "GET", path)


def test_others_votes_are_hidden_until_you_vote(app: App) -> None:
    anna, bartek = app.login("anna"), app.login("bartek")
    poll = anna.create(dinner("anna", "bartek"))
    anna.vote(poll, 2)
    before = bartek.poll(poll.id).participants[0]
    assert before.hasVoted and before.optionIds is None
    bartek.vote(poll, 1)
    assert bartek.poll(poll.id).participants[0].optionIds == [poll.options[2].id]


def test_edit_before_the_first_vote(app: App) -> None:
    anna = app.login("anna")
    app.login("bartek")
    poll = anna.create(dinner("anna"))
    data = dinner(
        "bartek", "anna", title="Co oglądamy?", options=[*basic("Film", "Serial", "Mecz"), special("Los", 20)]
    )
    updated = anna.must(200, "PUT", f"/api/polls/{poll.id}", data)
    assert (updated.title, len(updated.options)) == ("Co oglądamy?", 4)
    assert updated.participants[0].user.id == "bartek"
    assert anna.vote(poll, 0) == 422  # stare id opcji


def test_close_and_cancel(app: App) -> None:
    anna, bartek = app.login("anna"), app.login("bartek")
    poll = anna.create(dinner("anna", "bartek"))
    path = f"/api/polls/{poll.id}"
    anna.must(409, "POST", path + "/close")  # nikt nie zagłosował
    anna.vote(poll, 0)
    anna.must(200, "POST", path + "/close")
    assert bartek.vote(poll, 0) == 409
    anna.must(200, "POST", path + "/cancel")
    anna.must(409, "POST", path + "/cancel")
    assert anna.poll(poll.id).status == "cancelled"


def test_lists_are_paged(app: App) -> None:
    anna, bartek = app.login("anna"), app.login("bartek")
    for i in range(35):
        anna.create(dinner("bartek", title=str(i)))
    for client, scope in ((anna, "owned"), (bartek, "assigned")):
        first = client.must(200, "GET", f"/api/polls?scope={scope}")
        assert (len(first.items), first.items[0].title) == (30, "34")
        second = client.must(200, "GET", f"/api/polls?scope={scope}&before={first.nextBefore}")
        assert (len(second.items), second.items[-1].title, second.nextBefore) == (5, "0", None)
    assert anna.must(200, "GET", "/api/polls?scope=assigned").items == []


def test_active_filter_and_daily_limit(app: App) -> None:
    anna = app.login("anna")
    first = anna.create(dinner("anna"))
    for i in range(49):
        poll = anna.create(dinner("anna"))
        if i < 40:
            app.db.execute("UPDATE polls SET status = 'cancelled' WHERE id = ?", (poll.id,))
    for scope in ("owned", "assigned"):
        active = anna.list(scope)
        assert len(active) == 10 and active[-1].id == first.id
    anna.must(409, "POST", "/api/polls", dinner("anna"))


def test_user_search(app: App) -> None:
    anna = app.login("anna")
    app.login("bartek")
    app.login("celina")  # nazwa: Żaneta
    found = anna.must(200, "GET", "/api/users?q=%C5%BBAN")  # ŻAN
    assert [user.id for user in found] == ["celina"]
    for query in ("a", "%25%25", "dawid"):  # za krótko; znaki LIKE; nigdy się nie zalogował
        assert anna.must(200, "GET", f"/api/users?q={query}") == []
    assert anna.must(200, "GET", "/api/users?q=bart")[0].avatarUrl is None  # awatar z obcej domeny


def test_templates(app: App) -> None:
    anna, bartek = app.login("anna"), app.login("bartek")
    config = dinner("anna", "bartek", title="", options=[*basic("A", "B", "C"), special("Los", 10)])
    config["participants"][1]["voteRule"] = {"counts": [2], "all": False}
    saved = anna.must(201, "POST", "/api/templates", {"name": "Obiad", "config": config})
    path = f"/api/templates/{saved.id}"
    loaded = anna.call("GET", path).json()
    assert loaded["config"] == config
    assert [person["name"] for person in loaded["participants"]] == ["Anna", "Bartek"]

    bartek.must(404, "GET", path)
    bartek.must(404, "PUT", path, {"name": "x", "config": config})
    bartek.must(404, "DELETE", path)
    anna.must(422, "POST", "/api/templates", {"name": " ", "config": config})
    anna.must(422, "POST", "/api/templates", {"name": "x", "config": dinner("x" * 200_000)})
    assert anna.must(200, "PUT", path, {"name": "Kolacja", "config": config}).name == "Kolacja"

    app.delete_account("bartek")
    assert "bartek" not in app.value("SELECT config FROM templates")
    anna.must(204, "DELETE", path)
    anna.must(404, "GET", path)


def test_account_deletion_leaves_anonymous_history(app: App) -> None:
    anna, bartek = app.login("anna"), app.login("bartek")
    finished = app.ballot(["anna", "bartek"], anna, bartek)
    app.db.execute("UPDATE polls SET status = 'finished' WHERE id = ?", (finished.id,))
    still_open = anna.create(dinner("anna", "bartek"))
    bartek.vote(still_open, 0)
    bartek.create(dinner("anna"))

    app.delete_account("bartek")

    ghost = anna.poll(finished.id).participants[1]
    assert (ghost.user.deleted, ghost.user.name) == (True, "Dawny gracz")
    assert ghost.user.id != "bartek" and ghost.optionIds == [finished.options[1].id]
    assert len(anna.poll(still_open.id).participants) == 1
    assert len(anna.must(200, "GET", "/api/polls?scope=assigned").items) == 2
    assert anna.must(200, "GET", "/api/users?q=dawny") == []  # ducha nie da się wyszukać


@pytest.mark.parametrize(
    "column",
    ["users.id", "sessions.user_id", "polls.owner_id", "poll_participants.user_id", "vote_choices.user_id"],
)
def test_deleted_account_leaves_no_rows(app: App, column: str) -> None:
    anna, bartek = app.login("anna"), app.login("bartek")
    app.ballot(["anna", "bartek"], anna, bartek)
    app.ballot(["bartek"], bartek)
    query = f"SELECT count(*) FROM {column.split('.')[0]} WHERE {column} = 'bartek'"
    assert app.value(query) > 0
    app.delete_account("bartek")
    assert app.value(query) == 0
