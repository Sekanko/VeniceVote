"""Jeden pokój: kto w nim jest, kto jest gotowy i co widzi."""

import asyncio
from collections.abc import Callable
from dataclasses import dataclass, field

from venicevote.accounts.models import User
from venicevote.core.model import Model
from venicevote.polls.access import must_vote_first, view
from venicevote.polls.models import Poll
from venicevote.rooms.models import Seat, ServerPresence
from venicevote.rooms.tab import Tab, encode


@dataclass(eq=False)
class Place:
    """Miejsce osoby, wspólne dla wszystkich jej kart."""

    user: User
    tabs: int = 0
    ready: bool = False
    leaving: asyncio.TimerHandle | None = None  # odlicza do zwolnienia miejsca, gdy tabs == 0


@dataclass(eq=False)
class Room:
    id: str
    places: dict[str, Place] = field(default_factory=dict)
    tabs: set[Tab] = field(default_factory=set)

    def seats(self) -> list[Seat]:
        return [Seat(user=place.user, ready=place.ready) for place in self.places.values()]

    def players_ready(self, poll: Poll) -> bool:
        """Gracz to obecna osoba, która oddała głos. Widzowie nikogo nie blokują."""
        players = [self.places[p.user.id] for p in poll.participants if p.has_voted and p.user.id in self.places]
        return all(place.ready for place in players) and any(place.tabs for place in players)

    def broadcast(self, message: Model) -> None:
        encoded = encode(message)
        for tab in self.tabs:
            tab.enqueue(*encoded)

    def send_presence(self) -> None:
        self.broadcast(ServerPresence(seats=self.seats()))

    def send_poll(self, poll: Poll, wrap: Callable[[Poll], Model]) -> None:
        """Każdy dostaje ankietę widzianą swoimi oczami, ale takich widoków jest najwyżej kilka."""
        views: dict[tuple[bool, bool], tuple[str, int]] = {}
        for tab in self.tabs:
            user_id = tab.user.id
            key = (user_id == poll.owner.id, must_vote_first(poll, user_id))
            if key not in views:
                views[key] = encode(wrap(view(poll, user_id)))
            tab.enqueue(*views[key])
