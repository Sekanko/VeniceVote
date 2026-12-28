"""Wiadomości wymieniane w pokoju przez WebSocket."""

from typing import Literal

from venicevote.accounts.models import User
from venicevote.core.model import Model
from venicevote.polls.models import Poll


class ClientMessage(Model):
    """Wszystkie rodzaje naraz; które pole ma znaczenie, mówi type."""

    type: str
    ready: bool = False
    body: str = ""
    client_time: float = 0


class ChatMessage(Model):
    id: str
    author: User
    body: str
    created_at: int


class Seat(Model):
    user: User
    ready: bool


class ServerSnapshot(Model):
    type: Literal["snapshot"] = "snapshot"
    poll: Poll
    seats: list[Seat]
    messages: list[ChatMessage]


class ServerPoll(Model):
    type: Literal["poll"] = "poll"
    poll: Poll


class ServerPresence(Model):
    type: Literal["presence"] = "presence"
    seats: list[Seat]


class ServerChat(Model):
    type: Literal["chat"] = "chat"
    message: ChatMessage


class ServerPong(Model):
    type: Literal["pong"] = "pong"
    client_time: float
    server_time: int


class ServerError(Model):
    type: Literal["error"] = "error"
    code: str
    message: str
