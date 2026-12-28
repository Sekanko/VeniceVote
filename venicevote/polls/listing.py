"""Listy ankiet: własne, przypisane i publiczne."""

from venicevote.accounts.users import USER, user_of
from venicevote.core.clock import now_ms
from venicevote.core.errors import Invalid
from venicevote.database.store import Store
from venicevote.polls.models import PollPage, PollSummary

PAGE_SIZE = 30
AFTER_ALL = "~"  # większe od każdego UUID: początek listy


class PollLists:
    def __init__(self, store: Store) -> None:
        self._store = store

    def page(self, user_id: str, scope: str, active: bool, before: str | None) -> PollPage:
        where = {
            "owned": "polls.owner_id = :me",
            "assigned": """polls.id IN (SELECT poll_id FROM poll_participants WHERE user_id = :me
                                        UNION SELECT poll_id FROM poll_observers WHERE user_id = :me)""",
            "public": """polls.public = 1 AND polls.status = 'voting' AND polls.entries_open = 1
                         AND polls.owner_id <> :me
                         AND NOT EXISTS (SELECT 1 FROM poll_participants p
                                         WHERE p.poll_id = polls.id AND p.user_id = :me)
                         AND NOT EXISTS (SELECT 1 FROM poll_observers o
                                         WHERE o.poll_id = polls.id AND o.user_id = :me)""",
        }.get(scope)
        if where is None:
            raise Invalid("Nieznany zakres listy.")
        if active:
            where += " AND polls.status IN ('voting', 'closed')"
        rows = self._store.all(
            f"""
            SELECT polls.*, {USER},
                   (SELECT count(*) FROM poll_participants p WHERE p.poll_id = polls.id) AS participant_count,
                   (SELECT count(*) FROM poll_eligible e WHERE e.poll_id = polls.id) AS eligible_count,
                   (SELECT count(*) FROM poll_participants p
                    WHERE p.poll_id = polls.id AND p.voted_at IS NOT NULL) AS vote_count,
                   EXISTS (SELECT 1 FROM poll_participants p
                           WHERE p.poll_id = polls.id AND p.user_id = :me AND p.voted_at IS NOT NULL) AS has_voted,
                   EXISTS (SELECT 1 FROM poll_observers o
                           WHERE o.poll_id = polls.id AND o.user_id = :me) AS observing,
                   CASE WHEN spins.start_at + spins.duration_ms <= :now THEN spins.winner_label END AS winner
            FROM polls JOIN users ON users.id = polls.owner_id LEFT JOIN spins ON spins.poll_id = polls.id
            WHERE {where} AND polls.id < :before
            ORDER BY polls.id DESC LIMIT :limit
            """,
            {"me": user_id, "before": before or AFTER_ALL, "now": now_ms(), "limit": PAGE_SIZE + 1},
        )
        page = rows[:PAGE_SIZE]
        return PollPage(
            items=[
                PollSummary(
                    id=row["id"],
                    title=row["title"],
                    status=row["status"],
                    owner=user_of(row),
                    created_at=row["created_at"],
                    participant_count=row["participant_count"],
                    eligible_count=row["eligible_count"],
                    vote_count=row["vote_count"],
                    has_voted=bool(row["has_voted"]),
                    observing=bool(row["observing"]),
                    public=bool(row["public"]),
                    winner=row["winner"],
                )
                for row in page
            ],
            next_before=page[-1]["id"] if len(rows) > PAGE_SIZE else None,
        )
