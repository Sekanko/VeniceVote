"""Sygnał dla kart, które pokazują listy ankiet."""

from typing import Literal

from venicevote.core.model import Model


class LiveNotice(Model):
    type: Literal["polls"] = "polls"
