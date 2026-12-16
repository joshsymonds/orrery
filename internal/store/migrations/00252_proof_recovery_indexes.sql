-- +goose Up
-- Each reservation may embed megabytes of reviewed inputs. Locate one
-- authority without reading or parsing the other authorities' manifests.
CREATE INDEX proof_runs_recovery ON proof_runs(
    isolation, COALESCE(json_extract(reservation,'$.stage'),''),
    json_extract(reservation,'$.freshness')
);
CREATE INDEX proof_run_events_generation ON proof_run_events(work_id, generation, write_seq);

-- +goose Down
DROP INDEX proof_run_events_generation;
DROP INDEX proof_runs_recovery;
