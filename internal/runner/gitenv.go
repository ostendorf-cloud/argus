package runner

import (
	"os"
	"strings"
)

// sessionGitEnv is the git configuration of a session, as environment entries. The commands
// of a session use no git configuration of the device: not the global file, not the one of
// the XDG directory and not the system file. Without them the credential helpers, URL
// rewrites, aliases and hook paths of the owner do not apply. The identity comes from the
// GIT_AUTHOR and GIT_COMMITTER variables of the job, signing is off, and the build caches
// are redirected by variables, so none of them needs the files. The settings below reach
// git as command line level configuration, which no file can override.
//
// What a session loses: a rewrite such as url.<base>.insteadOf and a host specific setting
// of the owner do not apply to git inside a session. The runner does the clone and the push
// itself.
func sessionGitEnv() map[string]string {
	return map[string]string{
		"GIT_CONFIG_GLOBAL":   os.DevNull,
		"GIT_CONFIG_NOSYSTEM": "1",
		"GIT_ATTR_NOSYSTEM":   "1",
		"GIT_ASKPASS":         "",
		"SSH_ASKPASS":         "",
		"GIT_TERMINAL_PROMPT": "0",
		// A signing key of the device is out of reach in the sandbox, and the commits are
		// Argus' own, not the owner's. An empty credential helper clears any list.
		"GIT_CONFIG_COUNT":   "2",
		"GIT_CONFIG_KEY_0":   "commit.gpgsign",
		"GIT_CONFIG_VALUE_0": "false",
		"GIT_CONFIG_KEY_1":   "credential.helper",
		"GIT_CONFIG_VALUE_1": "",
	}
}

// gitEnvDropped are variables of the runner's own environment that change what a git call
// reads or where it writes. The runner's git calls set what they need explicitly, so these
// are not inherited. GIT_AUTHOR_* and GIT_COMMITTER_* are kept.
var gitEnvDropped = []string{
	"GIT_DIR", "GIT_COMMON_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY",
	"GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_NAMESPACE", "GIT_REPLACE_REF_BASE", "GIT_NO_REPLACE_OBJECTS",
	"GIT_SSH", "GIT_SSH_COMMAND", "GIT_SSH_VARIANT", "GIT_PROXY_COMMAND", "GIT_EXTERNAL_DIFF", "GIT_TEMPLATE_DIR",
	"GIT_SSL_NO_VERIFY", "GIT_EDITOR", "GIT_SEQUENCE_EDITOR", "GIT_PAGER", "GIT_ALLOW_PROTOCOL",
}

// gitEnvDroppedPrefixes drop every variable that starts with them: configuration passed
// through the environment, and trace output that could print a request header.
var gitEnvDroppedPrefixes = []string{"GIT_CONFIG", "GIT_TRACE", "GIT_CURL"}

// gitBaseEnv is env without the variables that would change a git call of the runner.
func gitBaseEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		drop := false
		for _, n := range gitEnvDropped {
			drop = drop || name == n
		}
		for _, p := range gitEnvDroppedPrefixes {
			drop = drop || strings.HasPrefix(name, p)
		}
		if !drop {
			out = append(out, kv)
		}
	}
	return out
}
