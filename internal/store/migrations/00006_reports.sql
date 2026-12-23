-- +goose Up
-- Administrator rozpatruje zgłoszenia treści. Rola pochodzi z SekankoAuth i odświeża się razem z sesją.
ALTER TABLE sessions ADD COLUMN admin INTEGER NOT NULL DEFAULT 0;

-- Zgłoszenia nielegalnych treści (art. 16 aktu o usługach cyfrowych) razem z decyzją.
-- Id treści nie są kluczami obcymi: zgłoszenie zostaje po jej usunięciu, aż minie okres przechowywania.
CREATE TABLE reports (
    number       INTEGER PRIMARY KEY AUTOINCREMENT,
    category     TEXT NOT NULL,
    reason       TEXT NOT NULL,
    location     TEXT NOT NULL,
    poll_id      TEXT NOT NULL DEFAULT '',
    message_id   TEXT NOT NULL DEFAULT '', -- pusty = zgłoszono całą ankietę
    content      TEXT NOT NULL DEFAULT '', -- treść z chwili zgłoszenia
    author_id    TEXT REFERENCES users (id) ON DELETE SET NULL,
    name         TEXT NOT NULL DEFAULT '', -- zgłaszający; oba pola są dobrowolne
    email        TEXT NOT NULL DEFAULT '',
    created_at   INTEGER NOT NULL,
    decision     TEXT CHECK (decision IN ('upheld', 'rejected')),
    statement    TEXT NOT NULL DEFAULT '',
    decided_at   INTEGER,
    removed      INTEGER NOT NULL DEFAULT 0, -- 1 = treść usunięta, autor ma zobaczyć uzasadnienie
    dismissed_at INTEGER                     -- autor zamknął uzasadnienie
) STRICT;
CREATE INDEX reports_author ON reports (author_id) WHERE removed = 1;

-- E-maile czekające na wysłanie. Po wysłaniu znikają.
CREATE TABLE mails (
    id          INTEGER PRIMARY KEY,
    recipient   TEXT NOT NULL,
    subject     TEXT NOT NULL,
    body        TEXT NOT NULL,
    attempts    INTEGER NOT NULL DEFAULT 0,
    next_try_at INTEGER NOT NULL DEFAULT 0
) STRICT;

-- +goose Down
DROP TABLE mails;
DROP TABLE reports;
ALTER TABLE sessions DROP COLUMN admin;
