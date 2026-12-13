package runner

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"github.com/ostendorf-cloud/argus/internal/knowledge"
)

// The floor is what a configuration repository can never change. It is code, not data: the
// repository supplies lists of entries, and the runner decides what they may hold.
//
//	F1  The runner sets after the merge: sandbox.enabled, failIfUnavailable,
//	    allowUnsandboxedCommands=false, autoAllowBashIfSandboxed and
//	    disableSkillShellExecution. A repository cannot reach these keys.
//	F2  Only the typed fields of knowledge.ToolSettings are decoded and marshalled. Keys
//	    such as excludedCommands, env, defaultMode, additionalDirectories, disableAllHooks
//	    or apiKeyHelper are refused, and so is every other unknown key.
//	F3  The deny rules of the runner are always present. New ones keep a session from
//	    editing the installed skills, the rules directory, the installed CLAUDE.md, the
//	    marker and the hooks. A deny rule wins over an allow rule in the CLI.
//	F4  allowWrite entries below the home directory are accepted only inside the work tree of
//	    the run. Outside the home directory they are refused when they equal, contain or lie
//	    inside the root, the home directory, the state and configuration directories, a
//	    system directory or a shared temporary directory, and when they are not on the short
//	    list writeAllowlist. Symbolic links are resolved, and on macOS case is ignored and an
//	    absolute or ~/ entry with a character outside ASCII is refused. A "./" entry is
//	    written as the absolute path in the work tree.
//	F5  denyRead and the Read deny rules always hold the entries of the runner and the
//	    credential paths of the device.
//	F6  Network and rule entries are checked again with the rules of the server.
//	F7  Hooks come only from the materialised hooks directory. The runner rewrites
//	    ${ARGUS_HOOKS} to its absolute path, and a hook file must be in the bundle.
//	F8  The session runs with --setting-sources user (internal/session). No settings file,
//	    hook or skill of the working tree is read.
//	F9  The environment of a session (sessionEnv) takes nothing from the repository.
//	F10 The build cache of the repository of the run is the one place below the home directory
//	    outside the work tree that a session may write. The runner adds it as a base entry
//	    of allowWrite and allowRead, and it denies reading the rest of the cache root. A
//	    configuration entry never gets there: the state directory stays refused in F4, and
//	    the typed settings have no allowRead.
//	F11 The reference checkouts of a job (reference.go) lie below <state>/reference and are
//	    read only. The reference root is denied for reading and writing in the sandbox and
//	    for Edit and Write in the file tools. The Read tool has no deny rule for the root,
//	    the sandbox denyRead entry covers it. The runner adds the directories of the
//	    run as allowRead entries and as Read allow rules, and nothing else below the root.
//	    Nothing below the root is ever writable, and a configuration entry never reaches it:
//	    the state directory stays refused in F4. The checkout has no .git directory, holds
//	    no link, and its instruction and settings files carry the suffix .reference.
//	F12 The skills of a run lie in <state>/runskills/<run id> (runskills.go) and hold the
//	    global skills and those of the repository of the job, nothing of another repository.
//	    The root is never denied: it is the parent of the directory of the run. The runner
//	    denies every other run's directory that exists at the start, one by one, in the
//	    sandbox and for the file tools (restrictRunSkills), and it adds the directory of the
//	    run as an allowRead entry and a Read allow rule. No deny entry is that directory or
//	    lies above it. The bundle store <state>/knowledge is denied for reading
//	    too, and so are projects/ and sessions/ of the configuration directory, which hold
//	    the transcripts of other sessions. The CLI loads the directory with --plugin-dir.
//
// The merge order: decode the settings of the bundle strictly (F2, F6), check F4 and F7,
// build every list as the entries of the runner followed by the entries of the repository,
// take every scalar from the runner, marshal. A last check reads the result back and refuses
// a configuration that lost a rule of the floor.

// floorError is a violation of the floor. The run fails before its session starts.
type floorError struct{ rule string }

func (e *floorError) Error() string { return "configuration violates the floor: " + e.rule }

func violation(format string, args ...any) error {
	return &floorError{rule: fmt.Sprintf(format, args...)}
}

// runnerSettings are the list entries the runner sets itself. A scalar is not here: the
// merge sets every scalar in one place.
type runnerSettings struct {
	Deny      []string
	DenyRead  []string
	DenyWrite []string
	// AllowWrite and AllowRead hold the build cache of the repository of the run (F10).
	// AllowRead also holds the reference checkouts of the run (F11).
	AllowWrite []string
	AllowRead  []string
	// Allow holds the Read rules of the reference checkouts of the run (F11).
	Allow []string
}

// floorPaths are the paths the floor needs. Every path is absolute.
type floorPaths struct {
	// Home is the home directory of the user the session runs as.
	Home string
	// StateDir is the state directory of the runner.
	StateDir string
	// ConfigDirs is the configuration directory of the sessions, as given and with its
	// symbolic links resolved when they differ.
	ConfigDirs []string
	// WorkDir is the work tree of the session. A "./" entry lies below it.
	WorkDir string
	// HooksDir is the directory of the hook files of the bundle. Empty without a bundle.
	HooksDir string
	// HookFiles are the names of the hook files in the bundle.
	HookFiles map[string]bool
}

// credentialPaths are paths below the home directory that hold credentials and history. They
// are denied for reading and for writing. The groups are in denylist.go.
var credentialPaths = homeDenyPaths()

// protectedSystem are system directories that allowWrite must not touch. The shared
// temporary directories are here too: any process of the user can plant files there. Both
// spellings of the macOS links are listed, and the entries are resolved as well.
var protectedSystem = []string{
	"/etc", "/private/etc", "/usr", "/bin", "/sbin", "/var", "/private/var", "/System", "/Library",
	"/tmp", "/private/tmp", "/var/tmp", "/private/var/tmp",
}

// caseFold is true where a default volume ignores case. Paths are compared folded there, so
// ~/.SSH is the same directory as ~/.ssh.
var caseFold = runtime.GOOS == "darwin"

func fold(s string) string {
	if caseFold {
		return strings.ToLower(s)
	}
	return s
}

// floorHome returns the home directory used by the floor.
func floorHome() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return "", errors.New("the home directory of the user is unknown, so the credential paths cannot be protected")
	}
	return filepath.Clean(home), nil
}

// resolved returns p and, when it differs, p with its symbolic links resolved. The part of
// the path that does not exist yet is kept as it is.
func resolved(p string) []string {
	out := []string{p}
	cur, rest := p, ""
	for {
		if r, err := filepath.EvalSymlinks(cur); err == nil {
			full := filepath.Join(r, rest)
			if full != p {
				out = append(out, full)
			}
			return out
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return out
		}
		rest = filepath.Join(filepath.Base(cur), rest)
		cur = parent
	}
}

// within reports whether a is b or lies below b.
func within(a, b string) bool {
	if b == "/" {
		return true
	}
	a, b = fold(a), fold(b)
	return a == b || strings.HasPrefix(a, b+"/")
}

// workPath turns a "./" entry into the absolute path inside the work tree. Every other entry
// stays as it is. The CLI is not asked what a relative path means in an inline settings
// document: the runner writes the path it checked.
func workPath(entry, workDir string) string {
	rest, ok := strings.CutPrefix(entry, "./")
	if !ok || workDir == "" {
		return entry
	}
	return filepath.Join(workDir, rest)
}

func workPaths(entries []string, workDir string) []string {
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = workPath(e, workDir)
	}
	return out
}

// checkAllowWrite applies F4 to one entry of sandbox.filesystem.allowWrite.
func checkAllowWrite(entry string, p floorPaths) error {
	// Where the volume folds case and normalises Unicode, a non-ASCII name can spell a
	// protected path in a form the comparison does not see. The standard library has no
	// normalisation and no full case folding, so such an entry is refused instead.
	if caseFold && (strings.HasPrefix(entry, "~/") || strings.HasPrefix(entry, "/")) && !isASCII(entry) {
		return violation("sandbox.filesystem.allowWrite entry %q holds a character outside ASCII, which the floor cannot compare on this volume (F4)", shorten(entry, 80))
	}
	var abs string
	switch {
	case strings.HasPrefix(entry, "~/"):
		abs = filepath.Join(p.Home, entry[2:])
	case strings.HasPrefix(entry, "./"):
		if p.WorkDir == "" {
			return violation("sandbox.filesystem.allowWrite entry %q needs a work tree (F4)", shorten(entry, 80))
		}
		abs = workPath(entry, p.WorkDir)
	case strings.HasPrefix(entry, "/"):
		abs = filepath.Clean(entry)
	default:
		return violation("sandbox.filesystem.allowWrite entry %q is not an absolute, ~/ or ./ path (F4)", shorten(entry, 80))
	}
	// roots: an entry must not be or contain them.
	roots := []string{"/", p.Home}
	// trees: an entry must not be, contain or lie inside them.
	trees := []string{p.StateDir}
	trees = append(trees, p.ConfigDirs...)
	for _, rel := range credentialPaths {
		trees = append(trees, filepath.Join(p.Home, rel))
	}
	trees = append(trees, protectedSystem...)
	trees = append(trees, os.TempDir())

	var workDirs []string
	if p.WorkDir != "" {
		workDirs = resolved(p.WorkDir)
	}
	homes := resolved(p.Home)
	for _, e := range resolved(abs) {
		// The work tree of the run is writable anyway, and extra write paths are allowed
		// there and nowhere else below the home directory. The work tree lies below the
		// state directory, so it is exempt from the check of the paths around it. The
		// form of an entry that a symbolic link in the tree resolves to is judged on its
		// own: it lies outside the tree.
		if slices.ContainsFunc(workDirs, func(w string) bool { return within(e, w) }) {
			continue
		}
		if slices.ContainsFunc(homes, func(h string) bool { return within(e, h) }) {
			return violation("sandbox.filesystem.allowWrite entry %q lies below the home directory and outside the work tree of the run, which is the only place the floor allows (F4)", shorten(entry, 80))
		}
		for _, root := range roots {
			for _, rr := range resolved(root) {
				if within(rr, e) {
					return violation("sandbox.filesystem.allowWrite entry %q is or contains %s (F4)", shorten(entry, 80), rr)
				}
			}
		}
		for _, tree := range trees {
			for _, tt := range resolved(tree) {
				if within(e, tt) || within(tt, e) {
					return violation("sandbox.filesystem.allowWrite entry %q touches the protected path %s (F4)", shorten(entry, 80), tt)
				}
			}
		}
		// Nothing else outside the work tree is writable, except the paths of the list.
		if !slices.ContainsFunc(writeAllowlist, func(a string) bool { return within(e, a) }) {
			return violation("sandbox.filesystem.allowWrite entry %q lies outside the work tree of the run and is not on the list of paths the floor allows (F4)", shorten(entry, 80))
		}
	}
	return nil
}

// writeAllowlist are the only paths outside the work tree that a configuration may add to
// allowWrite. They are two device nodes that tools write to as a sink or a terminal and that
// are no symbolic links. Every other write path outside the work tree is refused.
var writeAllowlist = []string{"/dev/null", "/dev/tty"}

// isASCII reports whether s has only ASCII bytes.
func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

var hookArgRE = regexp.MustCompile(`^[A-Za-z0-9._=:-]{1,64}$`)

// hookCommand applies F7 to one command: it must name a file of the bundle below
// ${ARGUS_HOOKS}, and it is rewritten to the absolute, quoted path of that file.
func hookCommand(cmd string, p floorPaths) (string, error) {
	rest, ok := strings.CutPrefix(cmd, knowledge.HooksVariable+"/")
	if !ok || p.HooksDir == "" {
		return "", violation("a hook command must start with %s/ (F7)", knowledge.HooksVariable)
	}
	parts := strings.Split(rest, " ")
	file, args := parts[0], parts[1:]
	switch {
	case !hookFileNameRE.MatchString(file):
		return "", violation("a hook command names the file %q, which is not a plain file name (F7)", shorten(file, 40))
	case !p.HookFiles[file]:
		return "", violation("the hook file %s is not in the bundle (F7)", file)
	case len(args) > knowledge.MaxHookArgs:
		return "", violation("a hook command has more than %d arguments (F7)", knowledge.MaxHookArgs)
	}
	for _, a := range args {
		if !hookArgRE.MatchString(a) || strings.Contains(a, "..") {
			return "", violation("a hook argument %q is not plain (F7)", shorten(a, 40))
		}
	}
	return strings.Join(append([]string{shellQuote(filepath.Join(p.HooksDir, file))}, args...), " "), nil
}

// shellQuote quotes a path for the shell the CLI runs a hook command with.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// parseBundleSettings decodes the settings of a bundle. Unknown keys are refused (F2), and
// the rules of the server run again (F6).
func parseBundleSettings(raw []byte) (knowledge.ToolSettings, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return knowledge.ToolSettings{}, nil
	}
	var typed knowledge.ToolSettings
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&typed); err != nil {
		return knowledge.ToolSettings{}, violation("the settings hold a key or a value that the floor does not allow: %s (F2)", shorten(err.Error(), 200))
	}
	s, err := knowledge.ParseToolSettings(raw)
	if err != nil {
		if strings.Contains(err.Error(), "network") {
			return knowledge.ToolSettings{}, violation("a network entry is refused: %s (F6)", shorten(err.Error(), 200))
		}
		return knowledge.ToolSettings{}, violation("the settings fail the checks of the server: %s (F2, F6)", shorten(err.Error(), 200))
	}
	return s, nil
}

// settingsOut is what the runner passes to --settings. Only these fields exist, so no other
// key can reach the CLI (F2).
type settingsOut struct {
	Permissions struct {
		Allow []string `json:"allow,omitempty"`
		Deny  []string `json:"deny"`
	} `json:"permissions"`
	Sandbox struct {
		Enabled                  bool `json:"enabled"`
		FailIfUnavailable        bool `json:"failIfUnavailable"`
		AutoAllowBashIfSandboxed bool `json:"autoAllowBashIfSandboxed"`
		AllowUnsandboxedCommands bool `json:"allowUnsandboxedCommands"`
		Network                  *struct {
			AllowedDomains []string `json:"allowedDomains,omitempty"`
			DeniedDomains  []string `json:"deniedDomains,omitempty"`
		} `json:"network,omitempty"`
		Filesystem struct {
			AllowWrite []string `json:"allowWrite,omitempty"`
			AllowRead  []string `json:"allowRead,omitempty"`
			DenyWrite  []string `json:"denyWrite,omitempty"`
			DenyRead   []string `json:"denyRead"`
		} `json:"filesystem"`
	} `json:"sandbox"`
	DisableSkillShellExecution bool `json:"disableSkillShellExecution"`
	// SyncClaudeAiSkills stays false: the CLI would write the skills of the signed-in account
	// into skills/synced of the configuration directory and load them.
	SyncClaudeAiSkills bool                             `json:"syncClaudeAiSkills"`
	Hooks              map[string][]knowledge.HookGroup `json:"hooks,omitempty"`
}

// union returns the entries of the runner followed by the entries of the repository that are
// new. The runner's entries keep their place.
func union(runner []string, repo []string) []string {
	out := slices.Clone(runner)
	for _, e := range repo {
		if !slices.Contains(out, e) {
			out = append(out, e)
		}
	}
	return out
}

// mergeSettings checks the settings of the repository against the floor and merges them with
// the entries of the runner. It returns the JSON for --settings.
func mergeSettings(base runnerSettings, repo knowledge.ToolSettings, p floorPaths) (string, error) {
	// F4 and F7 first: a violation fails before anything is merged.
	for _, e := range repo.Sandbox.Filesystem.AllowWrite {
		if err := checkAllowWrite(e, p); err != nil {
			return "", err
		}
	}
	var out settingsOut
	if len(repo.Hooks) > 0 {
		out.Hooks = map[string][]knowledge.HookGroup{}
		for ev, groups := range repo.Hooks {
			for _, g := range groups {
				ng := knowledge.HookGroup{Matcher: g.Matcher}
				for _, h := range g.Hooks {
					if h.Type != "command" {
						return "", violation("the type of a hook must be command (F7)")
					}
					cmd, err := hookCommand(h.Command, p)
					if err != nil {
						return "", err
					}
					ng.Hooks = append(ng.Hooks, knowledge.HookCommand{Type: "command", Command: cmd})
				}
				out.Hooks[ev] = append(out.Hooks[ev], ng)
			}
		}
	}

	// Lists are unions, runner entries first.
	out.Permissions.Allow = union(base.Allow, repo.Permissions.Allow)
	out.Permissions.Deny = union(base.Deny, repo.Permissions.Deny)
	if n := repo.Sandbox.Network; len(n.AllowedDomains)+len(n.DeniedDomains) > 0 {
		out.Sandbox.Network = &struct {
			AllowedDomains []string `json:"allowedDomains,omitempty"`
			DeniedDomains  []string `json:"deniedDomains,omitempty"`
		}{union(nil, n.AllowedDomains), union(nil, n.DeniedDomains)}
	}
	// A "./" entry becomes the absolute path in the work tree that the check saw, so the
	// document never depends on where the CLI resolves a relative path.
	out.Sandbox.Filesystem.AllowWrite = union(base.AllowWrite, workPaths(repo.Sandbox.Filesystem.AllowWrite, p.WorkDir))
	out.Sandbox.Filesystem.AllowRead = union(base.AllowRead, nil)
	out.Sandbox.Filesystem.DenyWrite = union(base.DenyWrite, workPaths(repo.Sandbox.Filesystem.DenyWrite, p.WorkDir))
	out.Sandbox.Filesystem.DenyRead = union(base.DenyRead, workPaths(repo.Sandbox.Filesystem.DenyRead, p.WorkDir))

	// Scalars come from the runner, whatever the repository said (F1).
	out.Sandbox.Enabled = true
	out.Sandbox.FailIfUnavailable = true
	out.Sandbox.AllowUnsandboxedCommands = false
	out.Sandbox.AutoAllowBashIfSandboxed = true
	out.DisableSkillShellExecution = true
	out.SyncClaudeAiSkills = false

	b, err := json.Marshal(out)
	if err != nil {
		return "", err // strings and booleans always marshal
	}
	if err := checkFloorResult(b, base, p); err != nil {
		return "", err
	}
	return string(b), nil
}

// checkFloorResult reads the merged settings back and refuses a result that lost a rule of
// the floor. It is the last line of defence against a defect in the merge.
func checkFloorResult(raw []byte, base runnerSettings, p floorPaths) error {
	var got settingsOut
	if err := json.Unmarshal(raw, &got); err != nil {
		return err
	}
	if !got.Sandbox.Enabled || !got.Sandbox.FailIfUnavailable || got.Sandbox.AllowUnsandboxedCommands ||
		!got.Sandbox.AutoAllowBashIfSandboxed || !got.DisableSkillShellExecution || got.SyncClaudeAiSkills {
		return violation("a scalar of the sandbox is not as the runner sets it (F1)")
	}
	for _, rule := range base.Deny {
		if !slices.Contains(got.Permissions.Deny, rule) {
			return violation("the deny rule %s is missing (F3)", shorten(rule, 80))
		}
	}
	for _, path := range base.DenyRead {
		if !slices.Contains(got.Sandbox.Filesystem.DenyRead, path) {
			return violation("the denyRead entry %s is missing (F5)", shorten(path, 80))
		}
	}
	for _, path := range base.DenyWrite {
		if !slices.Contains(got.Sandbox.Filesystem.DenyWrite, path) {
			return violation("the denyWrite entry %s is missing (F3)", shorten(path, 80))
		}
	}
	for _, path := range base.AllowWrite {
		if !slices.Contains(got.Sandbox.Filesystem.AllowWrite, path) {
			return violation("the allowWrite entry %s of the build cache is missing (F10)", shorten(path, 80))
		}
	}
	for _, path := range base.AllowRead {
		if !slices.Contains(got.Sandbox.Filesystem.AllowRead, path) {
			return violation("the allowRead entry %s of the build cache is missing (F10)", shorten(path, 80))
		}
	}
	for _, rule := range base.Allow {
		if !slices.Contains(got.Permissions.Allow, rule) {
			return violation("the Read rule %s of a reference repository is missing (F11)", shorten(rule, 80))
		}
	}
	for _, groups := range got.Hooks {
		for _, g := range groups {
			for _, h := range g.Hooks {
				if p.HooksDir == "" || !strings.HasPrefix(h.Command, strings.TrimSuffix(shellQuote(p.HooksDir+"/"), "'")) {
					return violation("a hook does not run from the hooks directory (F7)")
				}
			}
		}
	}
	return nil
}
