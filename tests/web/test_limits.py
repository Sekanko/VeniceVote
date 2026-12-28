import socket
import time
from concurrent.futures import ThreadPoolExecutor

from tests.support.harness import App


def test_flood_of_reads_is_limited_per_person(app: App) -> None:
    """Jedno konto zajmowało kiedyś całą pamięć serwera, prosząc naraz o wiele list dużych szablonów."""
    anna, bartek = app.login("anna"), app.login("bartek")
    # Limit stale się odnawia, więc na wolnej maszynie wyczerpuje go dopiero więcej żądań niż sam zapas.
    assert any(anna.status("GET", "/api/me") == 429 for _ in range(1000))
    bartek.must(200, "GET", "/api/me")


def test_parallel_template_lists_wait_for_their_turn(app: App) -> None:
    anna = app.login("anna")
    config = {
        "title": "",
        "options": [{"label": "🎡" * 70 + str(i), "kind": "basic"} for i in range(30)],
        "voteRule": {"counts": [1], "all": False},
        "participants": [],
        "public": False,
    }
    for i in range(20):
        anna.must(201, "POST", "/api/templates", {"name": str(i), "config": config})
    with ThreadPoolExecutor(30) as pool:
        answers = pool.map(lambda _: anna.http.get("/api/templates"), range(30))
        assert {(answer.status_code, len(answer.json())) for answer in answers} == {(200, 20)}


def test_unread_answers_do_not_hold_places_forever(app: App) -> None:
    """Kto prosi o wielką listę i jej nie odbiera, nie blokuje jej innym."""
    anna, bartek, celina = (app.login(name) for name in ("anna", "bartek", "celina"))
    big = '{"title":"","options":[],"voteRule":{"counts":[],"all":false},"participants":[],"public":false,"x":"%s"}'
    for user_id in ("anna", "bartek"):
        for i in range(50):
            app.db.execute(
                "INSERT INTO templates (id, owner_id, name, config, created_at) VALUES (?, ?, ?, ?, 0)",
                (f"{user_id}{i}", user_id, "n" * 100_000, big % ""),
            )
    port = int(app.url.rsplit(":", 1)[1])
    stuck = []
    for client in (anna, bartek):
        raw = socket.socket()
        raw.setsockopt(socket.SOL_SOCKET, socket.SO_RCVBUF, 4096)
        raw.connect(("127.0.0.1", port))
        cookie = client.cookie("vv_session")
        raw.sendall(f"GET /api/templates HTTP/1.1\r\nHost: x\r\nCookie: vv_session={cookie}\r\n\r\n".encode())
        stuck.append(raw)
    time.sleep(0.3)
    start = time.monotonic()
    assert celina.must(200, "GET", "/api/templates") == []
    assert 0.5 < time.monotonic() - start < 6
    for raw in stuck:
        raw.close()
