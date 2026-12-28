"""Treść wiadomości z wynikiem."""

import re

from venicevote.polls.models import Poll

# Gotowa wiadomość, gdy właściciel nie napisał własnej.
DEFAULT_MESSAGE = "🎡 **{pytanie}**\nWygrywa: **{wynik}** ({udział})\nFrekwencja: {frekwencja}"
MAX_SHARES = 10  # tyle opcji wymienia {koło}; dłuższa lista nie zmieściłaby się w wiadomości


def render(message: str, poll: Poll, link: str) -> str:
    """Wstawia w treść dane zakończonej ankiety. Pusta treść oznacza gotową wiadomość."""
    assert poll.spin is not None
    slices = sorted(poll.spin.slices, key=lambda s: -s.weight)
    winner = next(s for s in slices if s.option_id == poll.spin.winner_option_id)
    shares = [f"{_plain(s.label)} {_share(s.weight)}" for s in slices[:MAX_SHARES]]
    if len(slices) > MAX_SHARES:
        shares.append(f"i jeszcze {len(slices) - MAX_SHARES}")
    voted = sum(p.has_voted for p in poll.participants)
    turnout = voted / poll.eligible_count if poll.eligible_count else 0.0
    values = {
        "{pytanie}": _plain(poll.title),
        "{wynik}": _plain(winner.label),
        "{udział}": _share(winner.weight),
        "{frekwencja}": f"{_share(turnout)} ({voted} z {poll.eligible_count} uprawnionych)",
        "{koło}": ", ".join(shares),
        "{link}": link,
    }
    # Jedno przejście: nazwa opcji „{link}” zostanie zwykłym tekstem.
    return re.sub(
        "|".join(map(re.escape, values)), lambda m: values[m[0]], message.strip() and message or DEFAULT_MESSAGE
    )


def _share(weight: float) -> str:
    """Zapisuje udział tak samo jak strona, np. „37,5%”."""
    return f"{weight * 100:.1f}".removesuffix(".0").replace(".", ",") + "%"


def _plain(text: str) -> str:
    """Odbiera znaczenie znakom formatowania, żeby tytuł i nazwy opcji wyglądały jak na stronie."""
    return re.sub(r"[\\*_~`|<>\[\]()#\-+@:]", r"\\\g<0>", " ".join(text.split()))
