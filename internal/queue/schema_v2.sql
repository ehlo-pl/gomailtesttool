-- expires_at: give up on the message after this time (0 = never).
-- idem_key, idem_hash: key given by the client, and a hash of its request.
ALTER TABLE messages ADD COLUMN expires_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE messages ADD COLUMN idem_key   TEXT    NOT NULL DEFAULT '';
ALTER TABLE messages ADD COLUMN idem_hash  TEXT    NOT NULL DEFAULT '';
-- Before, the worker's maximum age applied, 24 hours by default.
UPDATE messages SET expires_at = queued_at + 86400000 WHERE state IN ('queued', 'sending');

CREATE UNIQUE INDEX messages_idem ON messages(idem_key) WHERE idem_key <> '';
CREATE INDEX messages_expiry ON messages(expires_at) WHERE state IN ('queued', 'sending') AND expires_at > 0;

-- Routes that do not accept messages at the moment. A row stays until a
-- message gets through. After paused_until, one worker at a time may try one
-- message; probe_until is the end of its lease.
CREATE TABLE paused_routes (
    route        TEXT    PRIMARY KEY,
    kind         TEXT    NOT NULL,
    pause_ms     INTEGER NOT NULL,
    paused_until INTEGER NOT NULL,
    probe_until  INTEGER NOT NULL DEFAULT 0,
    probe_owner  TEXT    NOT NULL DEFAULT '',
    reason       TEXT    NOT NULL
);

-- When a worker last looked after the route.
CREATE TABLE workers (
    route   TEXT    PRIMARY KEY,
    seen_at INTEGER NOT NULL
);
