"""O czym ankiety mówią reszcie aplikacji. Kto słucha, ustala container.py."""

from collections.abc import Iterable

from venicevote.accounts.models import User
from venicevote.core.signals import Signal


class PollEvents:
    def __init__(self) -> None:
        # Osoba właśnie głosuje i zaraz wejdzie do pokoju tej ankiety.
        self.voter_coming = Signal[str, User]()
        # Zmieniła się ankieta o tym id.
        self.changed = Signal[str]()
        # Tym osobom zmieniły się listy ankiet, np. przyszło zaproszenie.
        self.lists_changed = Signal[Iterable[str]]()
