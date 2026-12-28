from venicevote.database.store import Store


def add_user(store: Store, user_id: str) -> None:
    store.run(
        "INSERT INTO users (id, display_name, search_name) VALUES (?, ?, '')", (user_id, f"Tajna nazwa {user_id}")
    )
