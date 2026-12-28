import time
from concurrent.futures import ThreadPoolExecutor

import pytest
from websockets.exceptions import ConnectionClosed, InvalidStatus

from tests.support.harness import ARRIVAL_GRACE, RETURN_GRACE, SHORT, App, Client, basic, dinner, eventually, special


def refusal(client: Client, path: str, **headers: str) -> int:
    with pytest.raises(InvalidStatus) as refused:
        client.dial(path, **headers)
    return refused.value.response.status_code


def test_wheel_waits_for_missing_votes_until_the_owner_closes(app: App) -> None:
    voters = [app.login(name) for name in ("anna", "bartek", "celina")]
    app.login("dawid")
    app.login("ewa")
    anna = voters[0]
    poll = app.ballot(["anna", "bartek", "celina", "dawid", "ewa"], *voters)
    rooms = [voter.join(poll.id) for voter in voters]
    for room in rooms:
        room.ready()
    rooms[0].no_spin(SHORT)  # 3 z 5 głosów
    anna.must(200, "POST", f"/api/polls/{poll.id}/close")

    first, *others = [room.spin() for room in rooms]
    assert others == [first, first]
    assert 2 < first.startAt / 1000 - time.time() < 3
    assert [round(part.weight, 3) for part in first.slices] == [0.333] * 3

    # Kto dołączy później, dostaje to samo koło, a lista pokaże wynik dopiero po jego zatrzymaniu.
    late = voters[1].join(poll.id).first.poll
    assert (late.spin, late.status) == (first, "finished")
    assert anna.must(200, "GET", "/api/polls?scope=owned").items[0].winner is None
    app.db.execute("UPDATE spins SET start_at = start_at - 20000")
    labels = {part.optionId: part.label for part in first.slices}
    assert anna.must(200, "GET", "/api/polls?scope=owned").items[0].winner == labels[first.winnerOptionId]


def test_owner_forces_the_wheel(app: App) -> None:
    anna, bartek, celina = app.login("anna"), app.login("bartek"), app.login("celina")
    poll = anna.create(dinner("anna", "bartek", "celina"))
    path = f"/api/polls/{poll.id}/spin"
    anna.must(409, "POST", path)  # nikt nie zagłosował
    anna.vote(poll, 0)
    bartek.vote(poll, 1)
    owner, player = anna.join(poll.id), bartek.join(poll.id)
    bartek.must(403, "POST", path)
    owner.no_spin(SHORT)

    anna.must(200, "POST", path)  # Celina nie zagłosowała, nikt nie jest gotowy
    spin = owner.spin()
    assert player.spin() == spin and len(spin.slices) == 2
    anna.must(409, "POST", path)  # jedno losowanie na ankietę
    assert celina.vote(poll, 0) == 409


def test_owner_forces_the_wheel_after_closing(app: App) -> None:
    app.login("bartek")
    anna = app.login("anna")
    poll = app.ballot(["anna", "bartek"], anna)
    anna.must(200, "POST", f"/api/polls/{poll.id}/close")
    room = anna.join(poll.id)
    room.no_spin(SHORT)  # Anna nie jest gotowa
    anna.must(200, "POST", f"/api/polls/{poll.id}/spin")
    room.spin()


def test_last_voter_is_awaited(app: App) -> None:
    anna, bartek = app.login("anna"), app.login("bartek")
    poll = anna.create(dinner("anna", "bartek"))
    anna.vote(poll, 0)
    waiting = anna.join(poll.id)
    waiting.ready()
    bartek.vote(poll, 1)  # komplet głosów, ale Bartek dopiero idzie do pokoju
    waiting.no_spin(SHORT)
    arrived = bartek.join(poll.id)
    waiting.no_spin(SHORT)
    arrived.ready()
    waiting.spin()


def test_voter_who_never_arrives_does_not_block(app: App) -> None:
    anna, bartek = app.login("anna"), app.login("bartek")
    poll = anna.create(dinner("anna", "bartek"))
    anna.vote(poll, 0)
    waiting = anna.join(poll.id)
    waiting.ready()
    bartek.vote(poll, 1)
    waiting.no_spin(ARRIVAL_GRACE / 2)
    waiting.spin()


def test_reload_does_not_start_the_wheel_but_leaving_does(app: App) -> None:
    anna, bartek = app.login("anna"), app.login("bartek")
    poll = app.ballot(["anna", "bartek"], anna, bartek)
    waiting, hesitant = anna.join(poll.id), bartek.join(poll.id)
    waiting.ready()
    hesitant.leave()  # odświeżenie strony
    waiting.no_spin(RETURN_GRACE / 2)
    hesitant = bartek.join(poll.id)
    waiting.no_spin(RETURN_GRACE * 2)
    hesitant.leave()  # wyjście na dobre
    waiting.spin()


def test_conditions_met_during_a_reload_start_the_wheel(app: App) -> None:
    anna = app.login("anna")
    app.login("bartek")
    poll = app.ballot(["anna", "bartek"], anna)
    room = anna.join(poll.id)
    room.ready()
    room.next(lambda m: m.type == "presence" and m.seats[0].ready)
    room.leave()
    anna.must(200, "POST", f"/api/polls/{poll.id}/close")
    anna.join(poll.id).spin()


def test_repeated_vote_does_not_hold_a_seat(app: App) -> None:
    anna, bartek = app.login("anna"), app.login("bartek")
    poll = app.ballot(["anna", "bartek"], anna, bartek)
    room = anna.join(poll.id)
    assert bartek.vote(poll, 0) == 409
    start = time.monotonic()
    room.ready()
    room.spin()
    assert time.monotonic() - start < ARRIVAL_GRACE / 2


def test_slow_auth_does_not_delay_the_room(app: App) -> None:
    anna = app.login("anna")
    room = anna.join(app.ballot(["anna"], anna).id)
    app.auth.hanging = True
    app.expire_checks()
    time.sleep(0.2)  # sprawdzanie sesji (co 100 ms) już czeka na odpowiedź
    start = time.monotonic()
    room.send(type="ping", clientTime=1)
    room.next_of("pong")
    assert time.monotonic() - start < 1


def test_connections_per_person_are_limited(app: App) -> None:
    anna = app.login("anna")
    poll = app.ballot(["anna"], anna)
    rooms = [anna.join(poll.id) for _ in range(10)]
    assert anna.join(poll.id).close_code() == 4403
    rooms[0].leave()
    eventually("zwolnione miejsce", lambda: anna.join(poll.id).first)


def test_readiness_can_be_withdrawn(app: App) -> None:
    anna, bartek = app.login("anna"), app.login("bartek")
    poll = app.ballot(["anna", "bartek"], anna, bartek)
    one, two = anna.join(poll.id), bartek.join(poll.id)
    for ready in (True, False):
        one.ready(ready)
        two.next(lambda m, ready=ready: m.type == "presence" and m.seats[0].ready is ready)
    two.ready()
    two.no_spin(SHORT)
    one.ready()
    two.spin()


def test_spectating_owner_does_not_block(app: App) -> None:
    anna, bartek = app.login("anna"), app.login("bartek")
    poll = anna.create(dinner("bartek"))
    owner = anna.join(poll.id)
    owner.ready()  # widz nie ma czego potwierdzać i sam koła nie uruchomi
    bartek.vote(poll, 0)
    owner.no_spin(SHORT)
    bartek.join(poll.id).ready()
    owner.spin()


def test_simultaneous_readiness_spins_once(app: App) -> None:
    names = ["anna", "bartek", "celina", "dawid", "ewa"]
    voters = [app.login(name) for name in names]
    poll = app.ballot(names, *voters)
    rooms = [voter.join(poll.id) for voter in voters for _ in range(2)]  # po dwie karty
    with ThreadPoolExecutor(len(rooms)) as pool:
        list(pool.map(lambda room: room.ready(), rooms))
    for room in rooms:
        room.spin()
        room.no_spin(SHORT / 3)  # drugiego startu nie ma


def test_room_entry(app: App) -> None:
    anna, bartek = app.login("anna"), app.login("bartek")
    poll = anna.create(dinner("anna", "bartek"))
    anna.vote(poll, 0)
    path = f"/api/polls/{poll.id}/room"
    assert refusal(bartek, path) == 403  # przed głosem
    assert refusal(app.login("dawid"), path) == 404
    assert refusal(app.browser(), path) == 401
    assert refusal(anna, path, Origin="https://zly.example") == 403
    anna.dial(path, Origin=app.url)


def test_chat(app: App) -> None:
    anna, bartek = app.login("anna"), app.login("bartek")
    poll = app.ballot(["anna", "bartek"], anna, bartek)
    one, two = anna.join(poll.id), bartek.join(poll.id)
    one.send(type="chat", body="  Ciao, <b>ragazzi</b>!  ")
    got = two.next_of("chat").message
    assert (got.body, got.author.id) == ("Ciao, <b>ragazzi</b>!", "anna")
    for wrong in ("   ", "ż" * 501):
        one.send(type="chat", body=wrong)
        assert one.next_of("error").code == "invalid"
    for i in range(6):
        one.send(type="chat", body=str(i))
    assert one.next_of("error").code == "too_many_requests"
    assert [m.body for m in anna.join(poll.id).first.messages] == [got.body, "0", "1", "2", "3"]


def test_old_messages_are_dropped(app: App) -> None:
    anna = app.login("anna")
    poll = app.ballot(["anna"], anna)
    room = anna.join(poll.id)
    app.db.executemany(
        "INSERT INTO messages (id, poll_id, user_id, body, created_at) VALUES (?, ?, 'anna', 'x', 0)",
        [(f"0{i:04}", poll.id) for i in range(300)],
    )
    room.send(type="chat", body="ostatnia")
    room.next_of("chat")
    assert app.value("SELECT count(*) FROM messages") == 300
    assert anna.join(poll.id).first.messages[-1].body == "ostatnia"


@pytest.mark.parametrize("raw", ["{", '{"type":"chat","body":5}', '{"type":"chat","body":"\\ud800"}', b"\xff"])
def test_broken_message_closes_the_room(app: App, raw: str | bytes) -> None:
    anna = app.login("anna")
    room = anna.join(app.ballot(["anna"], anna).id)
    room.ws.send(raw)
    assert room.close_code() == 1007
    anna.must(200, "GET", "/api/me")


def test_oversized_message_closes_the_room(app: App) -> None:
    anna = app.login("anna")
    room = anna.join(app.ballot(["anna"], anna).id)
    room.ws.send('{"type":"chat","body":"' + "x" * 5000 + '"}')
    assert room.close_code() == 1009


def test_unknown_message_is_only_an_error(app: App) -> None:
    anna = app.login("anna")
    room = anna.join(app.ballot(["anna"], anna).id)
    room.send(type="nowość", x=1)
    assert room.next_of("error").code == "invalid"


def test_clock_sync(app: App) -> None:
    anna = app.login("anna")
    room = anna.join(app.ballot(["anna"], anna).id)
    room.send(type="ping", clientTime=12.5)
    pong = room.next_of("pong")
    assert pong.clientTime == 12.5 and abs(pong.serverTime / 1000 - time.time()) < 1


def test_lost_session_closes_the_room(app: App) -> None:
    anna = app.login("anna")
    room = anna.join(app.ballot(["anna"], anna).id)
    anna.must(200, "POST", "/api/auth/logout")
    assert room.close_code() == 4401


def test_deleted_owner_closes_the_room(app: App) -> None:
    anna, bartek = app.login("anna"), app.login("bartek")
    room = bartek.join(app.ballot(["anna", "bartek"], anna, bartek).id)
    app.delete_account("anna")
    assert room.close_code() == 4403


def test_deleted_player_no_longer_blocks(app: App) -> None:
    anna, bartek = app.login("anna"), app.login("bartek")
    app.login("celina")
    room = anna.join(app.ballot(["anna", "bartek", "celina"], anna, bartek).id)
    room.ready()
    room.no_spin(SHORT)
    app.delete_account("celina")
    room.spin()


def test_cancel_reaches_the_room(app: App) -> None:
    anna = app.login("anna")
    poll = app.ballot(["anna"], anna)
    room = anna.join(poll.id)
    anna.must(200, "POST", f"/api/polls/{poll.id}/cancel")
    room.next(lambda m: m.type == "poll" and m.poll.status == "cancelled")
    room.ready()
    room.no_spin(SHORT)


def test_winner_is_on_the_wheel(app: App) -> None:
    anna = app.login("anna")
    poll = anna.create(dinner("anna", options=[*basic("A", "B", "C"), special("Los", 10)]))
    anna.vote(poll, 0)
    room = anna.join(poll.id)
    room.ready()
    spin = room.spin()
    assert [part.weight for part in spin.slices] == [0.9, 0.1]
    assert spin.winnerOptionId in [part.optionId for part in spin.slices]


# Sygnały o zmianach na listach


def live(client: Client) -> Client:
    """Łączy się i odbiera pierwszy sygnał, który przychodzi zawsze."""
    client.live = client.dial("/api/live")  # type: ignore[attr-defined]
    notice(client)
    return client


def notice(client: Client) -> None:
    assert client.live.recv(5) == '{"type":"polls"}'  # type: ignore[attr-defined]


def test_live_invitations(app: App) -> None:
    anna, bartek, celina = app.login("anna"), live(app.login("bartek")), live(app.login("celina"))
    poll = anna.create(dinner("bartek"))
    notice(bartek)
    anna.must(200, "PUT", f"/api/polls/{poll.id}", dinner("celina"))
    notice(bartek)  # cofnięte zaproszenie
    notice(celina)
    celina.must(204, "POST", f"/api/polls/{poll.id}/decline")
    notice(celina)  # odrzucenie w innej karcie
    with pytest.raises(TimeoutError):
        bartek.live.recv(1.5)  # type: ignore[attr-defined]


def test_live_is_paced(app: App) -> None:
    anna, bartek = app.login("anna"), live(app.login("bartek"))
    poll = anna.create(dinner("bartek"))
    for _ in range(30):
        anna.must(200, "PUT", f"/api/polls/{poll.id}", dinner("bartek"))
    received = 0
    with pytest.raises(TimeoutError):
        while True:
            bartek.live.recv(1.5)  # type: ignore[attr-defined]
            received += 1
    assert 1 <= received <= 5


def test_live_limits(app: App) -> None:
    assert refusal(app.browser(), "/api/live") == 401
    anna = app.login("anna")
    assert refusal(anna, "/api/live", Origin="https://zly.example") == 403
    cards = [anna.dial("/api/live") for _ in range(10)]
    assert refusal(anna, "/api/live") == 429
    cards[0].close()

    def fits() -> bool:
        try:
            anna.dial("/api/live")
        except InvalidStatus:
            return False
        return True

    eventually("zwolnione miejsce", fits)


def test_live_ends_with_the_session(app: App) -> None:
    anna = live(app.login("anna"))
    anna.must(200, "POST", "/api/auth/logout")
    with pytest.raises(ConnectionClosed) as closed:
        anna.live.recv(5)  # type: ignore[attr-defined]
    assert closed.value.rcvd and closed.value.rcvd.code == 4401
