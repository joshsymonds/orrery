-- +goose Up
-- The blueprint tables hold one design's blueprint record, orrery.v1's BlueprintRecord: its sheets, pins, captures, diffs,
-- verdicts, landing sentences and strays. Every table is keyed by design, the design the record is of, and then by the
-- key its message names: a sheet's id, a region's key within its sheet, a capture's id, a pin's number. A repeated field
-- is a table of its own, numbered by position. A message field that the record may leave unset is NULL in its table when
-- it is unset: a sheet's capture_artifact_kind, and a region's four place columns. A string the record leaves empty stores
-- ''. An enum stores its number, and the times are unix seconds. Nothing reads or writes these tables yet.

-- The sheets of a design's drawing, one row per sheet, by its id. family is the sheet's SheetFamily: 1 a shape, 2 a
-- measure, 3 a scenario. side_effect is 1 when the sheet is a side effect of the work, and captured is 1 when a capture of
-- it is taken. capture_artifact_kind is the artifact kind of the sheet's capture ref, NULL for a drawn sheet with none. The
-- capture ref's harness paths and argv are in blueprint_capture_lists.
CREATE TABLE blueprint_sheets (
    design TEXT NOT NULL,
    id TEXT NOT NULL,
    kind TEXT NOT NULL,
    family INTEGER NOT NULL CHECK (family IN (0, 1, 2, 3)),
    name TEXT NOT NULL,
    side_effect INTEGER NOT NULL CHECK (side_effect IN (0, 1)),
    captured INTEGER NOT NULL CHECK (captured IN (0, 1)),
    capture_artifact_kind TEXT NULL,
    PRIMARY KEY (design, id)
);

-- The lists of a sheet's capture ref: list is 'harness_paths' or 'argv', and value is one entry of it, at position.
CREATE TABLE blueprint_capture_lists (
    design TEXT NOT NULL,
    sheet TEXT NOT NULL,
    list TEXT NOT NULL CHECK (list IN ('harness_paths', 'argv')),
    position INTEGER NOT NULL,
    value TEXT NOT NULL,
    PRIMARY KEY (design, sheet, list, position)
);

-- The revisions of a sheet, numbered from 1 for the first drawn. sentence says what the sheet shows at the revision, and
-- the hashes are of its artifact, its first picture and its final picture. what_changed and self_check are the drafter's
-- sentences on the revision.
CREATE TABLE blueprint_revisions (
    design TEXT NOT NULL,
    sheet TEXT NOT NULL,
    number INTEGER NOT NULL,
    sentence TEXT NOT NULL,
    artifact_hash TEXT NOT NULL,
    first_picture_hash TEXT NOT NULL,
    final_picture_hash TEXT NOT NULL,
    what_changed TEXT NOT NULL,
    self_check TEXT NOT NULL,
    PRIMARY KEY (design, sheet, number)
);

-- The judge's notes on a revision, one row each, at position. what is what the note is about and text what the judge found.
CREATE TABLE blueprint_judge_notes (
    design TEXT NOT NULL,
    sheet TEXT NOT NULL,
    number INTEGER NOT NULL,
    position INTEGER NOT NULL,
    what TEXT NOT NULL,
    text TEXT NOT NULL,
    PRIMARY KEY (design, sheet, number, position)
);

-- The regions of a sheet, by their stable key. The place columns are the region's box in the sheet's own units, NULL
-- when the sheet is drawn from text. text is the target text of a region drawn from text. disposition is the
-- RegionDisposition number, from 1 stays to 5 won't build. wont_build_why and how_checked are the reasons a region won't
-- be built and how it is checked, '' when not set, and unchecked is 1 when nothing checks a region that won't be built.
CREATE TABLE blueprint_regions (
    design TEXT NOT NULL,
    sheet TEXT NOT NULL,
    region TEXT NOT NULL,
    place_x REAL NULL,
    place_y REAL NULL,
    place_width REAL NULL,
    place_height REAL NULL,
    text TEXT NOT NULL,
    disposition INTEGER NOT NULL CHECK (disposition IN (0, 1, 2, 3, 4, 5)),
    wont_build_why TEXT NOT NULL,
    how_checked TEXT NOT NULL,
    unchecked INTEGER NOT NULL CHECK (unchecked IN (0, 1)),
    PRIMARY KEY (design, sheet, region)
);

-- The epics planned to change a region, by id, in the order they were planned, one row each at position.
CREATE TABLE blueprint_region_epics (
    design TEXT NOT NULL,
    sheet TEXT NOT NULL,
    region TEXT NOT NULL,
    position INTEGER NOT NULL,
    epic TEXT NOT NULL,
    PRIMARY KEY (design, sheet, region, position)
);

-- The pins of a design, by their number, unique within it. A pin sits on a region of a sheet and says words that must be
-- true, for a requirement and an epic. moved_at_revision is the revision the pin moved at, 0 when it has not moved.
CREATE TABLE blueprint_pins (
    design TEXT NOT NULL,
    number INTEGER NOT NULL,
    sheet TEXT NOT NULL,
    region TEXT NOT NULL,
    words TEXT NOT NULL,
    requirement TEXT NOT NULL,
    epic TEXT NOT NULL,
    moved_at_revision INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (design, number)
);

-- The captures of a design's series, by id, in the order they were taken. kind is the CaptureKind number, from 1 base to 7
-- recut. ordinal is the capture's place in the series, from 1 at the base. epic is '' for the base, and commit_sha is the
-- commit the capture was taken at.
CREATE TABLE blueprint_captures (
    design TEXT NOT NULL,
    id TEXT NOT NULL,
    kind INTEGER NOT NULL CHECK (kind IN (0, 1, 2, 3, 4, 5, 6, 7)),
    epic TEXT NOT NULL,
    ordinal INTEGER NOT NULL,
    commit_sha TEXT NOT NULL,
    time INTEGER NOT NULL,
    PRIMARY KEY (design, id)
);

-- The diffs of a design, one row for each capture of each sheet that changed.
CREATE TABLE blueprint_diffs (
    design TEXT NOT NULL,
    capture TEXT NOT NULL,
    sheet TEXT NOT NULL,
    PRIMARY KEY (design, capture, sheet)
);

-- The regions that changed in a diff, one row each. merged is 1 when the release merged the changes of the epics that
-- touched the region.
CREATE TABLE blueprint_diff_changes (
    design TEXT NOT NULL,
    capture TEXT NOT NULL,
    sheet TEXT NOT NULL,
    region TEXT NOT NULL,
    merged INTEGER NOT NULL CHECK (merged IN (0, 1)),
    PRIMARY KEY (design, capture, sheet, region)
);

-- The epics whose base-to-tip diffs touched a changed region, by id, in the order they were planned, one row each at
-- position.
CREATE TABLE blueprint_diff_change_epics (
    design TEXT NOT NULL,
    capture TEXT NOT NULL,
    sheet TEXT NOT NULL,
    region TEXT NOT NULL,
    position INTEGER NOT NULL,
    epic TEXT NOT NULL,
    PRIMARY KEY (design, capture, sheet, region, position)
);

-- The restyled marks of a changed region whose look changed while its outline stayed: a row is a mark, and the two
-- hashes are the picture at the base and the picture at the tip.
CREATE TABLE blueprint_restyled (
    design TEXT NOT NULL,
    capture TEXT NOT NULL,
    sheet TEXT NOT NULL,
    region TEXT NOT NULL,
    base_picture_hash TEXT NOT NULL,
    tip_picture_hash TEXT NOT NULL,
    PRIMARY KEY (design, capture, sheet, region)
);

-- The judges' verdicts on a pin at a capture, one row each. outcome is the VerdictOutcome number: 1 holds, 2 fails, 3
-- undetermined.
CREATE TABLE blueprint_verdicts (
    design TEXT NOT NULL,
    pin INTEGER NOT NULL,
    capture TEXT NOT NULL,
    outcome INTEGER NOT NULL CHECK (outcome IN (0, 1, 2, 3)),
    PRIMARY KEY (design, pin, capture)
);

-- The findings of a verdict, one row for each claim a judge checked, at position. material is 1 when the finding bears on
-- the verdict.
CREATE TABLE blueprint_verdict_findings (
    design TEXT NOT NULL,
    pin INTEGER NOT NULL,
    capture TEXT NOT NULL,
    position INTEGER NOT NULL,
    claim TEXT NOT NULL,
    observed TEXT NOT NULL,
    material INTEGER NOT NULL CHECK (material IN (0, 1)),
    PRIMARY KEY (design, pin, capture, position)
);

-- The changes made outside the contract, one row each at position: what changed, the epic that made it, whether the
-- epic's planner raised it to the owner, and the planner's reason for raising it or for not.
CREATE TABLE blueprint_strays (
    design TEXT NOT NULL,
    position INTEGER NOT NULL,
    what TEXT NOT NULL,
    epic TEXT NOT NULL,
    raised_to_owner INTEGER NOT NULL CHECK (raised_to_owner IN (0, 1)),
    planner_reason TEXT NOT NULL,
    PRIMARY KEY (design, position)
);

-- What each epic will do to each sheet, and what it did, one row for each epic and sheet.
CREATE TABLE blueprint_landing_sentences (
    design TEXT NOT NULL,
    epic TEXT NOT NULL,
    sheet TEXT NOT NULL,
    will TEXT NOT NULL,
    did TEXT NOT NULL,
    PRIMARY KEY (design, epic, sheet)
);

-- +goose Down
-- The blueprint tables are dropped, each one 00211_magnum_blueprints.sql creates, restoring the schema of version 210.
DROP TABLE blueprint_landing_sentences;
DROP TABLE blueprint_strays;
DROP TABLE blueprint_verdict_findings;
DROP TABLE blueprint_verdicts;
DROP TABLE blueprint_restyled;
DROP TABLE blueprint_diff_change_epics;
DROP TABLE blueprint_diff_changes;
DROP TABLE blueprint_diffs;
DROP TABLE blueprint_captures;
DROP TABLE blueprint_pins;
DROP TABLE blueprint_region_epics;
DROP TABLE blueprint_regions;
DROP TABLE blueprint_judge_notes;
DROP TABLE blueprint_revisions;
DROP TABLE blueprint_capture_lists;
DROP TABLE blueprint_sheets;
