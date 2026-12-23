-- +goose Up
-- Czasy to milisekundy od epoki. Id ankiet, wiadomości i szablonów to UUIDv7, więc sortują się po czasie.
CREATE TABLE users (
    id           TEXT PRIMARY KEY, -- `sub` z SekankoAuth albo losowe id „dawnego gracza”
    display_name TEXT NOT NULL,
    search_name  TEXT NOT NULL,    -- małe litery, liczone w Go: lower() w SQLite nie zna polskich znaków
    avatar_url   TEXT NOT NULL DEFAULT '',
    ghost        INTEGER NOT NULL DEFAULT 0 -- 1 = zanonimizowany po usunięciu konta
) STRICT;
CREATE INDEX users_search ON users (search_name) WHERE ghost = 0;

CREATE TABLE sessions (
    token_hash    BLOB PRIMARY KEY, -- SHA-256; sam token zna tylko klient
    user_id       TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    refresh_token BLOB NOT NULL,    -- AES-GCM
    id_token      BLOB NOT NULL,    -- AES-GCM; potrzebny do wylogowania w SekankoAuth
    checked_until INTEGER NOT NULL, -- do tej chwili konto uznajemy za aktywne bez pytania SekankoAuth
    expires_at    INTEGER NOT NULL
) STRICT;
CREATE INDEX sessions_user ON sessions (user_id);

CREATE TABLE polls (
    id         TEXT PRIMARY KEY,
    owner_id   TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    title      TEXT NOT NULL,
    vote_rule  TEXT NOT NULL, -- JSON {"counts":[1,3],"all":true}
    status     TEXT NOT NULL CHECK (status IN ('voting', 'closed', 'finished', 'cancelled')),
    created_at INTEGER NOT NULL
) STRICT;
CREATE INDEX polls_owner ON polls (owner_id, id);

CREATE TABLE poll_options (
    id       TEXT PRIMARY KEY,
    poll_id  TEXT NOT NULL REFERENCES polls (id) ON DELETE CASCADE,
    position INTEGER NOT NULL,
    label    TEXT NOT NULL,
    kind     TEXT NOT NULL CHECK (kind IN ('basic', 'special')),
    percent  INTEGER NOT NULL DEFAULT 0,
    UNIQUE (poll_id, position)
) STRICT;

CREATE TABLE poll_participants (
    poll_id   TEXT NOT NULL REFERENCES polls (id) ON DELETE CASCADE,
    user_id   TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    position  INTEGER NOT NULL,
    vote_rule TEXT,    -- JSON; NULL = zasada ankiety
    voted_at  INTEGER, -- NULL = jeszcze nie głosował
    PRIMARY KEY (poll_id, user_id)
) STRICT;
CREATE INDEX poll_participants_user ON poll_participants (user_id, poll_id);

CREATE TABLE vote_choices (
    poll_id   TEXT NOT NULL,
    user_id   TEXT NOT NULL,
    option_id TEXT NOT NULL REFERENCES poll_options (id) ON DELETE CASCADE,
    PRIMARY KEY (poll_id, user_id, option_id),
    FOREIGN KEY (poll_id, user_id) REFERENCES poll_participants (poll_id, user_id)
        ON DELETE CASCADE ON UPDATE CASCADE
) STRICT;

CREATE TABLE spins (
    poll_id          TEXT PRIMARY KEY REFERENCES polls (id) ON DELETE CASCADE, -- jedno losowanie na ankietę
    slices           TEXT NOT NULL, -- JSON
    winner_option_id TEXT NOT NULL,
    winner_label     TEXT NOT NULL,
    target_angle     REAL NOT NULL,
    start_at         INTEGER NOT NULL,
    duration_ms      INTEGER NOT NULL
) STRICT;

CREATE TABLE messages (
    id         TEXT PRIMARY KEY,
    poll_id    TEXT NOT NULL REFERENCES polls (id) ON DELETE CASCADE,
    user_id    TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    body       TEXT NOT NULL,
    created_at INTEGER NOT NULL
) STRICT;
CREATE INDEX messages_poll ON messages (poll_id, id);
CREATE INDEX messages_user ON messages (user_id);

CREATE TABLE templates (
    id         TEXT PRIMARY KEY,
    owner_id   TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    name       TEXT NOT NULL,
    config     TEXT NOT NULL, -- JSON PollInput
    created_at INTEGER NOT NULL
) STRICT;
CREATE INDEX templates_owner ON templates (owner_id, id);

CREATE TABLE processed_events (
    jti          TEXT PRIMARY KEY,
    processed_at INTEGER NOT NULL
) STRICT;

-- +goose Down
DROP TABLE processed_events;
DROP TABLE templates;
DROP TABLE messages;
DROP TABLE spins;
DROP TABLE vote_choices;
DROP TABLE poll_participants;
DROP TABLE poll_options;
DROP TABLE polls;
DROP TABLE sessions;
DROP TABLE users;
