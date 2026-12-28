"""Trasy szablonów."""

from typing import Annotated

from fastapi import APIRouter, Depends

from venicevote.accounts.access import Me
from venicevote.templates.models import Template, TemplateInput
from venicevote.templates.service import Templates
from venicevote.web.routing import Route, provided

router = APIRouter(prefix="/api", route_class=Route)

type TemplatesSvc = Annotated[Templates, Depends(provided(Templates))]


@router.get("/templates")
async def list_templates(templates: TemplatesSvc, me: Me) -> list[Template]:
    return templates.all(me.id)


@router.post("/templates", status_code=201)
async def create_template(data: TemplateInput, templates: TemplatesSvc, me: Me) -> Template:
    return templates.create(me.id, data)


@router.get("/templates/{template_id}")
async def get_template(template_id: str, templates: TemplatesSvc, me: Me) -> Template:
    return templates.get(me.id, template_id)


@router.put("/templates/{template_id}")
async def update_template(template_id: str, data: TemplateInput, templates: TemplatesSvc, me: Me) -> Template:
    return templates.update(me.id, template_id, data)


@router.delete("/templates/{template_id}", status_code=204)
async def delete_template(template_id: str, templates: TemplatesSvc, me: Me) -> None:
    templates.delete(me.id, template_id)
