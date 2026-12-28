"""Trasy ankiet. Każdą odpowiedź przepuszczamy przez view, żeby nikt nie zobaczył cudzych głosów za wcześnie."""

from typing import Annotated

from fastapi import APIRouter, Depends

from venicevote.accounts.access import Me
from venicevote.polls.access import view
from venicevote.polls.draws import Draws
from venicevote.polls.listing import PollLists
from venicevote.polls.management import PollManagement
from venicevote.polls.models import EntriesInput, InviteInput, Poll, PollInput, PollPage, VoteInput
from venicevote.polls.service import Polls
from venicevote.polls.voting import Voting
from venicevote.web.routing import Route, provided

router = APIRouter(prefix="/api", route_class=Route)

type PollsSvc = Annotated[Polls, Depends(provided(Polls))]
type ListsSvc = Annotated[PollLists, Depends(provided(PollLists))]
type ManagementSvc = Annotated[PollManagement, Depends(provided(PollManagement))]
type VotingSvc = Annotated[Voting, Depends(provided(Voting))]
type DrawsSvc = Annotated[Draws, Depends(provided(Draws))]


@router.get("/polls")
async def list_polls(scope: str, lists: ListsSvc, me: Me, active: bool = False, before: str | None = None) -> PollPage:
    return lists.page(me.id, scope, active, before)


@router.post("/polls", status_code=201)
async def create_poll(data: PollInput, management: ManagementSvc, me: Me) -> Poll:
    return view(await management.create(me.id, data), me.id)


@router.get("/polls/{poll_id}")
async def get_poll(poll_id: str, polls: PollsSvc, me: Me) -> Poll:
    return view(polls.get(me.id, poll_id), me.id)


@router.put("/polls/{poll_id}")
async def update_poll(poll_id: str, data: PollInput, management: ManagementSvc, me: Me) -> Poll:
    return view(await management.update(me.id, poll_id, data), me.id)


@router.post("/polls/{poll_id}/vote")
async def vote(poll_id: str, data: VoteInput, voting: VotingSvc, me: Me) -> Poll:
    return view(voting.vote(me, poll_id, data.option_ids), me.id)


@router.post("/polls/{poll_id}/join")
async def join(poll_id: str, voting: VotingSvc, me: Me) -> Poll:
    return view(voting.join(me.id, poll_id), me.id)


@router.post("/polls/{poll_id}/observe")
async def observe(poll_id: str, voting: VotingSvc, me: Me) -> Poll:
    return view(voting.observe(me.id, poll_id), me.id)


@router.post("/polls/{poll_id}/decline", status_code=204)
async def decline(poll_id: str, voting: VotingSvc, me: Me) -> None:
    voting.decline(me.id, poll_id)


@router.post("/polls/{poll_id}/participants")
async def invite(poll_id: str, data: InviteInput, management: ManagementSvc, me: Me) -> Poll:
    return view(management.invite(me.id, poll_id, data.user_id), me.id)


@router.post("/invites/{token}")
async def accept_invite(token: str, voting: VotingSvc, me: Me) -> Poll:
    return view(voting.accept_invite(me.id, token), me.id)


@router.put("/polls/{poll_id}/entries")
async def set_entries(poll_id: str, data: EntriesInput, management: ManagementSvc, me: Me) -> Poll:
    return view(management.set_entries(me.id, poll_id, data.open), me.id)


@router.post("/polls/{poll_id}/close")
async def close(poll_id: str, management: ManagementSvc, me: Me) -> Poll:
    return view(management.close(me.id, poll_id), me.id)


@router.post("/polls/{poll_id}/spin")
async def spin(poll_id: str, draws: DrawsSvc, me: Me) -> Poll:
    return view(draws.spin(me.id, poll_id), me.id)


@router.post("/polls/{poll_id}/cancel")
async def cancel(poll_id: str, management: ManagementSvc, me: Me) -> Poll:
    return view(management.cancel(me.id, poll_id), me.id)
