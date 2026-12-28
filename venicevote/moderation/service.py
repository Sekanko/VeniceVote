"""Przyjmuje zgłoszenia nielegalnych treści i wykonuje decyzje administratora.

Realizuje art. 16 i 17 aktu o usługach cyfrowych (rozporządzenie 2022/2065): zgłosić może każdy, zgłaszający dostaje
potwierdzenie i decyzję, a autor usuniętej treści uzasadnienie.
"""

import re

from venicevote.core.clock import now_ms
from venicevote.core.config import EMAIL
from venicevote.core.errors import AppError, Conflict, Invalid, NotFound, TooMany
from venicevote.core.limits import Pace
from venicevote.database.store import Store
from venicevote.mail.outbox import Outbox
from venicevote.moderation import letters
from venicevote.moderation.models import DecisionInput, Removal, Report, ReportInput
from venicevote.polls.events import PollEvents
from venicevote.rooms.service import Rooms

RETENTION_DAYS = 365  # tyle trzymamy rozpatrzone zgłoszenia: 12 miesięcy podaje strona „Prywatność”
MAX_OPEN = 500  # lista administratora musi zmieścić wszystkie

CATEGORIES = {
    "hate": "nienawiść lub obrażanie",
    "threats": "groźby lub nękanie",
    "privacy": "cudze dane lub wizerunek",
    "sexual": "treści seksualne",
    "minors": "krzywdzenie dzieci",
    "spam": "spam lub oszustwo",
    "other": "inne",
}


class Moderation:
    def __init__(self, store: Store, events: PollEvents, rooms: Rooms, mail: Outbox, public_url: str) -> None:
        self._store, self._events, self._rooms = store, events, rooms
        self._mail, self._public_url = mail, public_url
        # Pierwszy limit pilnuje, żeby formularz nie zasypał cudzej skrzynki, a drugi, żeby nie zablokował poczty.
        self._confirmations, self._all_confirmations = Pace(5 / (24 * 3600), 5), Pace(20 / 3600, 20)
        # Tyle powiadomień dostaje od razu administrator, potem najwyżej jedno na 6 minut.
        self._alerts = Pace(10 / 3600, 10)

    def submit(self, data: ReportInput) -> int:
        """Przyjmuje zgłoszenie i zwraca jego numer."""
        reason = data.reason.strip()
        location, name, email, poll_id, message_id = (
            (value or "").strip() for value in (data.location, data.name, data.email, data.poll_id, data.message_id)
        )
        if data.category not in CATEGORIES:
            raise Invalid("Wybierz, czego dotyczy zgłoszenie.")
        if not 10 <= len(reason) <= 2000:
            raise Invalid("Napisz, dlaczego ta treść jest niedozwolona: od 10 do 2000 znaków.")
        if len(location) > 500 or len(poll_id) > 100 or len(message_id) > 100:
            raise Invalid("Opis miejsca może mieć najwyżej 500 znaków.")
        if not poll_id and not location:
            raise Invalid("Napisz, gdzie jest ta treść, najlepiej podając link.")
        if len(name) > 100:
            raise Invalid("Imię i nazwisko mogą mieć najwyżej 100 znaków.")
        if not data.good_faith:
            raise Invalid("Potwierdź, że zgłoszenie jest zgodne z prawdą.")
        if email and (len(email) > 254 or not EMAIL.fullmatch(email)):
            raise Invalid("Sprawdź adres e-mail.")

        # Regulamin obiecuje potwierdzenie każdemu, kto poda adres, więc bez możliwości wysłania go nie przyjmujemy.
        if email and not (self._confirmations.allow(_mailbox(email)) and self._all_confirmations.allow("")):
            raise TooMany(
                "Nie możemy teraz wysłać kolejnego potwierdzenia. Usuń adres e-mail i wyślij zgłoszenie bez niego.",
                "too_many_confirmations",
            )
        with self._store.tx():
            if self._store.count("SELECT count(*) FROM reports WHERE decided_at IS NULL") >= MAX_OPEN:
                contact = self._mail.contact
                raise AppError(503, "too_many_reports", f"Formularz jest przeciążony. Napisz na {contact}.")
            content, author = self._snapshot(poll_id, message_id)
            if poll_id:
                location = f"{self._public_url}/polls/{poll_id}\n{location}".strip()
            number = self._store.count(
                """INSERT INTO reports
                       (category, reason, location, poll_id, message_id, content, author_id, name, email, created_at)
                   VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING number""",
                (data.category, reason, location, poll_id, message_id, content, author, name, email, now_ms()),
            )
            if self._alerts.allow(""):
                self._mail.add(self._mail.contact, *letters.alert(number, CATEGORIES[data.category], self._public_url))
            if email:
                self._mail.add(email, *letters.receipt(number, self._public_url))
        self._mail.wake()
        return number

    def _snapshot(self, poll_id: str, message_id: str) -> tuple[str, str | None]:
        """Kopiuje zgłoszoną treść i podaje jej autora. Pusta kopia oznacza, że treści już nie ma."""
        if message_id:
            row = self._store.one(
                "SELECT body, user_id FROM messages WHERE id = ? AND poll_id = ?", (message_id, poll_id)
            )
            return (row["body"], row["user_id"]) if row else ("", None)
        poll = self._store.one("SELECT title, owner_id FROM polls WHERE id = ?", (poll_id,))
        if poll is None:
            return "", None
        options = self._store.all("SELECT label FROM poll_options WHERE poll_id = ? ORDER BY position", (poll_id,))
        return "\n".join([poll["title"], *(f"• {option['label']}" for option in options)]), poll["owner_id"]

    def reports(self) -> list[Report]:
        """Zgłoszenia, najdłużej czekające na górze. Otwarte mieszczą się wszystkie, bo jest ich najwyżej MAX_OPEN."""
        rows = self._store.all(
            """SELECT reports.*, users.display_name AS author
               FROM reports LEFT JOIN users ON users.id = reports.author_id
               ORDER BY decided_at IS NOT NULL, CASE WHEN decided_at IS NULL THEN number ELSE -number END
               LIMIT ?""",
            (MAX_OPEN + 100,),
        )
        return [
            Report(
                number=row["number"],
                category=row["category"],
                reason=row["reason"],
                location=row["location"],
                content=row["content"],
                has_target=bool(row["poll_id"]),
                whole_poll=bool(row["poll_id"]) and not row["message_id"],
                author=row["author"] or "",
                name=row["name"],
                email=row["email"],
                created_at=row["created_at"],
                decision=row["decision"],
                statement=row["statement"],
                decided_at=row["decided_at"],
                removed=bool(row["removed"]),
            )
            for row in rows
        ]

    def decide(self, number: int, data: DecisionInput) -> None:
        statement = data.statement.strip()
        if data.decision not in ("upheld", "rejected"):
            raise Invalid("Nieznana decyzja.")
        if not 10 <= len(statement) <= 2000:
            raise Invalid("Uzasadnienie musi mieć od 10 do 2000 znaków.")
        with self._store.tx():
            report = self._store.one("SELECT * FROM reports WHERE number = ?", (number,))
            if report is None:
                raise NotFound
            if report["decided_at"] is not None:
                raise Conflict("already_decided", "To zgłoszenie jest już rozpatrzone.")
            poll_id, message_id, removed = report["poll_id"], report["message_id"], 0
            if data.decision == "upheld" and message_id:
                removed = self._store.run("DELETE FROM messages WHERE id = ? AND poll_id = ?", (message_id, poll_id))
            elif data.decision == "upheld" and poll_id:
                removed = self._store.run("DELETE FROM polls WHERE id = ?", (poll_id,))
            self._store.run(
                "UPDATE reports SET decision = ?, statement = ?, decided_at = ?, removed = ? WHERE number = ?",
                (data.decision, statement, now_ms(), removed, number),
            )
            if report["email"]:
                letter = letters.verdict(number, data.decision, bool(removed), statement, self._public_url)
                self._mail.add(report["email"], *letter)
        self._mail.wake()
        if removed and message_id:
            self._rooms.reload(poll_id)
        elif removed:
            self._events.changed.send(poll_id)

    def removals(self, user_id: str) -> list[Removal]:
        """Usunięte treści tej osoby, których uzasadnienia jeszcze nie zamknęła."""
        rows = self._store.all(
            "SELECT * FROM reports WHERE author_id = ? AND removed = 1 AND dismissed_at IS NULL ORDER BY number DESC",
            (user_id,),
        )
        return [
            Removal(
                number=row["number"],
                content=row["content"],
                message=bool(row["message_id"]),
                statement=row["statement"],
                decided_at=row["decided_at"],
            )
            for row in rows
        ]

    def dismiss(self, user_id: str, number: int) -> None:
        closed = self._store.run(
            "UPDATE reports SET dismissed_at = ? WHERE number = ? AND author_id = ? AND removed = 1",
            (now_ms(), number, user_id),
        )
        if not closed:
            raise NotFound

    def clean_up(self) -> None:
        """Usuwa zgłoszenia, których okres przechowywania minął."""
        self._store.run("DELETE FROM reports WHERE decided_at < ?", (now_ms() - RETENTION_DAYS * 24 * 3600 * 1000,))


def _mailbox(email: str) -> str:
    """Skrzynka, do której trafia adres: wielkość liter i dopisek po „+” zwykle nic nie zmieniają."""
    return re.sub(r"\+.*@", "@", email.lower())
