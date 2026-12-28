-- Obserwatorzy: widzą pokój i głosy, ale nie głosują i nie liczą się do frekwencji. Właściciela, który nie
-- głosuje, tu nie ma, bo swoją ankietę widzi zawsze.
CREATE TABLE poll_observers (
    poll_id TEXT NOT NULL REFERENCES polls (id) ON DELETE CASCADE,
    user_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    PRIMARY KEY (poll_id, user_id)
) STRICT;
CREATE INDEX poll_observers_user ON poll_observers (user_id, poll_id);
