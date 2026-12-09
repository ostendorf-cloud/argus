-- The knowledge a target repository carries in its own files, read at the head of the default
-- branch through the GitHub API: AGENTS.md, CLAUDE.md, the link .claude/skills, the skills
-- under .agents/skills and docs/concept.md. Argus reads these files and never writes them.
--
-- Everything here is a cache of files. A refresh replaces it. Text from the repository is
-- untrusted and capped before it is stored.

CREATE TABLE repo_knowledge (
    workspace_id    text NOT NULL,
    repository_id   text NOT NULL,
    -- The commit at the head of the default branch when the tree was read, and the ETag of
    -- the tree answer. An unchanged tree answers 304.
    head_sha        text NOT NULL DEFAULT '',
    tree_etag       text NOT NULL DEFAULT '',
    has_agents_md   boolean NOT NULL DEFAULT false,
    has_claude_md   boolean NOT NULL DEFAULT false,
    -- True when AGENTS.md or CLAUDE.md exists as a link. A session gets only regular files.
    agents_md_link  boolean NOT NULL DEFAULT false,
    claude_md_link  boolean NOT NULL DEFAULT false,
    -- True when .claude/skills is a link.
    has_skills_link boolean NOT NULL DEFAULT false,
    -- The blob sha and the text of docs/concept.md. Empty when the file is missing or larger
    -- than the cap. The concept is not used yet.
    concept_blob    text NOT NULL DEFAULT '',
    concept_text    text NOT NULL DEFAULT '',
    -- The blob shas of docs/decisions/*.md as {"path": "sha"}. The texts are not read yet.
    decision_blobs  jsonb NOT NULL DEFAULT '{}',
    -- A remark about the last good read, for example that skills were left out over the cap.
    note            text NOT NULL DEFAULT '',
    -- When the last refresh ended, good or bad.
    refreshed_at    timestamptz,
    -- The reason the last refresh failed, empty after a good one. The rows stay as they were.
    error           text NOT NULL DEFAULT '',
    PRIMARY KEY (repository_id),
    FOREIGN KEY (workspace_id, repository_id) REFERENCES repository (workspace_id, id)
);

-- The skills of a repository. name is the name of the directory under .agents/skills. A skill
-- with a problem is kept with the problem set and is never used.
CREATE TABLE repo_skill (
    workspace_id  text NOT NULL,
    repository_id text NOT NULL,
    name          text NOT NULL,
    path          text NOT NULL,
    blob_sha      text NOT NULL,
    -- A digest of the other files of the skill directory in the tree, so a change there is seen.
    dir_sig       text NOT NULL DEFAULT '',
    description   text NOT NULL DEFAULT '',
    metadata      jsonb NOT NULL DEFAULT '{}',
    tags          text[] NOT NULL DEFAULT '{}',
    -- The tags as one text, because the search column needs an immutable expression.
    tag_text      text NOT NULL DEFAULT '',
    paths         text[] NOT NULL DEFAULT '{}',
    ci_job        text NOT NULL DEFAULT '',
    body          text NOT NULL DEFAULT '',
    file_count    integer NOT NULL DEFAULT 1,
    bytes         integer NOT NULL DEFAULT 0,
    problem       text NOT NULL DEFAULT '',
    -- A hit in the name weighs most, then description and tags, then the body.
    search        tsvector GENERATED ALWAYS AS (
        setweight(to_tsvector('simple', name), 'A') ||
        setweight(to_tsvector('simple', description || ' ' || tag_text), 'B') ||
        setweight(to_tsvector('simple', body), 'C')) STORED,
    PRIMARY KEY (repository_id, name),
    FOREIGN KEY (workspace_id, repository_id) REFERENCES repository (workspace_id, id)
);

CREATE INDEX repo_skill_search_idx ON repo_skill USING gin (search);
CREATE INDEX repo_skill_workspace_idx ON repo_skill (workspace_id);

-- The skills of the configuration repository weigh the same way.
DROP INDEX config_skill_search_idx;
ALTER TABLE config_skill DROP COLUMN search;
ALTER TABLE config_skill ADD COLUMN search tsvector GENERATED ALWAYS AS (
    setweight(to_tsvector('simple', name), 'A') ||
    setweight(to_tsvector('simple', description || ' ' || tag_text), 'B') ||
    setweight(to_tsvector('simple', body), 'C')) STORED;
CREATE INDEX config_skill_search_idx ON config_skill USING gin (search);

-- Where a work item came from, when Argus made it by itself. "prepare" is the item that adds
-- the agent files to a repository. At most one open item per repository holds an origin.
ALTER TABLE work_item ADD COLUMN origin text NOT NULL DEFAULT '';
CREATE UNIQUE INDEX work_item_open_origin_idx ON work_item (repository_id, origin)
    WHERE origin <> '' AND deleted_at IS NULL AND phase NOT IN ('done', 'cancelled');
