-- A card can offer answers. options is a JSON array of {"key": "...", "label": "..."} objects,
-- key is empty for the options of a question of a session. recommend is the 1-based index of the
-- recommended option, 0 for none. Cards that exist before this migration have no options.
ALTER TABLE card
    ADD COLUMN options   jsonb   NOT NULL DEFAULT '[]',
    ADD COLUMN recommend integer NOT NULL DEFAULT 0 CHECK (recommend >= 0);

-- A commit of the pull request fails a check that only the owner can fix.
ALTER TABLE work_item DROP CONSTRAINT work_item_card_reason_check;
ALTER TABLE work_item ADD CONSTRAINT work_item_card_reason_check CHECK (card_reason IN
    ('', 'question', 'budget', 'attempts', 'rework_cap', 'unavailable', 'plan_gate', 'commit_signature'));

ALTER TABLE card DROP CONSTRAINT card_reason_check;
ALTER TABLE card ADD CONSTRAINT card_reason_check CHECK (reason IN
    ('question', 'budget', 'attempts', 'rework_cap', 'unavailable', 'plan_gate', 'commit_signature'));
