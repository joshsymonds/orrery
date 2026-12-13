-- +goose Up
-- Observation-time evidence, never a new request or an inferred backfill of old traffic.
CREATE TABLE request_sources (
    request_id INTEGER PRIMARY KEY REFERENCES requests(id),
    kind TEXT NOT NULL CHECK (kind IN ('native', 'gateway')),
    host TEXT NOT NULL,
    seat TEXT NOT NULL,
    provider TEXT NOT NULL,
    quota_key TEXT NOT NULL CHECK (quota_key = '' OR
        (provider <> '' AND length(quota_key) = 70 AND substr(quota_key, 1, 6) = 'quota:'
         AND substr(quota_key, 7) NOT GLOB '*[^0-9a-f]*')),
    stored_kind TEXT NOT NULL CHECK (stored_kind IN ('', 'billed', 'subscription')),
    stored_account_id TEXT NOT NULL CHECK ((stored_kind = '') = (stored_account_id = ''))
);

-- Many sources can report one account; one host can report many accounts.
CREATE TABLE usage_sources (
    provider TEXT NOT NULL CHECK (provider <> ''),
    scope_key TEXT NOT NULL,
    source_key TEXT NOT NULL CHECK (length(source_key) = 71 AND substr(source_key, 1, 7) = 'source:'
        AND substr(source_key, 8) NOT GLOB '*[^0-9a-f]*'),
    kind TEXT NOT NULL CHECK (kind IN ('native', 'gateway')),
    host TEXT NOT NULL,
    seat TEXT NOT NULL,
    stored_kind TEXT NOT NULL CHECK (stored_kind IN ('', 'billed', 'subscription')),
    stored_account_id TEXT NOT NULL CHECK ((stored_kind = '') = (stored_account_id = '')),
    updated_at INTEGER NOT NULL,
    CHECK (scope_key = source_key OR
           (length(scope_key) = 70 AND substr(scope_key, 1, 6) = 'quota:' AND substr(scope_key, 7) NOT GLOB '*[^0-9a-f]*') OR
           (length(scope_key) = 71 AND substr(scope_key, 1, 7) = 'stored:' AND substr(scope_key, 8) NOT GLOB '*[^0-9a-f]*')),
    PRIMARY KEY (provider, scope_key, source_key)
);

-- One merged window per stable slot. The value can precede the most recent update.
CREATE TABLE usage_windows (
    provider TEXT NOT NULL,
    scope_key TEXT NOT NULL,
    claim TEXT NOT NULL CHECK (claim <> ''),
    source_key TEXT NOT NULL,
    request_id INTEGER NOT NULL,
    period_key TEXT NOT NULL,
    duration_seconds INTEGER CHECK (duration_seconds > 0),
    updated_at INTEGER NOT NULL,
    observed_at INTEGER,
    utilization REAL CHECK (utilization BETWEEN 0 AND 1),
    utilization_observed_at INTEGER,
    reset_at INTEGER,
    stale_at INTEGER,
    status TEXT,
    limited INTEGER CHECK (limited IN (0, 1)),
    PRIMARY KEY (provider, scope_key, claim),
    FOREIGN KEY (provider, scope_key, source_key) REFERENCES usage_sources(provider, scope_key, source_key)
);

-- Keep fences independently of a replacement membership or active period.
CREATE TABLE usage_withdrawals (
    provider TEXT NOT NULL,
    scope_key TEXT NOT NULL,
    claim TEXT NOT NULL,
    period_key TEXT NOT NULL CHECK (claim <> '' OR period_key = ''),
    updated_at INTEGER NOT NULL,
    PRIMARY KEY (provider, scope_key, claim, period_key)
);

CREATE TABLE usage_generation (
    singleton INTEGER PRIMARY KEY CHECK (singleton = 1),
    generation INTEGER NOT NULL CHECK (typeof(generation) = 'integer' AND generation > 0)
);
INSERT INTO usage_generation VALUES (1, 1);

-- +goose Down
DROP TABLE usage_generation;
DROP TABLE usage_withdrawals;
DROP TABLE usage_windows;
DROP TABLE usage_sources;
DROP TABLE request_sources;
