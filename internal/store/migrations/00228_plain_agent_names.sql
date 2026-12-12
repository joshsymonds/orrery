-- +goose Up
-- The read-only agent profiles are gone: each of fable-high-ro, haiku-high-ro, haiku-medium-ro, opus-high-ro,
-- opus-xhigh-ro, sonnet-high-ro and sonnet-low-ro becomes its plain profile, the same model at the same effort, so
-- every stored name that work still reads is rewritten to the plain one. That is the judge of an evidence item in a
-- contract, a draft, a Requirement, a task, a task version, an amendment, a planner action, an epic's checks and a
-- release run; the agent of a step that has not ended; and the spec of an evidence run that has not ended. What
-- already ran keeps the name it ran under: an ended step, an ended run, events, sessions and decision texts. A value
-- that names no read-only profile is not written, so it stays byte for byte.

UPDATE contract_versions
SET body = replace(replace(replace(replace(replace(replace(replace(body, 'fable-high-ro', 'fable-high'), 'haiku-high-ro', 'haiku-high'), 'haiku-medium-ro', 'haiku-medium'), 'opus-high-ro', 'opus-high'), 'opus-xhigh-ro', 'opus-xhigh'), 'sonnet-high-ro', 'sonnet-high'), 'sonnet-low-ro', 'sonnet-low')
WHERE (instr(body, 'fable-high-ro') > 0 OR instr(body, 'haiku-high-ro') > 0 OR instr(body, 'haiku-medium-ro') > 0 OR instr(body, 'opus-high-ro') > 0 OR instr(body, 'opus-xhigh-ro') > 0 OR instr(body, 'sonnet-high-ro') > 0 OR instr(body, 'sonnet-low-ro') > 0);

UPDATE contract_working
SET body = replace(replace(replace(replace(replace(replace(replace(body, 'fable-high-ro', 'fable-high'), 'haiku-high-ro', 'haiku-high'), 'haiku-medium-ro', 'haiku-medium'), 'opus-high-ro', 'opus-high'), 'opus-xhigh-ro', 'opus-xhigh'), 'sonnet-high-ro', 'sonnet-high'), 'sonnet-low-ro', 'sonnet-low')
WHERE (instr(body, 'fable-high-ro') > 0 OR instr(body, 'haiku-high-ro') > 0 OR instr(body, 'haiku-medium-ro') > 0 OR instr(body, 'opus-high-ro') > 0 OR instr(body, 'opus-xhigh-ro') > 0 OR instr(body, 'sonnet-high-ro') > 0 OR instr(body, 'sonnet-low-ro') > 0);

UPDATE contract_drafts
SET body = replace(replace(replace(replace(replace(replace(replace(body, 'fable-high-ro', 'fable-high'), 'haiku-high-ro', 'haiku-high'), 'haiku-medium-ro', 'haiku-medium'), 'opus-high-ro', 'opus-high'), 'opus-xhigh-ro', 'opus-xhigh'), 'sonnet-high-ro', 'sonnet-high'), 'sonnet-low-ro', 'sonnet-low')
WHERE (instr(body, 'fable-high-ro') > 0 OR instr(body, 'haiku-high-ro') > 0 OR instr(body, 'haiku-medium-ro') > 0 OR instr(body, 'opus-high-ro') > 0 OR instr(body, 'opus-xhigh-ro') > 0 OR instr(body, 'sonnet-high-ro') > 0 OR instr(body, 'sonnet-low-ro') > 0);

UPDATE epic_requirements
SET item = replace(replace(replace(replace(replace(replace(replace(item, 'fable-high-ro', 'fable-high'), 'haiku-high-ro', 'haiku-high'), 'haiku-medium-ro', 'haiku-medium'), 'opus-high-ro', 'opus-high'), 'opus-xhigh-ro', 'opus-xhigh'), 'sonnet-high-ro', 'sonnet-high'), 'sonnet-low-ro', 'sonnet-low')
WHERE (instr(item, 'fable-high-ro') > 0 OR instr(item, 'haiku-high-ro') > 0 OR instr(item, 'haiku-medium-ro') > 0 OR instr(item, 'opus-high-ro') > 0 OR instr(item, 'opus-xhigh-ro') > 0 OR instr(item, 'sonnet-high-ro') > 0 OR instr(item, 'sonnet-low-ro') > 0);

UPDATE epic_tasks
SET evidence = replace(replace(replace(replace(replace(replace(replace(evidence, 'fable-high-ro', 'fable-high'), 'haiku-high-ro', 'haiku-high'), 'haiku-medium-ro', 'haiku-medium'), 'opus-high-ro', 'opus-high'), 'opus-xhigh-ro', 'opus-xhigh'), 'sonnet-high-ro', 'sonnet-high'), 'sonnet-low-ro', 'sonnet-low')
WHERE (instr(evidence, 'fable-high-ro') > 0 OR instr(evidence, 'haiku-high-ro') > 0 OR instr(evidence, 'haiku-medium-ro') > 0 OR instr(evidence, 'opus-high-ro') > 0 OR instr(evidence, 'opus-xhigh-ro') > 0 OR instr(evidence, 'sonnet-high-ro') > 0 OR instr(evidence, 'sonnet-low-ro') > 0);

UPDATE epic_task_versions
SET evidence = replace(replace(replace(replace(replace(replace(replace(evidence, 'fable-high-ro', 'fable-high'), 'haiku-high-ro', 'haiku-high'), 'haiku-medium-ro', 'haiku-medium'), 'opus-high-ro', 'opus-high'), 'opus-xhigh-ro', 'opus-xhigh'), 'sonnet-high-ro', 'sonnet-high'), 'sonnet-low-ro', 'sonnet-low')
WHERE (instr(evidence, 'fable-high-ro') > 0 OR instr(evidence, 'haiku-high-ro') > 0 OR instr(evidence, 'haiku-medium-ro') > 0 OR instr(evidence, 'opus-high-ro') > 0 OR instr(evidence, 'opus-xhigh-ro') > 0 OR instr(evidence, 'sonnet-high-ro') > 0 OR instr(evidence, 'sonnet-low-ro') > 0);

UPDATE epic_amendments
SET item = replace(replace(replace(replace(replace(replace(replace(item, 'fable-high-ro', 'fable-high'), 'haiku-high-ro', 'haiku-high'), 'haiku-medium-ro', 'haiku-medium'), 'opus-high-ro', 'opus-high'), 'opus-xhigh-ro', 'opus-xhigh'), 'sonnet-high-ro', 'sonnet-high'), 'sonnet-low-ro', 'sonnet-low')
WHERE (instr(item, 'fable-high-ro') > 0 OR instr(item, 'haiku-high-ro') > 0 OR instr(item, 'haiku-medium-ro') > 0 OR instr(item, 'opus-high-ro') > 0 OR instr(item, 'opus-xhigh-ro') > 0 OR instr(item, 'sonnet-high-ro') > 0 OR instr(item, 'sonnet-low-ro') > 0);

UPDATE epic_amendments
SET prior_item = replace(replace(replace(replace(replace(replace(replace(prior_item, 'fable-high-ro', 'fable-high'), 'haiku-high-ro', 'haiku-high'), 'haiku-medium-ro', 'haiku-medium'), 'opus-high-ro', 'opus-high'), 'opus-xhigh-ro', 'opus-xhigh'), 'sonnet-high-ro', 'sonnet-high'), 'sonnet-low-ro', 'sonnet-low')
WHERE (instr(prior_item, 'fable-high-ro') > 0 OR instr(prior_item, 'haiku-high-ro') > 0 OR instr(prior_item, 'haiku-medium-ro') > 0 OR instr(prior_item, 'opus-high-ro') > 0 OR instr(prior_item, 'opus-xhigh-ro') > 0 OR instr(prior_item, 'sonnet-high-ro') > 0 OR instr(prior_item, 'sonnet-low-ro') > 0);

UPDATE planner_actions
SET item = replace(replace(replace(replace(replace(replace(replace(item, 'fable-high-ro', 'fable-high'), 'haiku-high-ro', 'haiku-high'), 'haiku-medium-ro', 'haiku-medium'), 'opus-high-ro', 'opus-high'), 'opus-xhigh-ro', 'opus-xhigh'), 'sonnet-high-ro', 'sonnet-high'), 'sonnet-low-ro', 'sonnet-low')
WHERE (instr(item, 'fable-high-ro') > 0 OR instr(item, 'haiku-high-ro') > 0 OR instr(item, 'haiku-medium-ro') > 0 OR instr(item, 'opus-high-ro') > 0 OR instr(item, 'opus-xhigh-ro') > 0 OR instr(item, 'sonnet-high-ro') > 0 OR instr(item, 'sonnet-low-ro') > 0);

UPDATE planner_actions
SET split_tasks = replace(replace(replace(replace(replace(replace(replace(split_tasks, 'fable-high-ro', 'fable-high'), 'haiku-high-ro', 'haiku-high'), 'haiku-medium-ro', 'haiku-medium'), 'opus-high-ro', 'opus-high'), 'opus-xhigh-ro', 'opus-xhigh'), 'sonnet-high-ro', 'sonnet-high'), 'sonnet-low-ro', 'sonnet-low')
WHERE (instr(split_tasks, 'fable-high-ro') > 0 OR instr(split_tasks, 'haiku-high-ro') > 0 OR instr(split_tasks, 'haiku-medium-ro') > 0 OR instr(split_tasks, 'opus-high-ro') > 0 OR instr(split_tasks, 'opus-xhigh-ro') > 0 OR instr(split_tasks, 'sonnet-high-ro') > 0 OR instr(split_tasks, 'sonnet-low-ro') > 0);

UPDATE epics
SET checks = replace(replace(replace(replace(replace(replace(replace(checks, 'fable-high-ro', 'fable-high'), 'haiku-high-ro', 'haiku-high'), 'haiku-medium-ro', 'haiku-medium'), 'opus-high-ro', 'opus-high'), 'opus-xhigh-ro', 'opus-xhigh'), 'sonnet-high-ro', 'sonnet-high'), 'sonnet-low-ro', 'sonnet-low')
WHERE (instr(checks, 'fable-high-ro') > 0 OR instr(checks, 'haiku-high-ro') > 0 OR instr(checks, 'haiku-medium-ro') > 0 OR instr(checks, 'opus-high-ro') > 0 OR instr(checks, 'opus-xhigh-ro') > 0 OR instr(checks, 'sonnet-high-ro') > 0 OR instr(checks, 'sonnet-low-ro') > 0);

UPDATE epic_release_runs
SET evidence = replace(replace(replace(replace(replace(replace(replace(evidence, 'fable-high-ro', 'fable-high'), 'haiku-high-ro', 'haiku-high'), 'haiku-medium-ro', 'haiku-medium'), 'opus-high-ro', 'opus-high'), 'opus-xhigh-ro', 'opus-xhigh'), 'sonnet-high-ro', 'sonnet-high'), 'sonnet-low-ro', 'sonnet-low')
WHERE (instr(evidence, 'fable-high-ro') > 0 OR instr(evidence, 'haiku-high-ro') > 0 OR instr(evidence, 'haiku-medium-ro') > 0 OR instr(evidence, 'opus-high-ro') > 0 OR instr(evidence, 'opus-xhigh-ro') > 0 OR instr(evidence, 'sonnet-high-ro') > 0 OR instr(evidence, 'sonnet-low-ro') > 0);

UPDATE steps
SET agent = replace(replace(replace(replace(replace(replace(replace(agent, 'fable-high-ro', 'fable-high'), 'haiku-high-ro', 'haiku-high'), 'haiku-medium-ro', 'haiku-medium'), 'opus-high-ro', 'opus-high'), 'opus-xhigh-ro', 'opus-xhigh'), 'sonnet-high-ro', 'sonnet-high'), 'sonnet-low-ro', 'sonnet-low')
WHERE end_value = '' AND (instr(agent, 'fable-high-ro') > 0 OR instr(agent, 'haiku-high-ro') > 0 OR instr(agent, 'haiku-medium-ro') > 0 OR instr(agent, 'opus-high-ro') > 0 OR instr(agent, 'opus-xhigh-ro') > 0 OR instr(agent, 'sonnet-high-ro') > 0 OR instr(agent, 'sonnet-low-ro') > 0);

UPDATE evidence_runs
SET spec = replace(replace(replace(replace(replace(replace(replace(spec, 'fable-high-ro', 'fable-high'), 'haiku-high-ro', 'haiku-high'), 'haiku-medium-ro', 'haiku-medium'), 'opus-high-ro', 'opus-high'), 'opus-xhigh-ro', 'opus-xhigh'), 'sonnet-high-ro', 'sonnet-high'), 'sonnet-low-ro', 'sonnet-low')
WHERE state <> 'ended' AND (instr(spec, 'fable-high-ro') > 0 OR instr(spec, 'haiku-high-ro') > 0 OR instr(spec, 'haiku-medium-ro') > 0 OR instr(spec, 'opus-high-ro') > 0 OR instr(spec, 'opus-xhigh-ro') > 0 OR instr(spec, 'sonnet-high-ro') > 0 OR instr(spec, 'sonnet-low-ro') > 0);

-- +goose Down
-- Not undone: the read-only profiles no longer exist, so a name this migration rewrote stays plain. The Down writes
-- nothing back.
