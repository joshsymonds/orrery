-- +goose Up
-- The six release step parameters the engine no longer reads: flake, input, url, units, package and nix, which
-- 59839a507 removed with the pin-flake, update and hosts kinds. A stored contract body is the EpicContract in
-- protobuf JSON, and the strict decode of a body refuses any of the six, so each is removed from the params of every
-- release step in contract_versions, contract_working and contract_drafts. A body that holds none of them is not
-- written, so it stays byte for byte. A body that holds one has its release steps rebuilt without those keys and
-- nothing else. A body that is not valid JSON is not written either.
UPDATE contract_versions
SET body = json_set(contract_versions.body, '$.releaseSteps', json((
    SELECT json_group_array(json_remove(step.value, '$.params.flake', '$.params.input', '$.params.url',
        '$.params.units', '$.params.package', '$.params.nix'))
    FROM json_each(contract_versions.body, '$.releaseSteps') AS step
    ORDER BY step.key)))
WHERE CASE WHEN json_valid(contract_versions.body) THEN EXISTS (
    SELECT 1 FROM json_each(contract_versions.body, '$.releaseSteps') AS step
    JOIN json_each(step.value, '$.params') AS param
    WHERE param.key IN ('flake', 'input', 'url', 'units', 'package', 'nix')) ELSE 0 END;

UPDATE contract_working
SET body = json_set(contract_working.body, '$.releaseSteps', json((
    SELECT json_group_array(json_remove(step.value, '$.params.flake', '$.params.input', '$.params.url',
        '$.params.units', '$.params.package', '$.params.nix'))
    FROM json_each(contract_working.body, '$.releaseSteps') AS step
    ORDER BY step.key)))
WHERE CASE WHEN json_valid(contract_working.body) THEN EXISTS (
    SELECT 1 FROM json_each(contract_working.body, '$.releaseSteps') AS step
    JOIN json_each(step.value, '$.params') AS param
    WHERE param.key IN ('flake', 'input', 'url', 'units', 'package', 'nix')) ELSE 0 END;

UPDATE contract_drafts
SET body = json_set(contract_drafts.body, '$.releaseSteps', json((
    SELECT json_group_array(json_remove(step.value, '$.params.flake', '$.params.input', '$.params.url',
        '$.params.units', '$.params.package', '$.params.nix'))
    FROM json_each(contract_drafts.body, '$.releaseSteps') AS step
    ORDER BY step.key)))
WHERE CASE WHEN json_valid(contract_drafts.body) THEN EXISTS (
    SELECT 1 FROM json_each(contract_drafts.body, '$.releaseSteps') AS step
    JOIN json_each(step.value, '$.params') AS param
    WHERE param.key IN ('flake', 'input', 'url', 'units', 'package', 'nix')) ELSE 0 END;

-- +goose Down
-- Not undone: the six keys are gone from the engine, so a body this migration stripped stays stripped. The Down
-- writes no body back and leaves every stripped body as it is.
