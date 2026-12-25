-- Times are Unix milliseconds. raw is NULL once the message has been sent.
--
-- While a message is being sent, next_attempt_at holds the end of the claim's
-- lease. "Due" is therefore the same test for waiting messages and for
-- messages whose worker died.
CREATE TABLE IF NOT EXISTS messages (
    seq             INTEGER PRIMARY KEY AUTOINCREMENT,
    id              TEXT    NOT NULL UNIQUE,
    backend         TEXT    NOT NULL,
    route           TEXT    NOT NULL,
    env_from        TEXT    NOT NULL,
    env_to          TEXT    NOT NULL, -- JSON array
    subject         TEXT    NOT NULL DEFAULT '',
    message_id      TEXT    NOT NULL DEFAULT '',
    raw             BLOB,
    state           TEXT    NOT NULL,
    attempts        INTEGER NOT NULL DEFAULT 0,
    created_at      INTEGER NOT NULL,
    queued_at       INTEGER NOT NULL, -- start of the maximum age; reset by a manual retry
    next_attempt_at INTEGER NOT NULL,
    lease_owner     TEXT    NOT NULL DEFAULT '',
    last_error      TEXT    NOT NULL DEFAULT '',
    response        TEXT    NOT NULL DEFAULT '',
    finished_at     INTEGER NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS messages_due ON messages(route, next_attempt_at, seq)
    WHERE state IN ('queued', 'sending');
CREATE INDEX IF NOT EXISTS messages_state ON messages(state, route, queued_at);
CREATE INDEX IF NOT EXISTS messages_message_id ON messages(message_id);
