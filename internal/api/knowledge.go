package api

import "encoding/json"

// KnowledgeBundleVersion is the version of the bundle format.
const KnowledgeBundleVersion = 1

// KnowledgeBundle is the state of the configuration repository as the runner installs it.
// The server builds it from the files of one commit and stores the exact bytes of its JSON
// form. The hash of those bytes names the bundle.
//
// Skill text is in the canonical form of the server, not the form the author wrote. The
// runner and the CLI never read the front matter of an author.
type KnowledgeBundle struct {
	Version int    `json:"version"`
	Commit  string `json:"commit"`
	// Instructions is the AGENTS.md of the configuration repository, unchanged.
	Instructions string `json:"instructions"`
	// Skills are sorted by name. The paths of their files are relative to the skill directory.
	Skills []BundleSkill `json:"skills"`
	// Settings is the canonical JSON of tools/claude/settings.json, validated by the server.
	Settings json.RawMessage `json:"settings"`
	// Hooks are the files of tools/claude/hooks, sorted by path. The paths are relative to
	// the hooks directory and the mode is always 0755.
	Hooks []BundleFile `json:"hooks"`
	// Repositories are the instructions of the owner for repositories of other people, one
	// entry per repository that has an AGENTS.md below repositories/ in the configuration
	// repository, sorted by name. It is left out when there are none, so a bundle without
	// them keeps its bytes.
	Repositories []BundleRepository `json:"repositories,omitempty"`
}

// BundleRepository holds the instructions of the owner for one target repository.
type BundleRepository struct {
	// Name is owner/name in lower case. The runner matches it with the lower case name of the job.
	Name         string `json:"name"`
	Instructions string `json:"instructions"`
}

// BundleSkill is one skill with all its files. Skill names are unique in a bundle, so every
// skill is installed next to the others whatever repository it belongs to.
type BundleSkill struct {
	Name string `json:"name"`
	// Repository is the lower case owner/name that the skill belongs to. It is empty for a
	// global skill. It decides which jobs name the skill in their brief, not what is installed.
	Repository string       `json:"repository,omitempty"`
	Files      []BundleFile `json:"files"`
}

// BundleFile is one regular file of a bundle. Mode is 0644 or 0755. SHA256 is the lower
// case hexadecimal digest of Content.
type BundleFile struct {
	Path    string `json:"path"`
	Mode    int    `json:"mode"`
	SHA256  string `json:"sha256"`
	Content []byte `json:"content"`
}

// KnowledgeRef is what a job carries to name the bundle that a runner must install.
// Hash is the lower case hexadecimal SHA-256 of the exact bundle bytes.
type KnowledgeRef struct {
	Commit string `json:"commit"`
	Hash   string `json:"hash"`
	Size   int    `json:"size"`
}
