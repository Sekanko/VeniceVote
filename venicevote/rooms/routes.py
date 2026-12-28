"""Połączenie WebSocket z pokojem ankiety."""

from typing import Annotated

from fastapi import APIRouter, Depends, WebSocket, WebSocketDisconnect
from pydantic import ValidationError

from venicevote.accounts.access import CurrentSession
from venicevote.accounts.sessions import Sessions
from venicevote.core.clock import now_ms
from venicevote.core.errors import AppError, Invalid, public
from venicevote.rooms.models import ClientMessage, ServerError, ServerPong
from venicevote.rooms.room import Room
from venicevote.rooms.service import Rooms, TooManyTabs
from venicevote.rooms.tab import Tab
from venicevote.web.responses import error_response
from venicevote.web.routing import provided
from venicevote.web.sockets import BAD_MESSAGE, NO_ACCESS, SESSION_ENDED, race

router = APIRouter(prefix="/api")

type RoomsSvc = Annotated[Rooms, Depends(provided(Rooms))]
type SessionsSvc = Annotated[Sessions, Depends(provided(Sessions))]


@router.websocket("/polls/{poll_id}/room")
async def poll_room(
    ws: WebSocket, poll_id: str, session: CurrentSession, rooms: RoomsSvc, sessions: SessionsSvc
) -> None:
    user = session.user
    try:
        rooms.check(user.id, poll_id)
        rooms.admit(user.id)
    except TooManyTabs as error:
        # Przeglądarka nie pokazuje stronie odpowiedzi 429, więc powód trafia do niej w ramce zamknięcia.
        await ws.accept()
        await ws.close(NO_ACCESS, error.message)
        return
    except AppError as error:
        await ws.send_denial_response(error_response(error))
        return
    try:
        await ws.accept()
        try:
            room, tab = rooms.join(poll_id, user)
        except AppError as error:  # coś zmieniło się w trakcie łączenia
            await ws.close(NO_ACCESS, error.message)
            return

        async def watch() -> None:
            await sessions.wait_for_end(session)
            tab.close((SESSION_ENDED, "Sesja wygasła."))

        try:
            await race(_read(ws, rooms, room, tab), tab.write(ws.send_text), watch())
            if tab.reason:
                await ws.close(*tab.reason)
        finally:
            rooms.part(room, tab)
    except WebSocketDisconnect:
        pass
    finally:
        rooms.dismiss(user.id)


async def _read(ws: WebSocket, rooms: Rooms, room: Room, tab: Tab) -> None:
    while True:
        frame = await ws.receive()
        if frame["type"] == "websocket.disconnect":
            return
        try:
            message = ClientMessage.model_validate_json(frame.get("text") or frame.get("bytes") or b"")
        except ValidationError:
            tab.close((BAD_MESSAGE, "Nieprawidłowa wiadomość."))
            return
        try:
            match message.type:
                case "ping":
                    tab.send(ServerPong(client_time=message.client_time, server_time=now_ms()))
                case "ready":
                    rooms.set_ready(room, tab.user, message.ready)
                case "chat":
                    rooms.say(room, tab.user, message.body)
                case _:
                    raise Invalid("Nieznany rodzaj wiadomości.")
        except Exception as error:
            shown = public(error)
            tab.send(ServerError(code=shown.code, message=shown.message))
