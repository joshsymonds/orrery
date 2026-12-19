CREATE SCHEMA delivery;

-- Delivery ledger for the replacement experiment. Install once on a freshly
-- initialized disposable controller. The controller baseline does not include it.
-- An observation is stored once per exact measurement. Claims keep every
-- revision with its assigned reviewers. Each assigned reviewer
-- records at most one finding for a revision, citing one attempt. A
-- target-only carry presents the findings of an earlier revision without
-- copying them. Nothing recorded changes afterwards.

-- A canonical assignment lists distinct, trimmed identifiers in byte order, so
-- equal sets are stored identically.
CREATE FUNCTION delivery.canonical(members TEXT[]) RETURNS BOOLEAN LANGUAGE sql IMMUTABLE AS $$
    SELECT cardinality(members) > 0 AND array_ndims(members) = 1 AND array_lower(members, 1) = 1
        AND NOT EXISTS (
            SELECT FROM unnest(members) WITH ORDINALITY AS m (member, n)
            WHERE member IS NULL OR member = '' OR member ~ '^\s|\s$'
                OR (n > 1 AND members[n::integer - 1] COLLATE "C" >= member COLLATE "C")
        )
$$;

-- The controller supplies the complete roster before the first claim.
-- Later claims on that candidate cannot change who contributed to it.
CREATE TABLE delivery.candidates (
    delivery TEXT NOT NULL CHECK (delivery <> '' AND delivery !~ '^\s|\s$'),
    candidate TEXT NOT NULL CHECK (candidate <> '' AND candidate !~ '^\s|\s$'),
    authors TEXT[] NOT NULL CHECK (delivery.canonical(authors)),
    PRIMARY KEY (delivery, candidate)
);

CREATE TABLE delivery.attempts (
    delivery TEXT NOT NULL CHECK (delivery <> '' AND delivery !~ '^\s|\s$'),
    candidate TEXT NOT NULL CHECK (candidate <> '' AND candidate !~ '^\s|\s$'),
    recipe TEXT NOT NULL CHECK (recipe <> '' AND recipe !~ '^\s|\s$'),
    inputs TEXT NOT NULL CHECK (inputs <> '' AND inputs !~ '^\s|\s$'),
    sample TEXT NOT NULL CHECK (sample <> '' AND sample !~ '^\s|\s$'),
    attempt TEXT NOT NULL CHECK (attempt <> '' AND attempt !~ '^\s|\s$'),
    producer TEXT NOT NULL CHECK (producer <> '' AND producer !~ '^\s|\s$'),
    started_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (delivery, candidate, recipe, inputs, sample),
    -- An attempt identifies one measurement and cannot be reused for another.
    UNIQUE (delivery, attempt)
);

CREATE TABLE delivery.observations (
    delivery TEXT NOT NULL,
    attempt TEXT NOT NULL,
    artifact TEXT NOT NULL CHECK (artifact ~ '^[0-9a-f]{64}$'),
    observed_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (delivery, attempt),
    FOREIGN KEY (delivery, attempt) REFERENCES delivery.attempts (delivery, attempt)
);

CREATE TABLE delivery.claims (
    delivery TEXT NOT NULL CHECK (delivery <> '' AND delivery !~ '^\s|\s$'),
    id TEXT NOT NULL CHECK (id <> '' AND id !~ '^\s|\s$'),
    revision BIGINT NOT NULL CHECK (revision > 0),
    -- The revision whose findings this one presents: its own after a bind or
    -- withdrawal, the origin after a target-only carry.
    decision_revision BIGINT NOT NULL,
    candidate TEXT NOT NULL CHECK (candidate <> '' AND candidate !~ '^\s|\s$'),
    recipe TEXT NOT NULL CHECK (recipe <> '' AND recipe !~ '^\s|\s$'),
    inputs TEXT NOT NULL CHECK (inputs <> '' AND inputs !~ '^\s|\s$'),
    sample TEXT NOT NULL CHECK (sample <> '' AND sample !~ '^\s|\s$'),
    agreement TEXT NOT NULL CHECK (agreement <> '' AND agreement !~ '^\s|\s$'),
    assertion TEXT NOT NULL CHECK (assertion <> '' AND assertion !~ '^\s|\s$'),
    target TEXT NOT NULL CHECK (target <> '' AND target !~ '^\s|\s$'),
    reviewers TEXT[] NOT NULL CHECK (delivery.canonical(reviewers)),
    actor TEXT NOT NULL CHECK (actor <> '' AND actor !~ '^\s|\s$'),
    reason TEXT NOT NULL CHECK (reason <> '' AND reason !~ '^\s|\s$'),
    changed_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    withdrawn BOOLEAN NOT NULL,
    PRIMARY KEY (delivery, id, revision),
    FOREIGN KEY (delivery, candidate) REFERENCES delivery.candidates,
    CHECK (decision_revision > 0 AND decision_revision <= revision),
    CHECK (decision_revision = revision OR NOT withdrawn),
    FOREIGN KEY (delivery, id, decision_revision) REFERENCES delivery.claims (delivery, id, revision)
);

CREATE TABLE delivery.decisions (
    delivery TEXT NOT NULL CHECK (delivery <> '' AND delivery !~ '^\s|\s$'),
    id TEXT NOT NULL CHECK (id <> '' AND id !~ '^\s|\s$'),
    revision BIGINT NOT NULL,
    reviewer TEXT NOT NULL CHECK (reviewer <> '' AND reviewer !~ '^\s|\s$'),
    attempt TEXT NOT NULL CHECK (attempt <> '' AND attempt !~ '^\s|\s$'),
    decided_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    verdict TEXT NOT NULL CHECK (verdict IN ('supported', 'refuted', 'missing', 'contradictory')),
    reason TEXT NOT NULL CHECK (reason <> '' AND reason !~ '^\s|\s$'),
    PRIMARY KEY (delivery, id, revision, reviewer),
    FOREIGN KEY (delivery, id, revision) REFERENCES delivery.claims,
    FOREIGN KEY (delivery, attempt) REFERENCES delivery.observations (delivery, attempt)
);

-- A revision follows the previous one. A withdrawal repeats the active claim.
-- A carry moves only the target of the active claim and presents the findings
-- of the same origin, which include one from every assigned reviewer.
CREATE FUNCTION delivery.check_claim() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    prior delivery.claims;
BEGIN
    IF EXISTS (
        SELECT FROM delivery.candidates
        WHERE delivery = NEW.delivery AND candidate = NEW.candidate AND authors && NEW.reviewers
    ) THEN
        RAISE EXCEPTION 'a candidate author cannot review claim %', NEW.id;
    END IF;
    IF NEW.revision > 1 THEN
        SELECT * INTO prior FROM delivery.claims c
        WHERE c.delivery = NEW.delivery AND c.id = NEW.id AND c.revision = NEW.revision - 1;
        IF NOT FOUND THEN
            RAISE EXCEPTION 'claim % revision % does not follow a recorded revision', NEW.id, NEW.revision;
        END IF;
    END IF;
    IF NOT NEW.withdrawn AND NEW.decision_revision = NEW.revision THEN
        RETURN NEW;
    END IF;
    IF prior.revision IS NULL OR prior.withdrawn
        OR (prior.candidate, prior.recipe, prior.inputs, prior.sample, prior.agreement, prior.assertion,
            prior.reviewers)
        IS DISTINCT FROM (NEW.candidate, NEW.recipe, NEW.inputs, NEW.sample, NEW.agreement, NEW.assertion,
            NEW.reviewers)
        OR (NEW.withdrawn AND prior.target <> NEW.target)
        OR (NOT NEW.withdrawn AND (prior.target = NEW.target OR prior.decision_revision <> NEW.decision_revision))
    THEN
        RAISE EXCEPTION 'claim % revision % is neither a withdrawal nor a target-only carry of the active claim',
            NEW.id, NEW.revision;
    END IF;
    IF NOT NEW.withdrawn AND EXISTS (
        SELECT FROM unnest(NEW.reviewers) AS assigned (reviewer)
        WHERE NOT EXISTS (
            SELECT FROM delivery.decisions f
            WHERE f.delivery = NEW.delivery AND f.id = NEW.id AND f.revision = NEW.decision_revision
                AND f.reviewer = assigned.reviewer
        )
    ) THEN
        RAISE EXCEPTION 'claim % revision % carries findings without one from every assigned reviewer',
            NEW.id, NEW.revision;
    END IF;
    RETURN NEW;
END
$$;

-- A finding comes from a reviewer assigned to the current, active revision
-- that records its own findings, and cites the attempt observed for it.
CREATE FUNCTION delivery.check_finding() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NOT EXISTS (
        SELECT FROM delivery.claims c
        JOIN delivery.attempts o ON (o.delivery, o.candidate, o.recipe, o.inputs, o.sample)
            = (c.delivery, c.candidate, c.recipe, c.inputs, c.sample)
        WHERE c.delivery = NEW.delivery AND c.id = NEW.id AND c.revision = NEW.revision
            AND c.decision_revision = c.revision AND NOT c.withdrawn
            AND NEW.reviewer = ANY (c.reviewers) AND o.attempt = NEW.attempt
            AND NOT EXISTS (
                SELECT FROM delivery.claims later
                WHERE later.delivery = c.delivery AND later.id = c.id AND later.revision > c.revision
            )
    ) THEN
        RAISE EXCEPTION 'finding by % is not for the current revision % of claim % assigned to that reviewer',
            NEW.reviewer, NEW.revision, NEW.id;
    END IF;
    RETURN NEW;
END
$$;

CREATE TRIGGER check_claim BEFORE INSERT ON delivery.claims
    FOR EACH ROW EXECUTE FUNCTION delivery.check_claim();
CREATE TRIGGER check_finding BEFORE INSERT ON delivery.decisions
    FOR EACH ROW EXECUTE FUNCTION delivery.check_finding();

-- Recorded evidence is never rewritten or removed.
CREATE FUNCTION delivery.refuse_change() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'delivery evidence is immutable: % on %', TG_OP, TG_TABLE_NAME;
END
$$;

CREATE TRIGGER immutable BEFORE UPDATE OR DELETE OR TRUNCATE ON delivery.attempts
    FOR EACH STATEMENT EXECUTE FUNCTION delivery.refuse_change();
CREATE TRIGGER immutable BEFORE UPDATE OR DELETE OR TRUNCATE ON delivery.candidates
    FOR EACH STATEMENT EXECUTE FUNCTION delivery.refuse_change();
CREATE TRIGGER immutable BEFORE UPDATE OR DELETE OR TRUNCATE ON delivery.observations
    FOR EACH STATEMENT EXECUTE FUNCTION delivery.refuse_change();
CREATE TRIGGER immutable BEFORE UPDATE OR DELETE OR TRUNCATE ON delivery.claims
    FOR EACH STATEMENT EXECUTE FUNCTION delivery.refuse_change();
CREATE TRIGGER immutable BEFORE UPDATE OR DELETE OR TRUNCATE ON delivery.decisions
    FOR EACH STATEMENT EXECUTE FUNCTION delivery.refuse_change();

-- Only the store's guarded writer may change the ledger.
CREATE TRIGGER guard_store_write BEFORE INSERT OR UPDATE OR DELETE OR TRUNCATE ON delivery.attempts
    FOR EACH STATEMENT EXECUTE FUNCTION orrery_internal.require_write();
CREATE TRIGGER guard_store_write BEFORE INSERT OR UPDATE OR DELETE OR TRUNCATE ON delivery.candidates
    FOR EACH STATEMENT EXECUTE FUNCTION orrery_internal.require_write();
CREATE TRIGGER guard_store_write BEFORE INSERT OR UPDATE OR DELETE OR TRUNCATE ON delivery.observations
    FOR EACH STATEMENT EXECUTE FUNCTION orrery_internal.require_write();
CREATE TRIGGER guard_store_write BEFORE INSERT OR UPDATE OR DELETE OR TRUNCATE ON delivery.claims
    FOR EACH STATEMENT EXECUTE FUNCTION orrery_internal.require_write();
CREATE TRIGGER guard_store_write BEFORE INSERT OR UPDATE OR DELETE OR TRUNCATE ON delivery.decisions
    FOR EACH STATEMENT EXECUTE FUNCTION orrery_internal.require_write();
