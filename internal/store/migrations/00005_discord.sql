-- +goose Up
-- Serwery Discorda, do których ta osoba dodała bota. Potwierdza to sam Discord przy dodawaniu.
CREATE TABLE discord_guilds (
    user_id    TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    guild_id   TEXT NOT NULL,
    name       TEXT NOT NULL,
    channel_id TEXT NOT NULL DEFAULT '', -- domyślny kanał; pusty = jeszcze nie wybrano
    PRIMARY KEY (user_id, guild_id)
) STRICT;

-- Dokąd i jak trafia wynik ankiety.
CREATE TABLE poll_announcements (
    poll_id      TEXT PRIMARY KEY REFERENCES polls (id) ON DELETE CASCADE,
    guild_id     TEXT NOT NULL,
    guild_name   TEXT NOT NULL,
    channel_id   TEXT NOT NULL,
    channel_name TEXT NOT NULL,
    auto         INTEGER NOT NULL,            -- 1 = wyślij samo, gdy koło stanie
    message      TEXT NOT NULL,               -- pusta = gotowa wiadomość
    sent_at      INTEGER,
    problem      TEXT NOT NULL DEFAULT '',    -- dlaczego ostatnia próba się nie udała
    attempts     INTEGER NOT NULL DEFAULT 0,  -- próby automatyczne
    next_try_at  INTEGER NOT NULL DEFAULT 0
) STRICT;
CREATE INDEX poll_announcements_waiting ON poll_announcements (poll_id) WHERE auto = 1 AND sent_at IS NULL;

-- +goose Down
DROP TABLE poll_announcements;
DROP TABLE discord_guilds;
