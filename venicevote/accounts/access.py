"""Kto wysłał żądanie. Sesję sprawdziła wcześniej bramka z web/gate.py."""

from typing import Annotated

from fastapi import Depends
from starlette.requests import HTTPConnection

from venicevote.accounts.models import User
from venicevote.accounts.sessions import Session
from venicevote.core.errors import Forbidden


def get_session(conn: HTTPConnection) -> Session:
    session: Session = conn.state.session
    return session


type CurrentSession = Annotated[Session, Depends(get_session)]


def get_user(session: CurrentSession) -> User:
    return session.user


type Me = Annotated[User, Depends(get_user)]


def require_admin(session: CurrentSession) -> None:
    if not session.admin:
        raise Forbidden("not_admin", "Może to zrobić tylko administrator.")


ADMIN = [Depends(require_admin)]
