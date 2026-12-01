-- Resberry VPN schema v1.

CREATE TABLE subscriptions (
    id                 TEXT PRIMARY KEY,
    name               TEXT NOT NULL,
    url                TEXT NOT NULL,
    fetch_via_tunnel   INTEGER NOT NULL DEFAULT 0,
    last_fetch_at      INTEGER,               -- unix seconds
    last_status        TEXT NOT NULL DEFAULT '',
    userinfo_upload    INTEGER NOT NULL DEFAULT 0,
    userinfo_download  INTEGER NOT NULL DEFAULT 0,
    userinfo_total     INTEGER NOT NULL DEFAULT 0,
    userinfo_expire    INTEGER NOT NULL DEFAULT 0,
    created_at         INTEGER NOT NULL
);

CREATE TABLE servers (
    id               TEXT PRIMARY KEY,        -- stable hash of protocol+host+port+cred
    subscription_id  TEXT,                    -- NULL = manually added single link
    name             TEXT NOT NULL,
    protocol         TEXT NOT NULL,
    address          TEXT NOT NULL,
    port             INTEGER NOT NULL,
    profile_json     TEXT NOT NULL,           -- full model.ServerProfile
    engine           TEXT NOT NULL DEFAULT '',-- '' auto | sing-box | xray (override)
    enabled          INTEGER NOT NULL DEFAULT 1,
    sort_order       INTEGER NOT NULL DEFAULT 0,
    last_tcp_ms      INTEGER,
    last_icmp_ms     INTEGER,
    last_delay_ms    INTEGER,
    last_tested_at   INTEGER,
    success_rate     REAL NOT NULL DEFAULT 0,
    stale            INTEGER NOT NULL DEFAULT 0,
    FOREIGN KEY (subscription_id) REFERENCES subscriptions(id) ON DELETE SET NULL
);
CREATE INDEX idx_servers_sub ON servers(subscription_id);

CREATE TABLE settings (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);

CREATE TABLE speedtests (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    mode        TEXT NOT NULL,                -- direct | tunnel
    server_id   TEXT,
    down_mbps   REAL NOT NULL DEFAULT 0,
    up_mbps     REAL NOT NULL DEFAULT 0,
    latency_ms  INTEGER NOT NULL DEFAULT 0,
    jitter_ms   INTEGER NOT NULL DEFAULT 0,
    ran_at      INTEGER NOT NULL
);
CREATE INDEX idx_speedtests_ran ON speedtests(ran_at);

CREATE TABLE events (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    ts          INTEGER NOT NULL,
    actor       TEXT NOT NULL DEFAULT 'system',
    kind        TEXT NOT NULL,
    detail_json TEXT NOT NULL DEFAULT '{}',
    ok          INTEGER NOT NULL DEFAULT 1
);
CREATE INDEX idx_events_ts ON events(ts);

CREATE TABLE metrics_minutely (
    ts        INTEGER PRIMARY KEY,            -- unix seconds, minute-aligned
    cpu       REAL NOT NULL DEFAULT 0,
    mem       REAL NOT NULL DEFAULT 0,
    temp      REAL NOT NULL DEFAULT 0,
    rx_bytes  INTEGER NOT NULL DEFAULT 0,
    tx_bytes  INTEGER NOT NULL DEFAULT 0,
    tun_rx    INTEGER NOT NULL DEFAULT 0,
    tun_tx    INTEGER NOT NULL DEFAULT 0
);
