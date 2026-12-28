"""Szablony ankiet."""

import json
import sqlite3
from typing import Any

from venicevote.accounts.users import find_users
from venicevote.core.clock import now_ms
from venicevote.core.errors import Conflict, NotFound
from venicevote.core.ids import new_id
from venicevote.database.store import Store
from venicevote.polls.models import PollInput
from venicevote.polls.validation import normalize, text
from venicevote.templates.models import Template, TemplateInput

MAX_TEMPLATES = 100
MAX_NAME = 80


class Templates:
    def __init__(self, store: Store) -> None:
        self._store = store

    def all(self, owner_id: str) -> list[Template]:
        rows = self._store.all("SELECT * FROM templates WHERE owner_id = ? ORDER BY id DESC", (owner_id,))
        return [self._template(row) for row in rows]

    def get(self, owner_id: str, template_id: str) -> Template:
        row = self._store.one("SELECT * FROM templates WHERE id = ? AND owner_id = ?", (template_id, owner_id))
        if row is None:
            raise NotFound
        return self._template(row)

    def _template(self, row: sqlite3.Row) -> Template:
        """Odtwarza szablon bez osób, których konta już nie istnieją."""
        config: dict[str, Any] = json.loads(row["config"])
        users = find_users(self._store, [p["userId"] for p in config["participants"]])
        config["participants"] = [p for p in config["participants"] if p["userId"] in users]
        return Template(
            id=row["id"],
            name=row["name"],
            config=PollInput.model_validate(config),
            participants=[users[p["userId"]] for p in config["participants"]],
            created_at=row["created_at"],
        )

    def create(self, owner_id: str, data: TemplateInput) -> Template:
        name, config = _clean(data)
        template_id = new_id()
        with self._store.tx():
            if self._store.count("SELECT count(*) FROM templates WHERE owner_id = ?", (owner_id,)) >= MAX_TEMPLATES:
                raise Conflict("too_many_templates", f"Możesz mieć najwyżej {MAX_TEMPLATES} szablonów.")
            self._store.run(
                "INSERT INTO templates (id, owner_id, name, config, created_at) VALUES (?, ?, ?, ?, ?)",
                (template_id, owner_id, name, config, now_ms()),
            )
        return self.get(owner_id, template_id)

    def update(self, owner_id: str, template_id: str, data: TemplateInput) -> Template:
        name, config = _clean(data)
        changed = self._store.run(
            "UPDATE templates SET name = ?, config = ? WHERE id = ? AND owner_id = ?",
            (name, config, template_id, owner_id),
        )
        if not changed:
            raise NotFound
        return self.get(owner_id, template_id)

    def delete(self, owner_id: str, template_id: str) -> None:
        if not self._store.run("DELETE FROM templates WHERE id = ? AND owner_id = ?", (template_id, owner_id)):
            raise NotFound


def _clean(data: TemplateInput) -> tuple[str, str]:
    return text(data.name, "nazwa szablonu", MAX_NAME), normalize(data.config, template=True).json_text()
