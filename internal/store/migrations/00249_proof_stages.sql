-- +goose Up
-- Only trusted lifecycle transactions register candidates. No historical inference.
CREATE TABLE proof_activations (
    activation_key TEXT PRIMARY KEY NOT NULL CHECK (activation_key <> ''),
    change_id TEXT NOT NULL REFERENCES proof_pins(change_id),
    candidate TEXT NOT NULL CHECK (candidate <> ''),
    identity_json BLOB NOT NULL CHECK (length(identity_json) > 0),
    provisional INTEGER NOT NULL CHECK (provisional IN (0,1)),
    retired_reason TEXT CHECK (retired_reason <> '')
) WITHOUT ROWID;

CREATE INDEX proof_activation_change ON proof_activations(change_id, candidate);

CREATE TABLE proof_stage_progress (
    stage_key TEXT NOT NULL CHECK (stage_key <> ''),
    activation_key TEXT NOT NULL REFERENCES proof_activations(activation_key),
    stage TEXT NOT NULL CHECK (stage <> ''),
    gate TEXT NOT NULL,
    obligation TEXT NOT NULL CHECK (obligation <> ''),
    revision INTEGER NOT NULL CHECK (revision > 0),
    disposition TEXT NOT NULL CHECK (disposition IN
        ('requested','outstanding','inapplicable','superseded','settled')),
    explanation TEXT NOT NULL,
    request_id TEXT REFERENCES proof_records(id),
    decision_id TEXT REFERENCES proof_records(id),
    application_id TEXT REFERENCES proof_records(id),
    verdict_id TEXT REFERENCES proof_records(id),
    revalidation_id TEXT REFERENCES proof_records(id),
    CHECK (disposition <> 'inapplicable' OR (length(trim(explanation)) > 0 AND decision_id IS NOT NULL)),
    CHECK (disposition <> 'settled' OR
        (request_id IS NOT NULL AND application_id IS NOT NULL AND verdict_id IS NOT NULL)),
    PRIMARY KEY (stage_key, obligation, revision)
) WITHOUT ROWID;

-- +goose Down
DROP TABLE proof_stage_progress;
DROP TABLE proof_activations;
