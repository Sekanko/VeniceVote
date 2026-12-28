"""Połączenie WebSocket z sygnałami o zmianach na listach ankiet."""

import asyncio
from typing import Annotated

from fastapi import APIRouter, Depends, WebSocket, WebSocketDisconnect

from venicevote.accounts.access import CurrentSession
from venicevote.accounts.sessions import Sessions
from venicevote.core.errors import AppError
from venicevote.live.models import LiveNotice
from venicevote.live.service import Notices
from venicevote.web.responses import error_response
from venicevote.web.routing import provided
from venicevote.web.sockets import SESSION_ENDED, race

router = APIRouter(prefix="/api")

type NoticesSvc = Annotated[Notices, Depends(provided(Notices))]
type SessionsSvc = Annotated[Sessions, Depends(provided(Sessions))]


@router.websocket("/live")
async def live(ws: WebSocket, session: CurrentSession, notices: NoticesSvc, sessions: SessionsSvc) -> None:
    user_id = session.user_id
    try:
        listener = notices.listen(user_id)
    except AppError as error:
        await ws.send_denial_response(error_response(error))
        return

    async def announce() -> None:
        listener.set()  # coś mogło się zmienić, zanim karta zaczęła słuchać
        while True:
            await listener.wait()
            listener.clear()
            await ws.send_text(LiveNotice().json_text())
            await asyncio.sleep(notices.pause)

    async def watch() -> None:
        await sessions.wait_for_end(session)
        await ws.close(SESSION_ENDED, "Sesja wygasła.")

    try:
        await ws.accept()
        await race(ws.receive(), announce(), watch())  # klient tylko słucha
    except WebSocketDisconnect:
        pass
    finally:
        notices.unlisten(user_id, listener)
