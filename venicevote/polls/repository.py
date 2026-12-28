"""Zapytania o ankiety. Tylko baza: kto co może, sprawdzają usługi."""

import json
from collections import defaultdict

from venicevote.accounts.users import USER, find_users, user_of
from venicevote.core.clock import now_ms
from venicevote.core.errors import Invalid, NotFound
from venicevote.core.ids import new_id
from venicevote.database.store import Store
from venicevote.polls.channels import Announcement
from venicevote.polls.models import (
    Participant,
    Poll,
    PollDiscord,
    PollInput,
    PollOption,
    PollStatus,
    Slice,
    Spin,
    VoteRule,
)


class PollRepository:
    def __init__(self, store: Store) -> None:
        self._store = store
        self.tx = store.tx

    # Odczyt

    def load(self, poll_id: str) -> Poll:
        """Cała ankieta, ze wszystkimi głosami i bez sprawdzania dostępu. Przed wysłaniem komukolwiek użyj view."""
        store = self._store
        row = store.one(
            f"SELECT polls.*, {USER} FROM polls JOIN users ON users.id = polls.owner_id WHERE polls.id = ?",
            (poll_id,),
        )
        if row is None:
            raise NotFound
        votes: dict[str, list[str]] = defaultdict(list)
        for choice in store.all("SELECT user_id, option_id FROM vote_choices WHERE poll_id = ?", (poll_id,)):
            votes[choice["user_id"]].append(choice["option_id"])
        participants = [
            Participant(
                user=user_of(p),
                vote_rule=VoteRule.model_validate_json(p["vote_rule"]) if p["vote_rule"] else None,
                has_voted=p["voted_at"] is not None,
                option_ids=votes[p["user_id"]] if p["voted_at"] is not None else None,
            )
            for p in store.all(
                f"""SELECT p.vote_rule, p.voted_at, {USER} FROM poll_participants p JOIN users ON users.id = p.user_id
                    WHERE p.poll_id = ? ORDER BY p.position""",
                (poll_id,),
            )
        ]
        declined = store.all(
            f"""SELECT {USER} FROM poll_declines d JOIN users ON users.id = d.user_id
                WHERE d.poll_id = ? AND NOT EXISTS (
                    SELECT 1 FROM poll_participants p WHERE p.poll_id = d.poll_id AND p.user_id = d.user_id
                ) ORDER BY users.search_name""",
            (poll_id,),
        )
        observers = store.all(
            f"""SELECT {USER} FROM poll_observers o JOIN users ON users.id = o.user_id
                WHERE o.poll_id = ? ORDER BY users.search_name""",
            (poll_id,),
        )
        options = store.all("SELECT * FROM poll_options WHERE poll_id = ? ORDER BY position", (poll_id,))
        discord = self._discord(poll_id)
        return Poll(
            id=row["id"],
            title=row["title"],
            status=row["status"],
            owner=user_of(row),
            created_at=row["created_at"],
            options=[
                PollOption(
                    id=o["id"],
                    label=o["label"],
                    kind=o["kind"],
                    percent=o["percent"] if o["kind"] == "special" else None,
                )
                for o in options
            ],
            vote_rule=VoteRule.model_validate_json(row["vote_rule"]),
            participants=participants,
            observers=[user_of(o) for o in observers],
            eligible_count=len(participants) + len(declined),
            public=bool(row["public"]),
            entries_open=bool(row["entries_open"]),
            invite_token=row["invite_token"],
            declined=[user_of(d) for d in declined] or None,
            result_on_discord=discord is not None,
            discord=discord,
            spin=self._spin(poll_id),
        )

    def _discord(self, poll_id: str) -> PollDiscord | None:
        row = self._store.one("SELECT * FROM poll_announcements WHERE poll_id = ?", (poll_id,))
        if row is None:
            return None
        return PollDiscord(
            guild_id=row["guild_id"],
            guild_name=row["guild_name"],
            channel_id=row["channel_id"],
            channel_name=row["channel_name"],
            auto=bool(row["auto"]),
            message=row["message"],
            sent_at=row["sent_at"],
            problem=row["problem"] or None,
        )

    def _spin(self, poll_id: str) -> Spin | None:
        row = self._store.one("SELECT * FROM spins WHERE poll_id = ?", (poll_id,))
        if row is None:
            return None
        return Spin(
            slices=[Slice.model_validate(part) for part in json.loads(row["slices"])],
            winner_option_id=row["winner_option_id"],
            target_angle=row["target_angle"],
            start_at=row["start_at"],
            duration_ms=row["duration_ms"],
        )

    def id_of_invite(self, token: str) -> str:
        row = self._store.one("SELECT id FROM polls WHERE invite_token = ?", (token,))
        if row is None:
            raise NotFound
        poll_id: str = row["id"]
        return poll_id

    def has_account(self, user_id: str) -> bool:
        return bool(find_users(self._store, [user_id]))

    def created_since(self, owner_id: str, since: int) -> int:
        return self._store.count("SELECT count(*) FROM polls WHERE owner_id = ? AND created_at > ?", (owner_id, since))

    # Ankieta

    def create(self, owner_id: str, data: PollInput, announcement: Announcement | None, invite: str) -> str:
        poll_id = new_id()
        self._store.run(
            """INSERT INTO polls (id, owner_id, title, vote_rule, public, invite_token, status, created_at)
               VALUES (?, ?, ?, ?, ?, ?, 'voting', ?)""",
            (poll_id, owner_id, data.title, data.vote_rule.json_text(), data.public, invite, now_ms()),
        )
        self._add_content(poll_id, data, announcement)
        return poll_id

    def replace(self, poll_id: str, data: PollInput, announcement: Announcement | None, invite: str | None) -> None:
        self._store.run(
            "UPDATE polls SET title = ?, vote_rule = ?, public = ?, invite_token = ? WHERE id = ?",
            (data.title, data.vote_rule.json_text(), data.public, invite, poll_id),
        )
        for table in ("poll_options", "poll_participants", "poll_announcements"):
            self._store.run(f"DELETE FROM {table} WHERE poll_id = ?", (poll_id,))
        self._add_content(poll_id, data, announcement)
        self._drop_voting_observers(poll_id)

    def _add_content(self, poll_id: str, data: PollInput, announcement: Announcement | None) -> None:
        for position, option in enumerate(data.options):
            self._store.run(
                "INSERT INTO poll_options (id, poll_id, position, label, kind, percent) VALUES (?, ?, ?, ?, ?, ?)",
                (new_id(), poll_id, position, option.label, option.kind, option.percent or 0),
            )
        people = data.participants
        if len(find_users(self._store, [p.user_id for p in people])) != len(people):
            raise Invalid("Jedna z przypisanych osób nie ma już konta.")
        for position, person in enumerate(people):
            self._store.run(
                "INSERT INTO poll_participants (poll_id, user_id, position, vote_rule) VALUES (?, ?, ?, ?)",
                (poll_id, person.user_id, position, person.vote_rule and person.vote_rule.json_text()),
            )
        if announcement is not None:
            a = announcement
            self._store.run(
                """INSERT INTO poll_announcements
                       (poll_id, guild_id, guild_name, channel_id, channel_name, auto, message)
                   VALUES (?, ?, ?, ?, ?, ?, ?)""",
                (poll_id, a.guild_id, a.guild_name, a.channel_id, a.channel_name, a.auto, a.message),
            )

    def set_status(self, poll_id: str, status: PollStatus) -> None:
        self._store.run("UPDATE polls SET status = ? WHERE id = ?", (status, poll_id))

    def set_entries(self, poll_id: str, is_open: bool) -> None:
        self._store.run("UPDATE polls SET entries_open = ? WHERE id = ?", (is_open, poll_id))

    # Osoby

    def add_participant(self, poll_id: str, user_id: str) -> None:
        self._store.run(
            """INSERT INTO poll_participants (poll_id, user_id, position)
               SELECT :poll, :user, coalesce(max(position), -1) + 1 FROM poll_participants WHERE poll_id = :poll""",
            {"poll": poll_id, "user": user_id},
        )
        self._drop_voting_observers(poll_id)

    def remove_participant(self, poll_id: str, user_id: str) -> None:
        self._store.run("DELETE FROM poll_participants WHERE poll_id = ? AND user_id = ?", (poll_id, user_id))

    def add_observer(self, poll_id: str, user_id: str) -> None:
        self._store.run("INSERT INTO poll_observers (poll_id, user_id) VALUES (?, ?)", (poll_id, user_id))

    def _drop_voting_observers(self, poll_id: str) -> None:
        """Kto głosuje, przestaje być obserwatorem."""
        self._store.run(
            """DELETE FROM poll_observers WHERE poll_id = :poll
               AND user_id IN (SELECT user_id FROM poll_participants WHERE poll_id = :poll)""",
            {"poll": poll_id},
        )

    def add_decline(self, poll_id: str, user_id: str) -> None:
        self._store.run(
            "INSERT INTO poll_declines (poll_id, user_id) VALUES (?, ?) ON CONFLICT DO NOTHING", (poll_id, user_id)
        )

    def remove_decline(self, poll_id: str, user_id: str) -> None:
        self._store.run("DELETE FROM poll_declines WHERE poll_id = ? AND user_id = ?", (poll_id, user_id))

    # Głosy i wynik

    def add_ballot(self, poll_id: str, user_id: str, option_ids: list[str]) -> None:
        for option_id in option_ids:
            self._store.run(
                "INSERT INTO vote_choices (poll_id, user_id, option_id) VALUES (?, ?, ?)",
                (poll_id, user_id, option_id),
            )
        self._store.run(
            "UPDATE poll_participants SET voted_at = ? WHERE poll_id = ? AND user_id = ?",
            (now_ms(), poll_id, user_id),
        )

    def add_spin(self, poll_id: str, spin: Spin) -> None:
        winner = next(part.label for part in spin.slices if part.option_id == spin.winner_option_id)
        self._store.run(
            """INSERT INTO spins (poll_id, slices, winner_option_id, winner_label, target_angle, start_at, duration_ms)
               VALUES (?, ?, ?, ?, ?, ?, ?)""",
            (
                poll_id,
                json.dumps([part.model_dump() for part in spin.slices], ensure_ascii=False),
                spin.winner_option_id,
                winner,
                spin.target_angle,
                spin.start_at,
                spin.duration_ms,
            ),
        )
