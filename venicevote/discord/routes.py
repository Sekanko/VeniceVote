"""Podłączanie serwerów Discorda i wysyłanie wyniku na życzenie."""

import logging
from typing import Annotated
from urllib.parse import urlencode

from fastapi import APIRouter, Depends
from fastapi.responses import RedirectResponse, Response

from venicevote.accounts.access import Me
from venicevote.core.errors import AppError
from venicevote.discord.announcements import Announcements
from venicevote.discord.connections import Connections
from venicevote.discord.models import AnnounceInput, ChannelInput, DiscordInfo
from venicevote.polls.access import view
from venicevote.polls.models import Poll
from venicevote.web.routing import Route, provided

log = logging.getLogger(__name__)

router = APIRouter(prefix="/api", route_class=Route)

type ConnectionsSvc = Annotated[Connections, Depends(provided(Connections))]
type AnnouncementsSvc = Annotated[Announcements, Depends(provided(Announcements))]


@router.get("/discord")
async def discord(connections: ConnectionsSvc, me: Me) -> DiscordInfo:
    return await connections.info(me.id)


@router.get("/discord/connect")
async def discord_connect(connections: ConnectionsSvc, me: Me) -> Response:
    if not connections.enabled:
        return _to_discord("error", "disabled")
    return RedirectResponse(connections.connect_url(me.id), 302)


@router.get("/discord/callback")
async def discord_callback(
    connections: ConnectionsSvc, me: Me, state: str = "", code: str = "", error: str = ""
) -> Response:
    if not connections.valid_state(me.id, state):
        return _to_discord("error", "expired")
    if error:
        if error != "access_denied":
            log.warning("Discord odmówił dodania bota: %s", error)
        return _to_discord("error", error if error == "access_denied" else "failed")
    try:
        guild_id = await connections.link(me.id, code)
    except (AppError, ValueError) as problem:
        log.error("podłączenie serwera Discorda: %r", problem)
        return _to_discord("error", "failed")
    return _to_discord("added", guild_id)


def _to_discord(key: str, value: str) -> Response:
    return RedirectResponse(f"/discord?{urlencode({key: value})}", 302)


@router.put("/discord/{guild_id}", status_code=204)
async def set_channel(guild_id: str, data: ChannelInput, connections: ConnectionsSvc, me: Me) -> None:
    await connections.set_channel(me.id, guild_id, data.channel_id)


@router.delete("/discord/{guild_id}", status_code=204)
async def disconnect(guild_id: str, connections: ConnectionsSvc, me: Me) -> None:
    connections.disconnect(me.id, guild_id)


@router.post("/discord/{guild_id}/test", status_code=204)
async def test_channel(guild_id: str, connections: ConnectionsSvc, me: Me) -> None:
    await connections.test(me.id, guild_id)


@router.post("/polls/{poll_id}/discord")
async def announce(poll_id: str, data: AnnounceInput, announcements: AnnouncementsSvc, me: Me) -> Poll:
    return view(await announcements.send(me.id, poll_id, data), me.id)
