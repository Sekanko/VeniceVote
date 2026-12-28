"""Osoby."""

from venicevote.core.model import Model


class User(Model):
    id: str
    name: str
    avatar_url: str | None = None
    deleted: bool | None = None
    admin: bool | None = None  # tylko w /api/me


class LogoutResult(Model):
    logout_url: str
