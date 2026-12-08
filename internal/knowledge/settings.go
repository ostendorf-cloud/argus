package knowledge

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

// Paths of the tool settings inside the configuration repository.
const (
	SettingsFile = "tools/claude/settings.json"
	HooksDir     = "tools/claude/hooks"
	// HooksVariable is the prefix of a hook command. The runner replaces it with the path of
	// the directory that holds the hook files.
	HooksVariable = "${ARGUS_HOOKS}"
)

// Caps on the settings.
const (
	MaxRuleLen    = 500
	MaxListLen    = 200
	MaxPathLen    = 300
	MaxMatcherLen = 200
	MaxHostLen    = 253
)

// HookEvents are the events a hook may be bound to.
var HookEvents = []string{"PreToolUse", "PostToolUse", "Stop", "SessionStart"}

var (
	hookCommandPattern = regexp.MustCompile(`^\$\{ARGUS_HOOKS\}/([A-Za-z0-9._-]+)( [A-Za-z0-9 ._=/-]*)?$`)
	hostLabelPattern   = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)
	bashRulePattern    = regexp.MustCompile(`^Bash\((.+)\)$`)
	fetchRulePattern   = regexp.MustCompile(`^WebFetch\(domain:(.+)\)$`)
)

// ToolSettings is tools/claude/settings.json as Argus accepts it. The file is decoded with
// unknown keys refused, so only the fields below can ever reach a session. ParseToolSettings
// returns lists trimmed, de-duplicated and sorted.
type ToolSettings struct {
	Permissions Permissions            `json:"permissions"`
	Sandbox     Sandbox                `json:"sandbox"`
	Hooks       map[string][]HookGroup `json:"hooks"`
}

// Permissions are the permission rules.
type Permissions struct {
	Allow []string `json:"allow"`
	Deny  []string `json:"deny"`
}

// Sandbox holds the network and file system entries of the sandbox.
type Sandbox struct {
	Network    SandboxNetwork    `json:"network"`
	Filesystem SandboxFilesystem `json:"filesystem"`
}

// SandboxNetwork lists hosts. An entry is a host name or "*." and a domain with at least two labels.
type SandboxNetwork struct {
	AllowedDomains []string `json:"allowedDomains"`
	DeniedDomains  []string `json:"deniedDomains"`
}

// SandboxFilesystem lists paths. An entry starts with "./", "~/" or "/".
type SandboxFilesystem struct {
	AllowWrite []string `json:"allowWrite"`
	DenyWrite  []string `json:"denyWrite"`
	DenyRead   []string `json:"denyRead"`
}

// HookGroup binds commands to the tools that Matcher selects.
type HookGroup struct {
	Matcher string        `json:"matcher"`
	Hooks   []HookCommand `json:"hooks"`
}

// HookCommand is one command hook. Type must be "command". Command is
// "${ARGUS_HOOKS}/<file>" and optional arguments.
type HookCommand struct {
	Type    string `json:"type"`
	Command string `json:"command"`
}

// ParseToolSettings decodes and checks tools/claude/settings.json. Unknown keys, a second
// JSON value after the first and every rule violation are errors. It does not look at the
// hook files. Use CheckHookFiles for that.
func ParseToolSettings(src []byte) (ToolSettings, error) {
	if len(src) > MaxSettingsFile {
		return ToolSettings{}, fmt.Errorf("the file is larger than %d KiB", MaxSettingsFile>>10)
	}
	var s ToolSettings
	dec := json.NewDecoder(bytes.NewReader(src))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return ToolSettings{}, jsonError(src, err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return ToolSettings{}, errors.New("the file holds more than one JSON value")
	}
	if err := s.normalise(); err != nil {
		return ToolSettings{}, err
	}
	return s, nil
}

// jsonError turns a decoder error into a message without file content. The standard
// messages name a field or a type, never a value, but the position is added for the reader.
func jsonError(src []byte, err error) error {
	var syn *json.SyntaxError
	var typ *json.UnmarshalTypeError
	switch {
	case errors.As(err, &syn):
		return fmt.Errorf("line %d: the JSON is not valid", 1+bytes.Count(src[:min(int(syn.Offset), len(src))], []byte("\n")))
	case errors.As(err, &typ):
		return fmt.Errorf("line %d: the value of %s must be %s", 1+bytes.Count(src[:min(int(typ.Offset), len(src))], []byte("\n")), safeField(typ.Field), jsonKind(typ.Type.String()))
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return errors.New("the JSON ends too early")
	}
	// DisallowUnknownFields: `json: unknown field "name"`.
	if msg := err.Error(); strings.HasPrefix(msg, "json: unknown field ") {
		name := strings.Trim(strings.TrimPrefix(msg, "json: unknown field "), `"`)
		return fmt.Errorf("the key %s is not accepted in the tool settings", shortName(name))
	}
	return errors.New("the JSON could not be read")
}

func safeField(f string) string {
	for _, part := range strings.Split(f, ".") {
		if shortName(part) == "(unreadable name)" {
			return "a field"
		}
	}
	if f == "" {
		return "the file"
	}
	return f
}

func jsonKind(goType string) string {
	switch {
	case strings.HasPrefix(goType, "[]"):
		return "a list"
	case strings.HasPrefix(goType, "map"), strings.HasPrefix(goType, "knowledge."):
		return "an object"
	case goType == "string":
		return "text"
	}
	return "another type"
}

func (s *ToolSettings) normalise() error {
	var err error
	if s.Permissions.Allow, err = cleanList("permissions.allow", s.Permissions.Allow, checkAllowRule); err != nil {
		return err
	}
	if s.Permissions.Deny, err = cleanList("permissions.deny", s.Permissions.Deny, checkAnyRule); err != nil {
		return err
	}
	n := &s.Sandbox.Network
	if n.AllowedDomains, err = cleanList("sandbox.network.allowedDomains", n.AllowedDomains, checkDomain); err != nil {
		return err
	}
	if n.DeniedDomains, err = cleanList("sandbox.network.deniedDomains", n.DeniedDomains, checkDomain); err != nil {
		return err
	}
	f := &s.Sandbox.Filesystem
	if f.AllowWrite, err = cleanList("sandbox.filesystem.allowWrite", f.AllowWrite, checkFSPath); err != nil {
		return err
	}
	if f.DenyWrite, err = cleanList("sandbox.filesystem.denyWrite", f.DenyWrite, checkFSPath); err != nil {
		return err
	}
	if f.DenyRead, err = cleanList("sandbox.filesystem.denyRead", f.DenyRead, checkFSPath); err != nil {
		return err
	}
	return s.normaliseHooks()
}

func (s *ToolSettings) normaliseHooks() error {
	if len(s.Hooks) == 0 {
		s.Hooks = nil
		return nil
	}
	for ev, groups := range s.Hooks {
		known := false
		for _, e := range HookEvents {
			known = known || e == ev
		}
		if !known {
			return fmt.Errorf("hooks: the event %s is not supported, use PreToolUse, PostToolUse, Stop or SessionStart", shortName(ev))
		}
		if len(groups) > MaxListLen {
			return fmt.Errorf("hooks.%s: more than %d entries", ev, MaxListLen)
		}
		for i := range groups {
			g := &groups[i]
			g.Matcher = strings.TrimSpace(g.Matcher)
			if utf8.RuneCountInString(g.Matcher) > MaxMatcherLen || !plainText(g.Matcher) {
				return fmt.Errorf("hooks.%s: a matcher is too long or holds control characters", ev)
			}
			if len(g.Hooks) == 0 || len(g.Hooks) > MaxListLen {
				return fmt.Errorf("hooks.%s: each entry needs between 1 and %d commands", ev, MaxListLen)
			}
			for _, h := range g.Hooks {
				if h.Type != "command" {
					return fmt.Errorf("hooks.%s: the type of a hook must be command", ev)
				}
				if !hookCommandPattern.MatchString(h.Command) {
					return fmt.Errorf("hooks.%s: a command must be %s/<file> with optional arguments of letters, digits and . _ = / - and space", ev, HooksVariable)
				}
			}
		}
		// A stable order: the same set of groups always gives the same bytes.
		sort.SliceStable(groups, func(a, b int) bool { return groupKey(groups[a]) < groupKey(groups[b]) })
		s.Hooks[ev] = groups
	}
	return nil
}

func groupKey(g HookGroup) string {
	parts := []string{g.Matcher}
	for _, h := range g.Hooks {
		parts = append(parts, h.Command)
	}
	return strings.Join(parts, "\x00")
}

// HookFiles returns the names of the hook files that the settings name, sorted.
func (s ToolSettings) HookFiles() []string {
	set := map[string]bool{}
	for _, groups := range s.Hooks {
		for _, g := range groups {
			for _, h := range g.Hooks {
				if m := hookCommandPattern.FindStringSubmatch(h.Command); m != nil {
					set[m[1]] = true
				}
			}
		}
	}
	return sortedKeys(set)
}

// CheckHookFiles reports every hook command whose file is missing from hooks. hooks maps a
// file name inside tools/claude/hooks to its content.
func CheckHookFiles(s ToolSettings, hooks map[string][]byte) error {
	for _, name := range s.HookFiles() {
		if _, ok := hooks[name]; !ok {
			return fmt.Errorf("a hook command names the file %s, which is not in %s", shortName(name), HooksDir)
		}
	}
	return nil
}

// MarshalCanonical returns the settings as JSON with a fixed key order and no empty groups.
// Equal settings give equal bytes.
func (s ToolSettings) MarshalCanonical() []byte {
	type network struct {
		AllowedDomains []string `json:"allowedDomains,omitempty"`
		DeniedDomains  []string `json:"deniedDomains,omitempty"`
	}
	type filesystem struct {
		AllowWrite []string `json:"allowWrite,omitempty"`
		DenyWrite  []string `json:"denyWrite,omitempty"`
		DenyRead   []string `json:"denyRead,omitempty"`
	}
	type perms struct {
		Allow []string `json:"allow,omitempty"`
		Deny  []string `json:"deny,omitempty"`
	}
	type sandbox struct {
		Network    *network    `json:"network,omitempty"`
		Filesystem *filesystem `json:"filesystem,omitempty"`
	}
	var out struct {
		Permissions *perms                 `json:"permissions,omitempty"`
		Sandbox     *sandbox               `json:"sandbox,omitempty"`
		Hooks       map[string][]HookGroup `json:"hooks,omitempty"`
	}
	if p := (perms{s.Permissions.Allow, s.Permissions.Deny}); len(p.Allow)+len(p.Deny) > 0 {
		out.Permissions = &p
	}
	var sb sandbox
	if n := (network{s.Sandbox.Network.AllowedDomains, s.Sandbox.Network.DeniedDomains}); len(n.AllowedDomains)+len(n.DeniedDomains) > 0 {
		sb.Network = &n
	}
	if f := (filesystem{s.Sandbox.Filesystem.AllowWrite, s.Sandbox.Filesystem.DenyWrite, s.Sandbox.Filesystem.DenyRead}); len(f.AllowWrite)+len(f.DenyWrite)+len(f.DenyRead) > 0 {
		sb.Filesystem = &f
	}
	if sb.Network != nil || sb.Filesystem != nil {
		out.Sandbox = &sb
	}
	out.Hooks = s.Hooks
	b, err := json.Marshal(out)
	if err != nil {
		// Strings and slices of strings always marshal.
		panic("knowledge: marshal settings: " + err.Error())
	}
	return b
}

func cleanList(field string, in []string, check func(string) error) ([]string, error) {
	if len(in) > MaxListLen {
		return nil, fmt.Errorf("%s: more than %d entries", field, MaxListLen)
	}
	set := map[string]bool{}
	for _, e := range in {
		e = strings.TrimSpace(e)
		if err := check(e); err != nil {
			return nil, fmt.Errorf("%s: %w", field, err)
		}
		set[e] = true
	}
	return sortedKeys(set), nil
}

func sortedKeys(set map[string]bool) []string {
	if len(set) == 0 {
		return nil
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func plainText(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

func checkAnyRule(e string) error {
	if e == "" || utf8.RuneCountInString(e) > MaxRuleLen || !plainText(e) {
		return fmt.Errorf("a rule must be 1 to %d characters without control characters", MaxRuleLen)
	}
	return nil
}

func checkAllowRule(e string) error {
	if err := checkAnyRule(e); err != nil {
		return err
	}
	if strings.HasPrefix(e, "Bash(git push") {
		return errors.New("a rule for git push is not allowed, Argus pushes the branch itself")
	}
	switch {
	case e == "WebSearch":
		return nil
	case bashRulePattern.MatchString(e):
		return nil
	}
	if m := fetchRulePattern.FindStringSubmatch(e); m != nil {
		if strings.HasPrefix(m[1], "*") {
			return errors.New("WebFetch takes a host name without wildcard")
		}
		return checkHost(m[1])
	}
	return errors.New("an allow rule must be Bash(<command>), WebFetch(domain:<host>) or WebSearch")
}

// checkHost checks a host name without wildcard.
func checkHost(h string) error {
	if h == "" || len(h) > MaxHostLen {
		return errors.New("the host name is empty or too long")
	}
	for _, label := range strings.Split(h, ".") {
		if len(label) > 63 || !hostLabelPattern.MatchString(label) {
			return errors.New("a host name must be lower case letters, digits, - and dots")
		}
	}
	return nil
}

func checkDomain(e string) error {
	if e == "*" {
		return errors.New("a bare * is not allowed")
	}
	if rest, ok := strings.CutPrefix(e, "*."); ok {
		if strings.Count(rest, ".") < 1 {
			return errors.New("a wildcard needs a domain with at least two labels, for example *.example.com")
		}
		return checkHost(rest)
	}
	return checkHost(e)
}

func checkFSPath(e string) error {
	if len(e) > MaxPathLen || !plainText(e) {
		return fmt.Errorf("a path must be at most %d characters without control characters", MaxPathLen)
	}
	if !strings.HasPrefix(e, "./") && !strings.HasPrefix(e, "~/") && !strings.HasPrefix(e, "/") {
		return errors.New("a path must start with ./, ~/ or /")
	}
	for _, seg := range strings.Split(e, "/") {
		if seg == ".." {
			return errors.New("a path must not hold a parent directory segment")
		}
	}
	return nil
}

// LooseItem is one change that makes the sandbox or the permissions weaker.
type LooseItem struct {
	// Kind is one of the Loose* constants.
	Kind string `json:"kind"`
	// Value is the entry, or for a hook "<event> <matcher> <command>", or for a hook file its name.
	Value string `json:"value"`
}

// Kinds of a loosening, one per rule.
const (
	LooseNetworkAllowAdded  = "network-allow-added"
	LooseNetworkDenyRemoved = "network-deny-removed"
	LoosePermAllowAdded     = "permission-allow-added"
	LoosePermDenyRemoved    = "permission-deny-removed"
	LooseWriteAllowAdded    = "write-allow-added"
	LooseWriteDenyRemoved   = "write-deny-removed"
	LooseReadDenyRemoved    = "read-deny-removed"
	LooseHookAdded          = "hook-added"
	LooseHookRemoved        = "hook-removed"
	LooseHookFileAdded      = "hook-file-added"
	LooseHookFileRemoved    = "hook-file-removed"
	LooseHookFileChanged    = "hook-file-changed"
)

// Loosening lists what makes next weaker than active. active is the settings of the state
// that runs now, or the zero value on a first activation. activeHooks and nextHooks map a
// file name in tools/claude/hooks to its content. A rollback calls Loosening with the
// current state as active and the previous state as next.
//
// An item is loosening when it is
//  1. an entry in sandbox.network.allowedDomains that active lacks, or an entry removed from deniedDomains;
//  2. an entry in permissions.allow that active lacks, or an entry removed from permissions.deny;
//  3. an entry in sandbox.filesystem.allowWrite that active lacks, or an entry removed from denyWrite or denyRead;
//  4. any added or removed hook entry, and any added, removed or changed byte of a hook file.
//
// Entries are compared as strings after the normalisation of ParseToolSettings. The
// result is sorted by kind and value.
func Loosening(active, next ToolSettings, activeHooks, nextHooks map[string]string) []LooseItem {
	var out []LooseItem
	added := func(kind string, was, now []string) {
		for _, v := range diff(now, was) {
			out = append(out, LooseItem{Kind: kind, Value: v})
		}
	}
	removed := func(kind string, was, now []string) {
		for _, v := range diff(was, now) {
			out = append(out, LooseItem{Kind: kind, Value: v})
		}
	}
	added(LooseNetworkAllowAdded, active.Sandbox.Network.AllowedDomains, next.Sandbox.Network.AllowedDomains)
	removed(LooseNetworkDenyRemoved, active.Sandbox.Network.DeniedDomains, next.Sandbox.Network.DeniedDomains)
	added(LoosePermAllowAdded, active.Permissions.Allow, next.Permissions.Allow)
	removed(LoosePermDenyRemoved, active.Permissions.Deny, next.Permissions.Deny)
	added(LooseWriteAllowAdded, active.Sandbox.Filesystem.AllowWrite, next.Sandbox.Filesystem.AllowWrite)
	removed(LooseWriteDenyRemoved, active.Sandbox.Filesystem.DenyWrite, next.Sandbox.Filesystem.DenyWrite)
	removed(LooseReadDenyRemoved, active.Sandbox.Filesystem.DenyRead, next.Sandbox.Filesystem.DenyRead)

	was, now := hookEntries(active), hookEntries(next)
	added(LooseHookAdded, was, now)
	removed(LooseHookRemoved, was, now)

	names := map[string]bool{}
	for n := range activeHooks {
		names[n] = true
	}
	for n := range nextHooks {
		names[n] = true
	}
	for _, n := range sortedKeys(names) {
		a, inA := activeHooks[n]
		b, inB := nextHooks[n]
		switch {
		case !inA:
			out = append(out, LooseItem{LooseHookFileAdded, n})
		case !inB:
			out = append(out, LooseItem{LooseHookFileRemoved, n})
		case a != b:
			out = append(out, LooseItem{LooseHookFileChanged, n})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return out[i].Value < out[j].Value
	})
	return out
}

// hookEntries flattens the hooks to one string per command.
func hookEntries(s ToolSettings) []string {
	set := map[string]bool{}
	for ev, groups := range s.Hooks {
		for _, g := range groups {
			for _, h := range g.Hooks {
				set[ev+" "+g.Matcher+" "+h.Command] = true
			}
		}
	}
	return sortedKeys(set)
}

// diff returns the entries of a that b lacks, de-duplicated and sorted.
func diff(a, b []string) []string {
	have := make(map[string]bool, len(b))
	for _, v := range b {
		have[strings.TrimSpace(v)] = true
	}
	set := map[string]bool{}
	for _, v := range a {
		v = strings.TrimSpace(v)
		if !have[v] {
			set[v] = true
		}
	}
	return sortedKeys(set)
}

// LooseningToken binds a confirmation to the exact list that the owner saw. It is the
// lower case hexadecimal SHA-256 of the JSON of the sorted list, and empty for an empty list.
func LooseningToken(items []LooseItem) string {
	if len(items) == 0 {
		return ""
	}
	sorted := append([]LooseItem(nil), items...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].Kind != sorted[j].Kind {
			return sorted[i].Kind < sorted[j].Kind
		}
		return sorted[i].Value < sorted[j].Value
	})
	b, err := json.Marshal(sorted)
	if err != nil {
		panic("knowledge: marshal loosening: " + err.Error())
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
