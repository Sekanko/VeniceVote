"""Ankiety: dane od klientów i to, co im odsyłamy."""

from typing import Literal

from venicevote.accounts.models import User
from venicevote.core.model import Model

type OptionKind = Literal["basic", "special"]
type PollStatus = Literal["voting", "closed", "finished", "cancelled"]


class VoteRule(Model):
    counts: list[int]
    all: bool


class OptionInput(Model):
    label: str
    kind: str
    percent: int | None = None


class ParticipantInput(Model):
    user_id: str
    vote_rule: VoteRule | None = None


class DiscordTarget(Model):
    guild_id: str
    channel_id: str
    auto: bool
    message: str = ""


class PollInput(Model):
    title: str
    options: list[OptionInput]
    vote_rule: VoteRule
    participants: list[ParticipantInput]
    public: bool = False
    discord: DiscordTarget | None = None


class InviteInput(Model):
    user_id: str


class EntriesInput(Model):
    open: bool


class VoteInput(Model):
    option_ids: list[str]


class PollOption(Model):
    id: str
    label: str
    kind: OptionKind
    percent: int | None = None


class Participant(Model):
    user: User
    vote_rule: VoteRule | None = None
    has_voted: bool
    option_ids: list[str] | None = None


class Slice(Model):
    option_id: str
    label: str
    kind: OptionKind
    weight: float


class Spin(Model):
    slices: list[Slice]
    winner_option_id: str
    target_angle: float
    start_at: int
    duration_ms: int


class PollDiscord(Model):
    guild_id: str
    guild_name: str
    channel_id: str
    channel_name: str
    auto: bool
    message: str
    sent_at: int | None = None
    problem: str | None = None


class Poll(Model):
    id: str
    title: str
    status: PollStatus
    owner: User
    created_at: int
    options: list[PollOption]
    vote_rule: VoteRule
    participants: list[Participant]
    observers: list[User]
    eligible_count: int
    public: bool
    entries_open: bool
    invite_token: str | None = None
    declined: list[User] | None = None
    result_on_discord: bool = False
    discord: PollDiscord | None = None
    spin: Spin | None = None


class PollSummary(Model):
    id: str
    title: str
    status: PollStatus
    owner: User
    created_at: int
    participant_count: int
    eligible_count: int
    vote_count: int
    has_voted: bool
    observing: bool
    public: bool
    winner: str | None = None


class PollPage(Model):
    items: list[PollSummary]
    next_before: str | None = None
