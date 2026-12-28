"""Osoby zapisane w bazie."""

import sqlite3
from collections.abc import Collection

from venicevote.accounts.models import User
from venicevote.core.errors import TooMany
from venicevote.core.limits import Pace
from venicevote.database.store import Store

# Kolumny osoby w złączeniach; odczytuje je user_of.
USER = "users.id AS user_id, users.display_name, users.avatar_url, users.ghost"


def user_of(row: sqlite3.Row) -> User:
    return User(
        id=row["user_id"],
        name=row["display_name"],
        avatar_url=row["avatar_url"] or None,
        deleted=True if row["ghost"] else None,
    )


def find_users(store: Store, ids: Collection[str]) -> dict[str, User]:
    """Osoby, które mają jeszcze konto."""
    marks = ", ".join("?" * len(ids))
    rows = store.all(f"SELECT {USER} FROM users WHERE ghost = 0 AND id IN ({marks})", tuple(ids))
    return {row["user_id"]: user_of(row) for row in rows}


class UserSearch:
    def __init__(self, store: Store) -> None:
        self._store = store
        self._pace = Pace(5, 15)

    def find(self, user_id: str, term: str) -> list[User]:
        """Szuka osób dla user_id, z limitem zapytań na osobę."""
        if not self._pace.allow(user_id):
            raise TooMany
        term = term.strip().lower()
        if len(term) < 2:
            return []
        rows = self._store.all(
            f"""SELECT {USER} FROM users WHERE ghost = 0 AND instr(search_name, ?) > 0
                ORDER BY search_name LIMIT 10""",
            (term,),
        )
        return [user_of(row) for row in rows]
