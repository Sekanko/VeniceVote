from tests.support.harness import SHORT, App, dinner


def test_observer_sees_the_room_but_does_not_vote(app: App) -> None:
    anna, bartek, celina = app.login("anna"), app.login("bartek"), app.login("celina")
    poll = anna.create(dinner("anna", "bartek", "celina"))
    observe = f"/api/polls/{poll.id}/observe"
    anna.vote(poll, 0)
    celina.vote(poll, 1)
    anna.must(409, "POST", observe)  # głos już oddany
    room = anna.join(poll.id)
    room.ready()
    celina.join(poll.id).ready()
    room.no_spin(2 * SHORT)  # czeka na Bartka

    got = bartek.must(200, "POST", observe)
    assert (len(got.participants), [o.id for o in got.observers], got.eligibleCount) == (2, ["bartek"], 2)
    assert got.participants[0].optionIds  # widzi głosy
    room.spin()  # koło rusza bez niego
    assert bartek.join(poll.id).first.type == "snapshot"
    assert bartek.vote(poll, 0) == 403
    assert bartek.list("assigned") == []
    history = bartek.must(200, "GET", "/api/polls?scope=assigned").items
    assert [(p.observing, p.hasVoted) for p in history] == [(True, False)]


def test_observer_can_return_only_before_the_first_vote(app: App) -> None:
    anna, bartek = app.login("anna"), app.login("bartek")
    poll = anna.create(dinner("anna", "bartek"))
    path = f"/api/polls/{poll.id}"
    bartek.must(200, "POST", path + "/observe")
    assert [p.observing for p in bartek.list("assigned")] == [True]
    # Otwarcie linku samo nie przywraca do głosowania.
    assert len(bartek.must(200, "POST", f"/api/invites/{poll.inviteToken}").observers) == 1
    anna.must(200, "PUT", path + "/entries", {"open": False})  # zaproszonego nie dotyczy
    back = bartek.must(200, "POST", path + "/join")
    assert (len(back.participants), back.observers) == (2, [])
    bartek.must(200, "POST", path + "/observe")
    anna.vote(poll, 0)
    bartek.must(409, "POST", path + "/join")
    anna.must(409, "POST", path + "/participants", {"userId": "bartek"})


def test_owner_can_run_a_poll_without_voting(app: App) -> None:
    anna, bartek = app.login("anna"), app.login("bartek")
    poll = anna.create(dinner())  # osoby przyjdą z linku
    path = f"/api/polls/{poll.id}"
    bartek.must(200, "POST", f"/api/invites/{poll.inviteToken}")
    # Do pierwszego głosu właścicielka może zmienić zdanie w obie strony.
    anna.must(200, "POST", path + "/join")
    got = anna.must(200, "POST", path + "/observe")
    assert (len(got.participants), got.observers) == (1, [])
    bartek.vote(poll, 0)
    anna.must(409, "POST", path + "/join")
    anna.join(poll.id)
    room = bartek.join(poll.id)
    room.ready()
    room.spin()  # nie czeka na właścicielkę


def test_observing_without_an_invitation(app: App) -> None:
    anna, bartek, celina = app.login("anna"), app.login("bartek"), app.login("celina")
    private, public = anna.create(dinner("anna")), anna.create(dinner("anna", public=True))
    path = f"/api/polls/{public.id}"
    bartek.must(404, "POST", f"/api/polls/{private.id}/observe")
    assert len(bartek.must(200, "POST", path + "/observe").observers) == 1
    assert bartek.list("public") == []
    anna.must(200, "PUT", path + "/entries", {"open": False})
    celina.must(403, "POST", path + "/observe")
    # Edycja z obserwatorem na liście osób przywraca go do głosujących.
    updated = anna.must(200, "PUT", path, dinner("anna", "bartek", public=True))
    assert (updated.observers, len(updated.participants)) == ([], 2)
