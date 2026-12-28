"""Kto co widzi i kto co może. Same pytania o gotową ankietę, bez bazy."""

from venicevote.polls.models import Participant, Poll


def voter(poll: Poll, user_id: str) -> Participant | None:
    return next((p for p in poll.participants if p.user.id == user_id), None)


def watches(poll: Poll, user_id: str) -> bool:
    """Ta osoba nie głosuje, ale widzi ankietę razem z oddanymi głosami."""
    if voter(poll, user_id):
        return False
    return poll.owner.id == user_id or any(user.id == user_id for user in poll.observers)


def must_vote_first(poll: Poll, user_id: str) -> bool:
    """Osoba przypisana, która jeszcze może zagłosować, nie zobaczy cudzych głosów ani pokoju."""
    me = voter(poll, user_id)
    return poll.status == "voting" and me is not None and not me.has_voted


def view(poll: Poll, user_id: str) -> Poll:
    """Ankieta oczami konkretnej osoby. Bez tego nie wolno jej nikomu wysłać."""
    hidden: dict[str, object] = {}
    if poll.owner.id != user_id:
        hidden |= {"declined": None, "discord": None}
        if not poll.public:  # do prywatnej zaprasza tylko właściciel
            hidden["invite_token"] = None
    if must_vote_first(poll, user_id):
        hidden["participants"] = [p.model_copy(update={"option_ids": None}) for p in poll.participants]
    return poll.model_copy(update=hidden)


def joinable(poll: Poll) -> bool:
    """Do prywatnej ankiety potrzeba jeszcze linku z zaproszeniem."""
    return poll.entries_open and poll.status == "voting"


def any_votes(poll: Poll) -> bool:
    return any(p.has_voted for p in poll.participants)
