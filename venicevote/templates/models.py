"""Szablony ankiet."""

from venicevote.accounts.models import User
from venicevote.core.model import Model
from venicevote.polls.models import PollInput


class TemplateInput(Model):
    name: str
    config: PollInput


class Template(Model):
    id: str
    name: str
    config: PollInput
    participants: list[User]
    created_at: int
