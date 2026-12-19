CREATE SCHEMA delivery;

-- Delivery ledger for the replacement experiment. Install once on a freshly
-- initialized disposable controller. The controller baseline does not include it.
-- An observation is stored once per exact measurement. Claims keep every
-- revision. A decision belongs to one claim revision and cites one attempt.
CREATE TABLE delivery.observations (
    delivery TEXT NOT NULL,
    candidate TEXT NOT NULL,
    recipe TEXT NOT NULL,
    inputs TEXT NOT NULL,
    sample TEXT NOT NULL,
    attempt TEXT NOT NULL,
    producer TEXT NOT NULL,
    artifact TEXT NOT NULL CHECK (artifact ~ '^[0-9a-f]{64}$'),
    observed_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (delivery, candidate, recipe, inputs, sample),
    -- An attempt identifies one measurement and cannot be reused for another.
    UNIQUE (delivery, attempt)
);

CREATE TABLE delivery.claims (
    delivery TEXT NOT NULL,
    id TEXT NOT NULL,
    revision BIGINT NOT NULL CHECK (revision > 0),
    candidate TEXT NOT NULL,
    recipe TEXT NOT NULL,
    inputs TEXT NOT NULL,
    sample TEXT NOT NULL,
    agreement TEXT NOT NULL,
    assertion TEXT NOT NULL,
    target TEXT NOT NULL,
    authors JSONB NOT NULL,
    reviewers JSONB NOT NULL,
    decision_revision BIGINT NOT NULL CHECK (decision_revision BETWEEN 1 AND revision),
    actor TEXT NOT NULL,
    reason TEXT NOT NULL,
    changed_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    withdrawn BOOLEAN NOT NULL,
    PRIMARY KEY (delivery, id, revision),
    FOREIGN KEY (delivery, id, decision_revision) REFERENCES delivery.claims
);

CREATE TABLE delivery.decisions (
    delivery TEXT NOT NULL,
    id TEXT NOT NULL,
    revision BIGINT NOT NULL,
    attempt TEXT NOT NULL,
    reviewer TEXT NOT NULL,
    decided_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    verdict TEXT NOT NULL CHECK (verdict IN ('supported', 'refuted', 'missing', 'contradictory')),
    reason TEXT NOT NULL,
    PRIMARY KEY (delivery, id, revision, reviewer),
    FOREIGN KEY (delivery, id, revision) REFERENCES delivery.claims,
    FOREIGN KEY (delivery, attempt) REFERENCES delivery.observations (delivery, attempt)
);

-- Only the store's guarded writer may change the ledger.
CREATE TRIGGER guard_store_write BEFORE INSERT OR UPDATE OR DELETE OR TRUNCATE ON delivery.observations
    FOR EACH STATEMENT EXECUTE FUNCTION orrery_internal.require_write();
CREATE TRIGGER guard_store_write BEFORE INSERT OR UPDATE OR DELETE OR TRUNCATE ON delivery.claims
    FOR EACH STATEMENT EXECUTE FUNCTION orrery_internal.require_write();
CREATE TRIGGER guard_store_write BEFORE INSERT OR UPDATE OR DELETE OR TRUNCATE ON delivery.decisions
    FOR EACH STATEMENT EXECUTE FUNCTION orrery_internal.require_write();
