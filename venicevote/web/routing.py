"""Części, z których budują trasy wszystkie pakiety."""

from collections.abc import Callable
from typing import Any

from fastapi.routing import APIRoute
from starlette.requests import HTTPConnection


class Route(APIRoute):
    """Pomija w odpowiedziach pola bez wartości, zgodnie z kontraktem."""

    def __init__(self, *args: Any, **kwargs: Any) -> None:
        super().__init__(*args, **{**kwargs, "response_model_exclude_none": True})


def provided[T](kind: type[T]) -> Callable[[HTTPConnection], T]:
    """Zależność FastAPI: usługa tej klasy z container.py, np. Depends(provided(Templates))."""

    def get(conn: HTTPConnection) -> T:
        service: T = conn.app.state.services.get(kind)
        return service

    return get
