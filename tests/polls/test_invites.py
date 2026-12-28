from tests.support.harness import SHORT, App, dinner


def test_invite_link_opens_a_private_poll(app: App) -> None:
    anna, bartek, guest = app.login("anna"), app.login("bartek"), app.browser()
    poll = anna.create(dinner("anna"))
    link, api = f"/invite/{poll.inviteToken}", f"/api/invites/{poll.inviteToken}"

    # Ktoś bez sesji, a nawet bez konta, wraca po logowaniu prosto na link.
    guest.must(401, "POST", api)
    assert guest.login_via(link, "celina") == link
    for _ in range(2):  # drugie otwarcie nic nie zmienia
        joined = guest.must(200, "POST", api)
        assert [p.user.id for p in joined.participants] == ["anna", "celina"]
    assert joined.inviteToken is None  # link prywatnej ankiety widzi tylko właścicielka
    assert guest.vote(poll, 0) == 200

    # Samo id ankiety ani zmyślony link niczego nie otwierają.
    bartek.must(404, "GET", f"/api/polls/{poll.id}")
    bartek.must(404, "POST", f"/api/polls/{poll.id}/join")
    for wrong in ("zmyslony", poll.id):
        bartek.must(404, "POST", f"/api/invites/{wrong}")


def test_owner_does_not_join_by_opening_the_link(app: App) -> None:
    anna = app.login("anna")
    app.login("bartek")
    poll = anna.create(dinner("bartek"))
    assert len(anna.must(200, "POST", f"/api/invites/{poll.inviteToken}").participants) == 1


def test_invite_link_stops_with_entries_and_the_wheel(app: App) -> None:
    anna, bartek, celina = app.login("anna"), app.login("bartek"), app.login("celina")
    poll = anna.create(dinner("anna"))
    path, link = f"/api/polls/{poll.id}", f"/api/invites/{poll.inviteToken}"
    anna.must(200, "PUT", path + "/entries", {"open": False})
    bartek.must(403, "POST", link)
    # Blokada dotyczy samodzielnego dołączania. Właściciel nadal zaprasza, kogo chce.
    anna.must(200, "POST", path + "/participants", {"userId": "bartek"})
    bartek.must(200, "POST", link)
    anna.must(200, "PUT", path + "/entries", {"open": True})
    anna.vote(poll, 0)
    anna.must(200, "POST", path + "/spin")
    celina.must(403, "POST", link)
    anna.must(409, "POST", path + "/participants", {"userId": "celina"})


def test_link_changes_when_the_poll_becomes_private(app: App) -> None:
    anna, bartek, celina = app.login("anna"), app.login("bartek"), app.login("celina")
    poll = anna.create(dinner("anna", public=True))
    joined = bartek.must(200, "POST", f"/api/invites/{poll.inviteToken}")
    assert joined.inviteToken == poll.inviteToken  # do publicznej ankiety zaprasza każdy
    changed = anna.must(200, "PUT", f"/api/polls/{poll.id}", dinner("anna"))
    celina.must(404, "POST", f"/api/invites/{poll.inviteToken}")
    celina.must(200, "POST", f"/api/invites/{changed.inviteToken}")


def test_owner_invites_from_the_room(app: App) -> None:
    anna, bartek, celina = app.login("anna"), app.login("bartek"), app.login("celina")
    poll = anna.create(dinner("anna", "bartek"))
    path = f"/api/polls/{poll.id}/participants"
    anna.vote(poll, 0)
    celina.must(404, "POST", path, {"userId": "celina"})
    bartek.must(403, "POST", path, {"userId": "celina"})
    anna.must(422, "POST", path, {"userId": "nikt"})

    room = anna.join(poll.id)
    for _ in range(2):  # drugie kliknięcie
        invited = anna.must(200, "POST", path, {"userId": "celina"})
    assert len(invited.participants) == 3 and invited.participants[0].hasVoted
    assert len(celina.list("assigned")) == 1

    # Koło czeka na głos zaproszonej osoby.
    bartek.vote(poll, 1)
    room.ready()
    room.no_spin(2 * SHORT)
    celina.vote(poll, 1)
    room.spin()
