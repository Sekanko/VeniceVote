"""Tu SekankoAuth zgłasza usunięte konta."""

import asyncio
import logging
from typing import Annotated

from fastapi import APIRouter, Depends, Request
from fastapi.responses import Response

from venicevote.accounts.oidc import SekankoAuth
from venicevote.accounts.sessions import OUTAGE
from venicevote.database.store import Store
from venicevote.erasure.eraser import Eraser
from venicevote.erasure.notification import verify
from venicevote.polls.events import PollEvents
from venicevote.web.routing import Route, provided

log = logging.getLogger(__name__)

router = APIRouter(prefix="/api", route_class=Route)


@router.post("/auth/account-deleted")
async def account_deleted(
    request: Request,
    auth: Annotated[SekankoAuth, Depends(provided(SekankoAuth))],
    eraser: Annotated[Eraser, Depends(provided(Eraser))],
    events: Annotated[PollEvents, Depends(provided(PollEvents))],
    store: Annotated[Store, Depends(provided(Store))],
) -> Response:
    token = (await request.body()).decode("ascii", "replace").strip()
    try:
        subject, jti = await verify(auth, token)
    except OUTAGE as error:
        log.warning("odrzucone powiadomienie o usunięciu konta: %r", error)
        return Response(status_code=400)
    for poll_id in eraser.erase(subject, jti):  # błąd zapisu to 500, a wtedy SekankoAuth ponowi
        events.changed.send(poll_id)
    await asyncio.to_thread(store.truncate_wal)
    return Response(status_code=202)
