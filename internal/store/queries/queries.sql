-- name: UpsertUser :exec
INSERT INTO users (id, display_name, search_name, avatar_url)
VALUES (?, ?, ?, ?)
ON CONFLICT (id) DO UPDATE SET display_name = excluded.display_name,
                               search_name  = excluded.search_name,
                               avatar_url   = excluded.avatar_url;

-- name: UpdateUser :exec
UPDATE users SET display_name = ?, search_name = ?, avatar_url = ? WHERE id = ?;

-- name: InsertGhost :exec
INSERT INTO users (id, display_name, search_name, ghost) VALUES (?, ?, '', 1);

-- name: SearchUsers :many
SELECT * FROM users
WHERE ghost = 0 AND instr(search_name, sqlc.arg(term)) > 0
ORDER BY search_name
LIMIT 10;

-- name: ListUsers :many
SELECT * FROM users WHERE ghost = 0 AND id IN (sqlc.slice(ids));

-- name: DeleteUser :exec
DELETE FROM users WHERE id = ?;

-- name: InsertSession :exec
INSERT INTO sessions (token_hash, user_id, refresh_token, id_token, checked_until, expires_at, admin)
VALUES (?, ?, ?, ?, ?, ?, ?);

-- name: GetSession :one
SELECT sqlc.embed(sessions), sqlc.embed(users)
FROM sessions JOIN users ON users.id = sessions.user_id
WHERE token_hash = ? AND expires_at > sqlc.arg(now);

-- name: RenewSession :exec
UPDATE sessions SET refresh_token = ?, id_token = ?, checked_until = ?, admin = ? WHERE token_hash = ?;

-- name: PostponeSessionCheck :exec
UPDATE sessions SET checked_until = ? WHERE token_hash = ?;

-- name: DeleteSession :exec
DELETE FROM sessions WHERE token_hash = ?;

-- name: DeleteExpiredSessions :exec
DELETE FROM sessions WHERE expires_at <= ?;

-- name: InsertPoll :exec
INSERT INTO polls (id, owner_id, title, vote_rule, public, status, created_at) VALUES (?, ?, ?, ?, ?, 'voting', ?);

-- name: CountPollsSince :one
SELECT count(*) FROM polls WHERE owner_id = ? AND created_at > sqlc.arg(since);

-- name: UpdatePoll :exec
UPDATE polls SET title = ?, vote_rule = ?, public = ? WHERE id = ?;

-- name: SetEntriesOpen :exec
UPDATE polls SET entries_open = ? WHERE id = ?;

-- name: SetPollStatus :exec
UPDATE polls SET status = ? WHERE id = ?;

-- name: GetPoll :one
SELECT sqlc.embed(polls), sqlc.embed(users)
FROM polls JOIN users ON users.id = polls.owner_id
WHERE polls.id = ?;

-- name: InsertOption :exec
INSERT INTO poll_options (id, poll_id, position, label, kind, percent) VALUES (?, ?, ?, ?, ?, ?);

-- name: DeleteOptions :exec
DELETE FROM poll_options WHERE poll_id = ?;

-- name: ListOptions :many
SELECT * FROM poll_options WHERE poll_id = ? ORDER BY position;

-- name: InsertParticipant :exec
INSERT INTO poll_participants (poll_id, user_id, position, vote_rule) VALUES (?, ?, ?, ?);

-- name: AddParticipant :exec
INSERT INTO poll_participants (poll_id, user_id, position)
SELECT sqlc.arg(poll_id), sqlc.arg(user_id), coalesce(max(p.position), -1) + 1
FROM poll_participants p WHERE p.poll_id = sqlc.arg(poll_id);

-- name: DeleteParticipant :exec
DELETE FROM poll_participants WHERE poll_id = ? AND user_id = ?;

-- name: InsertDecline :exec
INSERT INTO poll_declines (poll_id, user_id) VALUES (?, ?) ON CONFLICT DO NOTHING;

-- name: ListDeclined :many
SELECT users.* FROM poll_declines d JOIN users ON users.id = d.user_id
WHERE d.poll_id = sqlc.arg(poll_id)
  AND NOT EXISTS (SELECT 1 FROM poll_participants p WHERE p.poll_id = d.poll_id AND p.user_id = d.user_id)
ORDER BY users.search_name;

-- name: DeleteParticipants :exec
DELETE FROM poll_participants WHERE poll_id = ?;

-- name: ListParticipants :many
SELECT sqlc.embed(poll_participants), sqlc.embed(users)
FROM poll_participants JOIN users ON users.id = poll_participants.user_id
WHERE poll_id = ? ORDER BY position;

-- name: MarkVoted :exec
UPDATE poll_participants SET voted_at = ? WHERE poll_id = ? AND user_id = ?;

-- name: InsertChoice :exec
INSERT INTO vote_choices (poll_id, user_id, option_id) VALUES (?, ?, ?);

-- name: ListChoices :many
SELECT * FROM vote_choices WHERE poll_id = ?;

-- name: ListOwnedPolls :many
SELECT sqlc.embed(polls), sqlc.embed(users),
       (SELECT count(*) FROM poll_participants p WHERE p.poll_id = polls.id) AS participant_count,
       (SELECT count(*) FROM poll_eligible e WHERE e.poll_id = polls.id) AS eligible_count,
       (SELECT count(*) FROM poll_participants p WHERE p.poll_id = polls.id AND p.voted_at IS NOT NULL) AS vote_count,
       (SELECT count(*) FROM poll_participants p WHERE p.poll_id = polls.id AND p.voted_at IS NOT NULL AND p.user_id = polls.owner_id) AS has_voted,
       spins.winner_label, spins.start_at, spins.duration_ms
FROM polls
JOIN users ON users.id = polls.owner_id
LEFT JOIN spins ON spins.poll_id = polls.id
WHERE polls.owner_id = sqlc.arg(user_id) AND polls.id < sqlc.arg(before)
  AND (CAST(sqlc.arg(active_only) AS INTEGER) = 0 OR polls.status IN ('voting', 'closed'))
ORDER BY polls.id DESC
LIMIT sqlc.arg(page_size);

-- name: ListAssignedPolls :many
SELECT sqlc.embed(polls), sqlc.embed(users),
       (SELECT count(*) FROM poll_participants p WHERE p.poll_id = polls.id) AS participant_count,
       (SELECT count(*) FROM poll_eligible e WHERE e.poll_id = polls.id) AS eligible_count,
       (SELECT count(*) FROM poll_participants p WHERE p.poll_id = polls.id AND p.voted_at IS NOT NULL) AS vote_count,
       CAST(me.voted_at IS NOT NULL AS INTEGER) AS has_voted,
       spins.winner_label, spins.start_at, spins.duration_ms
FROM poll_participants me
JOIN polls ON polls.id = me.poll_id
JOIN users ON users.id = polls.owner_id
LEFT JOIN spins ON spins.poll_id = polls.id
WHERE me.user_id = sqlc.arg(user_id) AND polls.id < sqlc.arg(before)
  AND (CAST(sqlc.arg(active_only) AS INTEGER) = 0 OR polls.status IN ('voting', 'closed'))
ORDER BY polls.id DESC
LIMIT sqlc.arg(page_size);

-- name: ListPublicPolls :many
SELECT sqlc.embed(polls), sqlc.embed(users),
       (SELECT count(*) FROM poll_participants p WHERE p.poll_id = polls.id) AS participant_count,
       (SELECT count(*) FROM poll_eligible e WHERE e.poll_id = polls.id) AS eligible_count,
       (SELECT count(*) FROM poll_participants p WHERE p.poll_id = polls.id AND p.voted_at IS NOT NULL) AS vote_count,
       CAST(0 AS INTEGER) AS has_voted,
       spins.winner_label, spins.start_at, spins.duration_ms
FROM polls
JOIN users ON users.id = polls.owner_id
LEFT JOIN spins ON spins.poll_id = polls.id
WHERE polls.public = 1 AND polls.status = 'voting' AND polls.entries_open = 1 AND polls.id < sqlc.arg(before)
  AND polls.owner_id <> sqlc.arg(user_id)
  AND NOT EXISTS (SELECT 1 FROM poll_participants me WHERE me.poll_id = polls.id AND me.user_id = sqlc.arg(user_id))
ORDER BY polls.id DESC
LIMIT sqlc.arg(page_size);

-- name: ListParticipations :many
SELECT polls.id, polls.status
FROM poll_participants p JOIN polls ON polls.id = p.poll_id
WHERE p.user_id = sqlc.arg(user_id) AND polls.owner_id <> sqlc.arg(user_id);

-- name: ReassignParticipant :exec
UPDATE poll_participants SET user_id = sqlc.arg(new_id)
WHERE poll_id = sqlc.arg(poll_id) AND user_id = sqlc.arg(old_id);

-- name: ListFinishedDeclines :many
SELECT d.poll_id
FROM poll_declines d JOIN polls ON polls.id = d.poll_id
WHERE d.user_id = sqlc.arg(user_id) AND polls.owner_id <> sqlc.arg(user_id) AND polls.status = 'finished'
  AND NOT EXISTS (SELECT 1 FROM poll_participants p WHERE p.poll_id = d.poll_id AND p.user_id = d.user_id);

-- name: ListOwnedPollIds :many
SELECT id FROM polls WHERE owner_id = ?;

-- name: InsertSpin :exec
INSERT INTO spins (poll_id, slices, winner_option_id, winner_label, target_angle, start_at, duration_ms)
VALUES (?, ?, ?, ?, ?, ?, ?);

-- name: GetSpin :one
SELECT * FROM spins WHERE poll_id = ?;

-- name: InsertMessage :exec
INSERT INTO messages (id, poll_id, user_id, body, created_at) VALUES (?, ?, ?, ?, ?);

-- name: ListMessages :many
SELECT sqlc.embed(messages), sqlc.embed(users)
FROM messages JOIN users ON users.id = messages.user_id
WHERE poll_id = ? ORDER BY messages.id DESC LIMIT 300;

-- name: TrimMessages :exec
DELETE FROM messages WHERE messages.poll_id = sqlc.arg(poll_id) AND messages.id <= (
    SELECT m.id FROM messages m WHERE m.poll_id = sqlc.arg(poll_id) ORDER BY m.id DESC LIMIT 1 OFFSET 300
);

-- name: InsertTemplate :exec
INSERT INTO templates (id, owner_id, name, config, created_at) VALUES (?, ?, ?, ?, ?);

-- name: UpdateTemplate :execrows
UPDATE templates SET name = ?, config = ? WHERE id = ? AND owner_id = ?;

-- name: DeleteTemplate :execrows
DELETE FROM templates WHERE id = ? AND owner_id = ?;

-- name: GetTemplate :one
SELECT * FROM templates WHERE id = ? AND owner_id = ?;

-- name: ListTemplates :many
SELECT * FROM templates WHERE owner_id = ? ORDER BY id DESC;

-- name: ListTemplatesMentioning :many
SELECT * FROM templates WHERE owner_id <> sqlc.arg(user_id) AND instr(config, sqlc.arg(user_id)) > 0;

-- name: SetTemplateConfig :exec
UPDATE templates SET config = ? WHERE id = ?;

-- name: CountTemplates :one
SELECT count(*) FROM templates WHERE owner_id = ?;

-- name: MarkEventProcessed :execrows
INSERT INTO processed_events (jti, processed_at) VALUES (?, ?) ON CONFLICT DO NOTHING;

-- name: DeleteOldEvents :exec
DELETE FROM processed_events WHERE processed_at < ?;

-- name: UpsertDiscordGuild :exec
INSERT INTO discord_guilds (user_id, guild_id, name) VALUES (?, ?, ?)
ON CONFLICT (user_id, guild_id) DO UPDATE SET name = excluded.name;

-- name: ListDiscordGuilds :many
SELECT * FROM discord_guilds WHERE user_id = ? ORDER BY name, guild_id;

-- name: GetDiscordGuild :one
SELECT * FROM discord_guilds WHERE user_id = ? AND guild_id = ?;

-- name: SetDiscordChannel :exec
UPDATE discord_guilds SET channel_id = ? WHERE user_id = ? AND guild_id = ?;

-- name: DeleteDiscordGuild :execrows
DELETE FROM discord_guilds WHERE user_id = ? AND guild_id = ?;

-- name: GetAnnouncement :one
SELECT * FROM poll_announcements WHERE poll_id = ?;

-- name: DeleteAnnouncement :exec
DELETE FROM poll_announcements WHERE poll_id = ?;

-- name: InsertAnnouncement :exec
INSERT INTO poll_announcements (poll_id, guild_id, guild_name, channel_id, channel_name, auto, message)
VALUES (?, ?, ?, ?, ?, ?, ?);

-- name: StopAnnouncing :exec
UPDATE poll_announcements SET attempts = sqlc.arg(max_attempts) WHERE poll_id = sqlc.arg(poll_id) AND sent_at IS NULL;

-- name: SaveManualAnnouncement :exec
INSERT INTO poll_announcements (poll_id, guild_id, guild_name, channel_id, channel_name, auto, message, sent_at)
VALUES (?, ?, ?, ?, ?, 0, ?, ?)
ON CONFLICT (poll_id) DO UPDATE SET guild_id = excluded.guild_id, guild_name = excluded.guild_name,
                                    channel_id = excluded.channel_id, channel_name = excluded.channel_name,
                                    message = excluded.message, sent_at = excluded.sent_at, problem = '';

-- name: ListDueAnnouncements :many
SELECT a.*, polls.owner_id
FROM poll_announcements a
JOIN spins ON spins.poll_id = a.poll_id
JOIN polls ON polls.id = a.poll_id
WHERE a.auto = 1 AND a.sent_at IS NULL AND a.attempts < sqlc.arg(max_attempts) AND a.next_try_at <= sqlc.arg(now)
  AND spins.start_at + spins.duration_ms <= CAST(sqlc.arg(stopped_before) AS INTEGER)
LIMIT 20;

-- name: MarkAnnounced :exec
UPDATE poll_announcements SET sent_at = ?, problem = '' WHERE poll_id = ?;

-- name: MarkAnnouncementFailed :exec
UPDATE poll_announcements SET problem = ?, attempts = ?, next_try_at = ? WHERE poll_id = ? AND sent_at IS NULL;

-- name: InsertReport :one
INSERT INTO reports (category, reason, location, poll_id, message_id, content, author_id, name, email, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING number;

-- name: CountOpenReports :one
SELECT count(*) FROM reports WHERE decided_at IS NULL;

-- name: GetReport :one
SELECT * FROM reports WHERE number = ?;

-- name: ListReports :many
SELECT sqlc.embed(reports), users.display_name AS author_name
FROM reports LEFT JOIN users ON users.id = reports.author_id
ORDER BY reports.decided_at IS NOT NULL,
         CASE WHEN reports.decided_at IS NULL THEN reports.number ELSE -reports.number END
LIMIT 600;

-- name: DecideReport :exec
UPDATE reports SET decision = ?, statement = ?, decided_at = ?, removed = ? WHERE number = ?;

-- name: DeleteOldReports :exec
DELETE FROM reports WHERE decided_at < ?;

-- name: ListRemovals :many
SELECT * FROM reports WHERE author_id = ? AND removed = 1 AND dismissed_at IS NULL ORDER BY number DESC;

-- name: DismissRemoval :execrows
UPDATE reports SET dismissed_at = ? WHERE number = ? AND author_id = ? AND removed = 1;

-- name: GetMessage :one
SELECT * FROM messages WHERE id = ? AND poll_id = ?;

-- name: DeleteMessage :execrows
DELETE FROM messages WHERE id = ? AND poll_id = ?;

-- name: DeletePoll :execrows
DELETE FROM polls WHERE id = ?;

-- name: InsertMail :exec
INSERT INTO mails (recipient, subject, body) VALUES (?, ?, ?);

-- name: ListDueMails :many
SELECT * FROM mails WHERE next_try_at <= ? ORDER BY id LIMIT 20;

-- name: PostponeMail :exec
UPDATE mails SET attempts = attempts + 1, next_try_at = ? WHERE id = ?;

-- name: DeleteMail :exec
DELETE FROM mails WHERE id = ?;
