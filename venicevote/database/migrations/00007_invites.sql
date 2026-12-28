-- Tajna część linku z zaproszeniem. Kto ją zna, może dołączyć także do prywatnej ankiety, dopóki zapisy są otwarte.
ALTER TABLE polls ADD COLUMN invite_token TEXT NOT NULL DEFAULT '';
UPDATE polls SET invite_token = lower(hex(randomblob(16)));
CREATE UNIQUE INDEX polls_invite ON polls (invite_token);
