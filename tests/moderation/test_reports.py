import queue
import time
from collections import Counter
from typing import Any

import httpx
import pytest

from tests.support.harness import App, dinner

UPHELD = {"decision": "upheld", "statement": "Mowa nienawiści, § 3 regulaminu."}


def report(poll_id: str = "nie-ma-takiej", message_id: str = "", email: str = "", **changes: Any) -> dict[str, Any]:
    return {
        "category": "hate",
        "reason": "Obraża ludzi ze względu na pochodzenie.",
        "goodFaith": True,
        "pollId": poll_id,
        "messageId": message_id,
        "email": email,
    } | changes


def report_from(app: App, ip: str, data: dict[str, Any] | None = None) -> int:
    """Zgłasza treść tak, jakby żądanie przyszło przez Caddy z podanego adresu."""
    headers = {"X-Forwarded-For": f"1.2.3.4, {ip}"}
    return httpx.post(f"{app.url}/api/reports", json=data or report(), headers=headers).status_code


def test_reported_message_is_removed_everywhere(app: App) -> None:
    anna, bartek, doge = app.login("anna"), app.login("bartek"), app.login("doge")
    poll = anna.create(dinner("bartek"))
    bartek.vote(poll, 0)
    room = bartek.join(poll.id)
    room.send(type="chat", body="Wstrętna obelga")
    insult = room.next_of("chat").message

    # Zgłasza osoba bez konta.
    app.browser().must(201, "POST", "/api/reports", report(poll.id, insult.id, "swiadek@example.pl"))
    admin, confirmation = app.mails.next(), app.mails.next()
    assert admin.to == "kontakt@example.pl" and "zgłoszenie nr 1" in admin.subject
    assert confirmation.to == "swiadek@example.pl"
    assert "potwierdzamy otrzymanie zgłoszenia treści nr 1" in confirmation.body

    bartek.must(403, "GET", "/api/reports")
    app.browser().must(401, "GET", "/api/reports")
    bartek.must(403, "POST", "/api/reports/1/decision", UPHELD)

    (listed,) = doge.must(200, "GET", "/api/reports")
    assert (listed.content, listed.author, listed.hasTarget, listed.wholePoll) == (
        "Wstrętna obelga",
        "Bartek",
        True,
        False,
    )
    doge.must(204, "POST", "/api/reports/1/decision", UPHELD)
    doge.must(409, "POST", "/api/reports/1/decision", UPHELD)
    doge.must(404, "POST", "/api/reports/9/decision", UPHELD)
    assert room.next_of("snapshot").messages == []
    letter = app.mails.next()
    assert letter.to == "swiadek@example.pl"
    for part in ("usunęliśmy wskazaną treść", UPHELD["statement"], "Prezesa Urzędu Komunikacji Elektronicznej"):
        assert part in " ".join(letter.body.split())

    # Autor, i tylko on, dostaje uzasadnienie i może je zamknąć.
    assert anna.must(200, "GET", "/api/removals") == []
    anna.must(404, "DELETE", "/api/removals/1")
    (removal,) = bartek.must(200, "GET", "/api/removals")
    assert (removal.message, removal.statement) == (True, UPHELD["statement"])
    bartek.must(204, "DELETE", "/api/removals/1")
    assert bartek.must(200, "GET", "/api/removals") == []


def test_reported_poll_is_removed(app: App) -> None:
    anna, doge = app.login("anna"), app.login("doge")
    app.login("bartek")
    poll, other = anna.create(dinner("bartek")), anna.create(dinner("bartek"))
    for one in (poll, other):
        anna.must(201, "POST", "/api/reports", report(one.id))
    reports = doge.must(200, "GET", "/api/reports")
    assert len(reports) == 2 and reports[0].content.startswith("Co jemy?\n• Pizza")
    doge.must(204, "POST", "/api/reports/1/decision", UPHELD)
    doge.must(204, "POST", "/api/reports/2/decision", {"decision": "rejected", "statement": "Zwykłe pytanie."})
    anna.must(404, "GET", f"/api/polls/{poll.id}")
    anna.must(200, "GET", f"/api/polls/{other.id}")
    assert [removal.message for removal in anna.must(200, "GET", "/api/removals")] == [False]

    # Po usunięciu konta zostaje samo zgłoszenie, bez powiązania z osobą.
    app.delete_account("anna")
    assert [one.author for one in doge.must(200, "GET", "/api/reports")] == ["", ""]


BAD: dict[str, dict[str, Any]] = {
    "bez miejsca": {"pollId": ""},
    "bez powodu": {"reason": "bo tak"},
    "nieznana kategoria": {"category": "nuda"},
    "bez dobrej wiary": {"goodFaith": False},
    "zły e-mail": {"email": "ktos@example.pl\r\nBcc: ofiara@example.pl"},
}


def test_report_validation(app: App) -> None:
    for i, (name, change) in enumerate(BAD.items()):  # każde z innego adresu, żeby nie zadziałał limit
        assert report_from(app, f"10.0.1.{i}", report() | change) == 422, name
    assert report_from(app, "10.0.2.1", report(reason="x" * 40_000)) == 400
    assert [report_from(app, "10.0.0.1") for _ in range(6)] == [201] * 5 + [429]


def test_reports_from_one_network_share_the_limit(app: App) -> None:
    """Jedna osoba z IPv6 ma miliardy adresów, więc limit na pojedynczy adres nic by nie dał."""

    def accepted(template: str, tries: int) -> int:
        return sum(report_from(app, template.format(i)) == 201 for i in range(tries))

    assert accepted("2001:db8:1:1::{:x}", 30) == 5
    assert accepted("2001:db8:2:{:x}::1", 60) == 20
    assert accepted("::ffff:10.0.0.{}", 3) == 3
    assert accepted("2001:db8:3:{:x}::1", 1) == 1


def test_reports_do_not_flood_mailboxes(app: App) -> None:
    def send(i: int, email: str) -> int:
        return report_from(app, f"10.1.0.{i}", report(email=email))

    # Dopisek po „+” i wielkość liter nie robią z jednej skrzynki wielu.
    assert [send(i, f"Ofiara+{i}@example.pl") for i in range(8)] == [201] * 5 + [429] * 3
    assert send(8, "") == 201
    accepted = sum(send(10 + i, f"osoba{i}@example.pl") == 201 for i in range(30))
    assert accepted == 15  # 20 potwierdzeń łącznie, 5 poszło wyżej
    letters = Counter(app.mails.next().to for _ in range(30))
    with pytest.raises(queue.Empty):
        app.mails.letters.get(timeout=0.3)
    assert letters["kontakt@example.pl"] == 10


def insert_report(app: App, decided_at: float | None = None) -> None:
    app.db.execute(
        """INSERT INTO reports (category, reason, location, poll_id, message_id, content, name, email, created_at,
                                decision, decided_at)
           VALUES ('spam', 'zalew', 'x', '', '', '', '', '', 0, ?, ?)""",
        ("rejected" if decided_at else None, decided_at and int(decided_at * 1000)),
    )


def test_oldest_open_report_stays_on_top(app: App) -> None:
    doge = app.login("doge")
    assert report_from(app, "10.0.0.1") == 201
    for _ in range(499):
        insert_report(app)
    reports = doge.must(200, "GET", "/api/reports")
    assert (len(reports), reports[0].number) == (500, 1)
    assert report_from(app, "10.0.0.2") == 503


def test_old_reports_are_deleted(app: App) -> None:
    day = 24 * 3600
    insert_report(app, time.time() - 395 * day)
    insert_report(app, time.time() - 335 * day)
    app.run(app.services.moderation.clean_up)
    assert app.value("SELECT group_concat(number) FROM reports") == "2"
