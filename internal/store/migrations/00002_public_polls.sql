-- +goose Up
-- Do publicznej ankiety może dołączyć każdy zalogowany, dopóki właściciel nie zablokuje zapisów.
ALTER TABLE polls ADD COLUMN public INTEGER NOT NULL DEFAULT 0;
ALTER TABLE polls ADD COLUMN entries_open INTEGER NOT NULL DEFAULT 1;
CREATE INDEX polls_public ON polls (id) WHERE public = 1 AND status = 'voting';

-- +goose Down
DROP INDEX polls_public;
ALTER TABLE polls DROP COLUMN entries_open;
ALTER TABLE polls DROP COLUMN public;
