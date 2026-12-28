"""Limity wiadomości, które czekają na jedną kartę."""

import asyncio

from venicevote.accounts.models import User
from venicevote.rooms.tab import HARD_ALL_PENDING, MAX_ALL_PENDING, MAX_PENDING, OUTBOX, Backlog, Tab


def tab(everyone: Backlog) -> Tab:
    return Tab(User(id="x", name="X"), everyone)


def test_card_that_falls_behind_is_dropped() -> None:
    everyone = Backlog()
    card = tab(everyone)
    card.enqueue("stan", MAX_PENDING + 1)  # stan pokoju wchodzi zawsze, choćby był wielki
    assert not card.closed
    card.enqueue("x", 1)
    assert card.closed and everyone.pending == MAX_PENDING + 1
    card.forget()
    assert everyone.pending == 0


def test_card_with_too_many_messages_is_dropped() -> None:
    card = tab(Backlog())
    for _ in range(OUTBOX):
        card.enqueue("x", 1)
    assert not card.closed
    card.enqueue("x", 1)
    assert card.closed


def test_shared_limit_drops_only_those_behind() -> None:
    everyone = Backlog()
    slow, quick, late = tab(everyone), tab(everyone), tab(everyone)
    slow.enqueue("x", 1)
    everyone.pending += MAX_ALL_PENDING
    quick.enqueue("x", 1)
    slow.enqueue("x", 1)
    assert (quick.closed, slow.closed) == (False, True)
    everyone.pending += HARD_ALL_PENDING - MAX_ALL_PENDING
    late.enqueue("x", 1)
    assert late.closed


def test_sent_messages_leave_the_account() -> None:
    async def scenario() -> None:
        everyone, sent = Backlog(), []
        card = tab(everyone)
        for i in range(10):
            card.enqueue(str(i), 1)

        async def send(text: str) -> None:
            sent.append(text)

        writing = asyncio.create_task(card.write(send))
        await asyncio.sleep(0)
        assert (everyone.pending, sent) == (0, [str(i) for i in range(10)])
        card.close()
        await writing

    asyncio.run(scenario())
