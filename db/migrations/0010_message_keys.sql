-- Texts the server writes for the owner, as data. msg is a JSON object {"key": "...",
-- "params": {...}} that the web app renders in the language of the owner. The text columns
-- stay: they hold the English text, which is the fallback for rows without a message and for
-- keys the web app does not know. Rows that exist before this migration have no message.
ALTER TABLE audit_log ADD COLUMN msg jsonb;
ALTER TABLE card ADD COLUMN msg jsonb;

-- The summary of a slice, written for the owner in the language of the owner. A slice keeps
-- it on its work item. It never goes to GitHub.
ALTER TABLE work_item ADD COLUMN summary text NOT NULL DEFAULT '';

-- The English title of the slice a work item implements. It feeds the pull request title and
-- the squash commit. title stays what the owner typed, for lists and pages. Empty for an item
-- that never had a plan: its title is used then.
ALTER TABLE work_item ADD COLUMN change_title text NOT NULL DEFAULT '';

-- The language of the texts that sessions write to the owner, such as the summary of a plan
-- or a question. Empty means the default locale of the server configuration.
ALTER TABLE settings
    ADD COLUMN owner_locale text NOT NULL DEFAULT ''
    CHECK (owner_locale = '' OR owner_locale ~ '^[a-z]{2,3}-[A-Z]{2}$');
