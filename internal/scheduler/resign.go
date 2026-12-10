package scheduler

// short is a commit hash as people quote it.
func short(sha string) string { return sha[:min(7, len(sha))] }
