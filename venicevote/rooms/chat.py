"""Czat w pokoju. Wiadomości są w bazie, więc widzi je też ten, kto wejdzie później."""

from venicevote.accounts.models import User
from venicevote.accounts.users import USER, user_of
from venicevote.core.clock import now_ms
from venicevote.core.errors import Invalid, TooMany
from venicevote.core.ids import new_id
from venicevote.core.limits import Pace
from venicevote.database.store import Store
from venicevote.rooms.models import ChatMessage

MAX_CHAT = 500
KEPT_MESSAGES = 300  # tyle pokazuje pokój, starszych nie trzymamy


class Chat:
    def __init__(self, store: Store) -> None:
        self._store = store
        self._pace = Pace(1, 5)

    def recent(self, poll_id: str) -> list[ChatMessage]:
        rows = self._store.all(
            f"""SELECT m.id, m.body, m.created_at, {USER} FROM messages m JOIN users ON users.id = m.user_id
                WHERE m.poll_id = ? ORDER BY m.id DESC LIMIT ?""",
            (poll_id, KEPT_MESSAGES),
        )
        return [
            ChatMessage(id=row["id"], author=user_of(row), body=row["body"], created_at=row["created_at"])
            for row in reversed(rows)
        ]

    def add(self, poll_id: str, user: User, body: str) -> ChatMessage:
        body = body.strip()
        if not 1 <= len(body) <= MAX_CHAT:
            raise Invalid(f"Wiadomość może mieć od 1 do {MAX_CHAT} znaków.")
        if not self._pace.allow(user.id):
            raise TooMany("Piszesz za szybko. Odczekaj chwilę.")
        message = ChatMessage(id=new_id(), author=user, body=body, created_at=now_ms())
        with self._store.tx():
            self._store.run(
                "INSERT INTO messages (id, poll_id, user_id, body, created_at) VALUES (?, ?, ?, ?, ?)",
                (message.id, poll_id, user.id, body, message.created_at),
            )
            self._store.run(
                """DELETE FROM messages WHERE poll_id = :poll AND id <= (
                       SELECT id FROM messages WHERE poll_id = :poll ORDER BY id DESC LIMIT 1 OFFSET :kept)""",
                {"poll": poll_id, "kept": KEPT_MESSAGES},
            )
        return message
