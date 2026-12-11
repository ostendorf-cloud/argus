-- Reference repositories of the plan step. The owner may name up to two repositories of the
-- workspace that the plan session of an idea reads before it plans. The list is stored with the
-- idea as objects of repository and why. The workspace switch lets the server pick the
-- repositories of earlier work when the owner named none. It is on by default.
ALTER TABLE work_item ADD COLUMN plan_references jsonb NOT NULL DEFAULT '[]';
ALTER TABLE settings ADD COLUMN plan_reads_earlier_work boolean NOT NULL DEFAULT true;
