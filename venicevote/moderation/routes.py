"""Zgłaszanie treści, decyzje administratora i uzasadnienia dla autorów."""

from typing import Annotated

from fastapi import APIRouter, Depends, Path

from venicevote.accounts.access import ADMIN, Me
from venicevote.moderation.models import DecisionInput, Removal, Report, ReportInput, ReportReceipt
from venicevote.moderation.service import Moderation
from venicevote.web.routing import Route, provided

router = APIRouter(prefix="/api", route_class=Route)

type ModerationSvc = Annotated[Moderation, Depends(provided(Moderation))]
type Number = Annotated[int, Path(ge=0, lt=1 << 63)]


@router.post("/reports", status_code=201)
async def create_report(data: ReportInput, moderation: ModerationSvc) -> ReportReceipt:
    return ReportReceipt(number=moderation.submit(data))


@router.get("/reports", dependencies=ADMIN)
async def list_reports(moderation: ModerationSvc) -> list[Report]:
    return moderation.reports()


@router.post("/reports/{number}/decision", status_code=204, dependencies=ADMIN)
async def decide(number: Number, data: DecisionInput, moderation: ModerationSvc) -> None:
    moderation.decide(number, data)


@router.get("/removals")
async def removals(moderation: ModerationSvc, me: Me) -> list[Removal]:
    return moderation.removals(me.id)


@router.delete("/removals/{number}", status_code=204)
async def dismiss(number: Number, moderation: ModerationSvc, me: Me) -> None:
    moderation.dismiss(me.id, number)
