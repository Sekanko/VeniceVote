"""Powiadomienia między pakietami.

Nadawca nie wie, kto słucha, więc nową część aplikacji podłącza się bez zmian w tym, co już działa.
"""

from collections.abc import Callable


class Signal[*Args]:
    def __init__(self) -> None:
        self._listeners: list[Callable[[*Args], None]] = []

    def connect(self, listener: Callable[[*Args], None]) -> None:
        self._listeners.append(listener)

    def send(self, *args: *Args) -> None:
        """Wykonuje słuchaczy od razu, po kolei. Zmiana jest już zapisana, więc ich kłopot nie może jej cofnąć."""
        for listener in self._listeners:
            listener(*args)
