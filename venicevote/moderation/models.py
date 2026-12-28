"""Zgłoszenia treści, decyzje i uzasadnienia dla autorów.

Pola z ograniczoną listą wartości są w danych wejściowych zwykłym tekstem: sprawdza je logika, która odpowiada
zrozumiałym komunikatem.
"""

from typing import Literal

from venicevote.core.model import Model

type ReportCategory = Literal["hate", "threats", "privacy", "sexual", "minors", "spam", "other"]
type ReportDecision = Literal["upheld", "rejected"]


class ReportInput(Model):
    category: str
    reason: str
    location: str | None = None
    poll_id: str | None = None
    message_id: str | None = None
    name: str | None = None
    email: str | None = None
    good_faith: bool


class ReportReceipt(Model):
    number: int


class Report(Model):
    number: int
    category: ReportCategory
    reason: str
    location: str
    content: str
    has_target: bool
    whole_poll: bool
    author: str
    name: str
    email: str
    created_at: int
    decision: ReportDecision | None = None
    statement: str
    decided_at: int | None = None
    removed: bool


class DecisionInput(Model):
    decision: str
    statement: str


class Removal(Model):
    number: int
    content: str
    message: bool
    statement: str
    decided_at: int
