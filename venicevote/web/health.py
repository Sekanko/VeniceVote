from fastapi import APIRouter

from venicevote.core.model import Model

router = APIRouter(prefix="/api")


class Health(Model):
    status: str


@router.get("/health")
async def health() -> Health:
    return Health(status="ok")
