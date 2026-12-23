-- +goose Up
-- Kto odrzucił zaproszenie. Właściciel widzi to przy ankiecie, dopóki ta osoba nie wróci do głosujących.
CREATE TABLE poll_declines (
    poll_id TEXT NOT NULL REFERENCES polls (id) ON DELETE CASCADE,
    user_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    PRIMARY KEY (poll_id, user_id)
) STRICT;
CREATE INDEX poll_declines_user ON poll_declines (user_id);

-- +goose Down
DROP TABLE poll_declines;
