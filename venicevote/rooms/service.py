"""Pokoje na żywo: obecność, gotowość, czat i start koła.

Stan trwały (głosy, czat, wynik) jest w bazie. W pamięci żyje tylko to, kto siedzi w pokoju i kto jest gotowy, więc
restart serwera kosztuje najwyżej ponowne kliknięcie „Gotowy”. Z tego powodu aplikacja działa w jednym procesie.

Zdarzenia pokoju to zwykłe funkcje bez await, więc wykonują się po kolei i nie potrzebują blokad.
"""

import asyncio
import logging
import sqlite3
from collections import Counter
from dataclasses import dataclass

from venicevote.accounts.models import User
from venicevote.core.errors import AppError, NotFound, TooMany
from venicevote.core.limits import Pace
from venicevote.polls.access import must_vote_first, view
from venicevote.polls.draws import Draws
from venicevote.polls.service import Polls
from venicevote.rooms.chat import Chat
from venicevote.rooms.models import ServerChat, ServerPoll, ServerSnapshot
from venicevote.rooms.room import Place, Room
from venicevote.rooms.tab import Backlog, Tab
from venicevote.web.sockets import NO_ACCESS

log = logging.getLogger(__name__)

MAX_SOCKETS = 1000
MAX_SOCKETS_PER_USER = 10


class TooManyTabs(TooMany):
    def __init__(self) -> None:
        super().__init__("Masz otwartych zbyt wiele kart z pokojami. Zamknij którąś i odśwież stronę.", "too_many_tabs")


@dataclass(frozen=True)
class Timing:
    """Czasy w sekundach. Testy je skracają."""

    # Tyle rozłączony gracz ma na powrót, zanim przestanie się liczyć. Bez tego odświeżenie strony przez jedyną
    # niegotową osobę uruchomiłoby koło.
    return_grace: float = 5
    arrival_grace: float = 10  # tyle czekamy na osobę, która właśnie zagłosowała i przechodzi do pokoju


class Rooms:
    def __init__(self, polls: Polls, draws: Draws, chat: Chat, timing: Timing) -> None:
        self._polls, self._draws, self._chat, self._timing = polls, draws, chat, timing
        self._backlog = Backlog()
        self._rooms: dict[str, Room] = {}
        self._sockets: Counter[str] = Counter()
        self._ready = Pace(2, 10)
        self._stopped = False

    def stop(self) -> None:
        """Od tej chwili żadne koło nie ruszy."""
        self._stopped = True
        for room in self._rooms.values():
            for place in room.places.values():
                if place.leaving:
                    place.leaving.cancel()

    # Połączenia

    def admit(self, user_id: str) -> None:
        """Rezerwuje połączenie. Po udanej rezerwacji trzeba wywołać dismiss."""
        if self._sockets[user_id] >= MAX_SOCKETS_PER_USER:
            raise TooManyTabs
        if self._sockets.total() >= MAX_SOCKETS:
            raise TooMany
        self._sockets[user_id] += 1

    def dismiss(self, user_id: str) -> None:
        self._sockets[user_id] -= 1
        if not self._sockets[user_id]:
            del self._sockets[user_id]

    def check(self, user_id: str, poll_id: str) -> None:
        """Czy tę osobę można wpuścić."""
        if must_vote_first(self._polls.get(user_id, poll_id), user_id):
            raise AppError(403, "vote_first", "Najpierw oddaj głos.")

    def join(self, poll_id: str, user: User) -> tuple[Room, Tab]:
        poll = self._polls.get(user.id, poll_id)
        messages = self._chat.recent(poll_id)
        room = self._rooms.setdefault(poll_id, Room(poll_id))
        place = room.places.setdefault(user.id, Place(user))
        if place.leaving:
            place.leaving.cancel()
            place.leaving = None
        place.user = user
        place.tabs += 1
        tab = Tab(user, self._backlog)
        room.tabs.add(tab)
        tab.send(ServerSnapshot(poll=view(poll, user.id), seats=room.seats(), messages=messages))
        room.send_presence()
        # Gotowa osoba mogła wrócić po odświeżeniu, w trakcie którego spełniły się pozostałe warunki.
        self._try_spin(room)
        return room, tab

    def part(self, room: Room, tab: Tab) -> None:
        tab.forget()
        room.tabs.discard(tab)
        place = room.places[tab.user.id]
        place.tabs -= 1
        if not place.tabs:
            self._vacate_later(room, place, self._timing.return_grace)

    def _vacate_later(self, room: Room, place: Place, grace: float) -> None:
        def vacate() -> None:
            del room.places[place.user.id]
            if not room.places:
                del self._rooms[room.id]
                return
            room.send_presence()
            self._try_spin(room)

        if not self._stopped:
            place.leaving = asyncio.get_running_loop().call_later(grace, vacate)

    # Zdarzenia z innych części aplikacji. Zmiana jest już zapisana, więc kłopot z pokojem nie może jej cofnąć.

    def expect(self, poll_id: str, user: User) -> None:
        """Trzyma miejsce dla osoby, która właśnie głosuje."""
        room = self._rooms.get(poll_id)
        if room is None or user.id in room.places:
            return  # gdy nikt nie czeka, koło nie ruszy bez niej
        place = room.places[user.id] = Place(user)
        self._vacate_later(room, place, self._timing.arrival_grace)
        room.send_presence()

    def changed(self, poll_id: str) -> None:
        """Rozsyła nowy stan ankiety i sprawdza, czy koło może ruszyć."""
        room = self._rooms.get(poll_id)
        if room is None:
            return
        try:
            room.send_poll(self._polls.load(poll_id), lambda poll: ServerPoll(poll=poll))
        except NotFound:
            for tab in room.tabs:
                tab.close((NO_ACCESS, "Ta ankieta już nie istnieje."))
            return
        except sqlite3.Error:
            log.exception("pokój: odczyt ankiety")
            return
        self._try_spin(room)

    def reload(self, poll_id: str) -> None:
        """Wysyła wszystkim cały stan pokoju od nowa, np. gdy z czatu zniknęła wiadomość."""
        room = self._rooms.get(poll_id)
        if room is None:
            return
        try:
            poll, messages, seats = self._polls.load(poll_id), self._chat.recent(poll_id), room.seats()
        except (NotFound, sqlite3.Error):
            log.exception("pokój: odczyt stanu")
            return
        room.send_poll(poll, lambda mine: ServerSnapshot(poll=mine, seats=seats, messages=messages))

    # Zdarzenia z kart

    def set_ready(self, room: Room, user: User, ready: bool) -> None:
        place = room.places[user.id]
        if place.ready == ready:
            return
        if not self._ready.allow(user.id):
            raise TooMany("Za szybko zmieniasz gotowość. Odczekaj chwilę.")
        place.ready = ready
        room.send_presence()
        if ready:
            self._try_spin(room)

    def say(self, room: Room, user: User, body: str) -> None:
        room.broadcast(ServerChat(message=self._chat.add(room.id, user, body)))

    def _try_spin(self, room: Room) -> None:
        """Uruchamia koło, gdy ankieta jest gotowa i gotowi są wszyscy obecni gracze."""
        if self._stopped or not any(place.ready for place in room.places.values()):
            return
        try:
            poll, spun = self._draws.spin_if(room.id, room.players_ready)
        except NotFound:
            return
        except sqlite3.Error:
            log.exception("pokój: start koła")
            return
        if spun:
            room.send_poll(poll, lambda mine: ServerPoll(poll=mine))
