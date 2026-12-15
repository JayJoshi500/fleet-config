CREATE TABLE sites (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    name       TEXT NOT NULL UNIQUE,
    timezone   TEXT NOT NULL,
    created_at TEXT NOT NULL
);

CREATE TABLE devices (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    site_id    INTEGER NOT NULL REFERENCES sites(id) ON DELETE RESTRICT,
    name       TEXT NOT NULL,
    type       TEXT NOT NULL,
    created_at TEXT NOT NULL,
    UNIQUE (site_id, name)
);
CREATE INDEX idx_devices_site ON devices(site_id);

-- Immutable, append-only history. (device_id, version) is the primary key, so a
-- racing writer that picks the same version number fails instead of
-- overwriting: the database is the last line of defence against lost updates.
CREATE TABLE config_versions (
    device_id   INTEGER NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
    version     INTEGER NOT NULL CHECK (version >= 1),
    config      TEXT NOT NULL,
    author      TEXT NOT NULL,
    message     TEXT NOT NULL DEFAULT '',
    rollback_of INTEGER,
    created_at  TEXT NOT NULL,
    PRIMARY KEY (device_id, version)
);

CREATE TRIGGER config_versions_no_update
BEFORE UPDATE ON config_versions
BEGIN
    SELECT RAISE(ABORT, 'config_versions is append-only');
END;
