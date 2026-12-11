package runner

import "slices"

// homeDenyGroups are the paths below the home directory that a session may neither read nor
// write. The list is the one place that names them. Each group has a reason, and a new
// entry goes into the group it belongs to. Tool caches that a build needs, such as the
// module and package caches, are not here: the build cache of the run redirects them.
var homeDenyGroups = []struct {
	reason string
	paths  []string
}{
	{"keys and agents", []string{".ssh", ".gnupg", ".password-store", ".local/share/keyrings", ".age", ".config/age", ".config/sops"}},
	{"Git and forge logins", []string{
		".netrc", ".git-credentials", ".config/git/credentials", ".config/gh", ".config/hub", ".config/glab-cli",
	}},
	{"cloud and cluster logins", []string{
		".aws", ".kube", ".azure", ".config/gcloud", ".oci", ".config/doctl", ".config/hcloud", ".boto", ".s3cfg",
	}},
	{"container registry logins", []string{".docker", ".config/containers/auth.json"}},
	{"infrastructure tool logins", []string{
		".terraform.d/credentials.tfrc.json", ".terraformrc", ".vault-token", ".pulumi", ".config/pulumi", ".config/op", ".op", ".config/rclone",
	}},
	{"package registry tokens", []string{
		".npmrc", ".yarnrc.yml", ".pypirc", ".gem/credentials", ".cargo/credentials", ".cargo/credentials.toml",
	}},
	{"shell and tool history", []string{
		".bash_history", ".zsh_history", ".zsh_sessions", ".python_history", ".psql_history", ".mysql_history",
		".sqlite_history", ".node_repl_history", ".lesshst", ".local/share/fish/fish_history",
	}},
	{"keychains and the login of the owner's own CLI", []string{"Library/Keychains", ".claude/.credentials.json"}},
}

// homeDenyPaths is every entry of homeDenyGroups, relative to the home directory.
func homeDenyPaths() []string {
	var out []string
	for _, g := range homeDenyGroups {
		out = append(out, g.paths...)
	}
	return slices.Compact(out)
}
