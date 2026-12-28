"""Podłączone serwery Discorda i wysyłanie wyniku."""

from venicevote.core.model import Model


class AnnounceInput(Model):
    guild_id: str
    channel_id: str
    message: str


class ChannelInput(Model):
    channel_id: str


class DiscordChannel(Model):
    id: str
    name: str


class DiscordServer(Model):
    id: str
    name: str
    channel_id: str | None = None
    channels: list[DiscordChannel]
    problem: str | None = None


class DiscordInfo(Model):
    enabled: bool
    default_message: str
    servers: list[DiscordServer]
