-- +goose Up
-- Uprawnieni do głosowania: przypisani oraz ci, którzy odrzucili zaproszenie. Podstawa frekwencji.
CREATE VIEW poll_eligible AS
SELECT poll_id, user_id FROM poll_participants
UNION
SELECT poll_id, user_id FROM poll_declines;

-- +goose Down
DROP VIEW poll_eligible;
