-- Decision records of a repository of other people live in the configuration repository, in
-- repositories/<owner>/<name>/decisions. They are cached beside the global records.
--
-- rule_key is the lower case owner/name of the repository such a record belongs to. It is empty
-- for every other record. A row with a rule key has no repository_id: the repository is looked up
-- by name when the rows are read, so a repository added later finds its records at once.
ALTER TABLE decision_record ADD COLUMN rule_key text NOT NULL DEFAULT '';

CREATE INDEX decision_record_rule_idx ON decision_record (workspace_id, rule_key) WHERE rule_key <> '';
