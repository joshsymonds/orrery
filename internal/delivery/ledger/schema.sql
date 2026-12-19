-- Delivery ledger for the replacement experiment. Install once on a freshly
-- initialized disposable controller. The controller baseline does not include it.
-- An observation is stored once per exact measurement. Claims keep every
-- revision. A decision belongs to one claim revision and cites one attempt.
CREATE TABLE ledger_observations (
    delivery TEXT NOT NULL,
    candidate TEXT NOT NULL,
    recipe TEXT NOT NULL,
    inputs TEXT NOT NULL,
    sample TEXT NOT NULL,
    attempt TEXT NOT NULL,
    producer TEXT NOT NULL,
    artifact TEXT NOT NULL,
    PRIMARY KEY (delivery, candidate, recipe, inputs, sample),
    -- An attempt identifies one measurement and cannot be reused for another.
    UNIQUE (delivery, attempt)
);

CREATE TABLE ledger_claims (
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
    -- Blank while active, otherwise the reason it was withdrawn.
    withdrawn TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (delivery, id, revision)
);

CREATE TABLE ledger_decisions (
    delivery TEXT NOT NULL,
    id TEXT NOT NULL,
    revision BIGINT NOT NULL,
    attempt TEXT NOT NULL,
    reviewer TEXT NOT NULL,
    verdict TEXT NOT NULL CHECK (verdict IN ('supported', 'refuted', 'missing', 'contradictory')),
    reason TEXT NOT NULL,
    PRIMARY KEY (delivery, id, revision),
    FOREIGN KEY (delivery, id, revision) REFERENCES ledger_claims,
    FOREIGN KEY (delivery, attempt) REFERENCES ledger_observations (delivery, attempt)
);

-- Only the store's guarded writer may change the ledger.
CREATE TRIGGER guard_store_write BEFORE INSERT OR UPDATE OR DELETE OR TRUNCATE ON ledger_observations
    FOR EACH STATEMENT EXECUTE FUNCTION orrery_internal.require_write();
CREATE TRIGGER guard_store_write BEFORE INSERT OR UPDATE OR DELETE OR TRUNCATE ON ledger_claims
    FOR EACH STATEMENT EXECUTE FUNCTION orrery_internal.require_write();
CREATE TRIGGER guard_store_write BEFORE INSERT OR UPDATE OR DELETE OR TRUNCATE ON ledger_decisions
    FOR EACH STATEMENT EXECUTE FUNCTION orrery_internal.require_write();
