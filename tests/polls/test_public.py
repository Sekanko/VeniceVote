from typing import Any

from tests.support.harness import SHORT, App, dinner


def public(*ids: str) -> dict[str, Any]:
    return dinner(*ids, public=True)


def test_anyone_can_join_a_public_poll(app: App) -> None:
    anna, bartek, celina = app.login("anna"), app.login("bartek"), app.login("celina")
    hidden, poll = anna.create(dinner("anna")), anna.create(public("anna"))
    path = f"/api/polls/{poll.id}"
    assert poll.public and poll.entriesOpen and not hidden.public
    assert [found.id for found in bartek.list("public")] == [poll.id]
    assert anna.list("public") == []

    # Przed dołączeniem nie widać treści i nie da się głosować.
    bartek.must(403, "GET", path)
    assert bartek.vote(poll, 0) == 403
    bartek.must(404, "POST", f"/api/polls/{hidden.id}/join")

    anna.vote(poll, 0)
    for _ in range(2):  # drugie kliknięcie nic nie psuje
        joined = bartek.must(200, "POST", path + "/join")
    assert [p.user.id for p in joined.participants] == ["anna", "bartek"]
    assert joined.participants[0].optionIds is None
    assert (len(bartek.list("public")), len(bartek.list("assigned"))) == (0, 1)
    assert bartek.vote(poll, 1) == 200
    anna.must(200, "POST", path + "/spin")
    celina.must(403, "POST", path + "/join")  # koło już ruszyło
    celina.must(403, "GET", path)


def test_owner_can_lock_entries(app: App) -> None:
    anna, bartek = app.login("anna"), app.login("bartek")
    poll = anna.create(public())  # publiczna nie potrzebuje zaproszonych
    path = f"/api/polls/{poll.id}"
    bartek.must(403, "PUT", path + "/entries", {"open": False})
    assert not anna.must(200, "PUT", path + "/entries", {"open": False}).entriesOpen
    bartek.must(403, "POST", path + "/join")
    assert bartek.list("public") == []
    anna.must(200, "PUT", path + "/entries", {"open": True})
    bartek.must(200, "POST", path + "/join")
    bartek.must(403, "PUT", path + "/entries", {"open": False})


def test_joining_holds_the_wheel(app: App) -> None:
    anna, bartek = app.login("anna"), app.login("bartek")
    poll = anna.create(public("anna"))
    bartek.must(200, "POST", f"/api/polls/{poll.id}/join")
    anna.vote(poll, 0)
    room = anna.join(poll.id)
    room.ready()
    room.no_spin(2 * SHORT)  # czeka na osobę, która dołączyła
    bartek.vote(poll, 1)
    room.spin()  # Bartek zagłosował, ale nie przyszedł do pokoju


def test_declining_an_invitation(app: App) -> None:
    anna, bartek, celina = app.login("anna"), app.login("bartek"), app.login("celina")
    poll = anna.create(dinner("anna", "bartek", "celina"))
    path = f"/api/polls/{poll.id}"
    app.login("dawid").must(404, "POST", path + "/decline")
    anna.vote(poll, 0)
    anna.must(409, "POST", path + "/decline")  # głos już oddany

    # Koło czeka na Bartka i Celinę, a potem rusza bez Bartka.
    room = anna.join(poll.id)
    room.ready()
    celina.vote(poll, 1)
    room.no_spin(2 * SHORT)
    bartek.must(204, "POST", path + "/decline")
    assert len(room.spin().slices) == 2

    bartek.must(404, "GET", path)
    assert bartek.list("assigned") == []
    assert [user.id for user in anna.poll(poll.id).declined] == ["bartek"]
    assert celina.poll(poll.id).declined is None  # widzi to tylko właściciel


def test_declined_person_can_come_back(app: App) -> None:
    anna, bartek = app.login("anna"), app.login("bartek")
    poll = anna.create(public("anna", "bartek"))
    bartek.must(204, "POST", f"/api/polls/{poll.id}/decline")
    assert len(bartek.list("public")) == 1
    bartek.must(200, "POST", f"/api/polls/{poll.id}/join")
    after = anna.poll(poll.id)
    assert after.declined is None and len(after.participants) == 2


def test_turnout_counts_everyone_invited(app: App) -> None:
    anna, bartek, celina = app.login("anna"), app.login("bartek"), app.login("celina")
    app.login("dawid")  # zaproszony, ale się nie zjawi
    everyone = ("anna", "bartek", "celina", "dawid")
    poll = anna.create(dinner(*everyone))
    path = f"/api/polls/{poll.id}"

    def listed() -> Any:
        return next(p for p in anna.must(200, "GET", "/api/polls?scope=owned").items if p.id == poll.id)

    def counts() -> tuple[int, int]:
        full, item = anna.poll(poll.id), listed()
        assert (item.participantCount, item.eligibleCount) == (len(full.participants), full.eligibleCount)
        return item.participantCount, item.eligibleCount

    assert counts() == (4, 4)
    bartek.must(204, "POST", path + "/decline")
    assert counts() == (3, 4)
    poll = anna.must(200, "PUT", path, dinner(*everyone))  # ponowne zaproszenie
    assert counts() == (4, 4)
    bartek.must(204, "POST", path + "/decline")

    anna.vote(poll, 0)
    celina.vote(poll, 1)
    assert (celina.poll(poll.id).eligibleCount, celina.poll(poll.id).declined) == (4, None)
    anna.must(200, "POST", path + "/spin")
    assert counts() == (3, 4)
    assert listed().voteCount == 2

    # Usunięcie konta nie zmienia frekwencji zakończonej ankiety.
    for user_id in ("bartek", "dawid"):
        app.delete_account(user_id, jti=user_id)
        assert counts() == (3, 4)
    declined = anna.poll(poll.id).declined[0]
    assert declined.deleted and declined.id != "bartek"
