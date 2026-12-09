-- Rules of the owner for repositories of other people. A skill below
-- repositories/<owner>/<name>/skills of the configuration repository belongs to that repository.
-- repository is the lower case owner/name, empty for a global skill. Skill names are unique in
-- a state, so the primary key stays. path is the path of the SKILL.md in the configuration
-- repository, empty for a row that was stored before this column existed.
ALTER TABLE config_skill ADD COLUMN repository text NOT NULL DEFAULT '';
ALTER TABLE config_skill ADD COLUMN path text NOT NULL DEFAULT '';
