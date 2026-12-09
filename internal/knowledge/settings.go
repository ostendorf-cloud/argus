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
	"unicode"
	"unicode/utf8"

	"github.com/ostendorf-cloud/argus/internal/frontmatter"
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
	hookFilePattern  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	hookArgPattern   = regexp.MustCompile(`^[A-Za-z0-9._=:-]{1,64}$`)
	hostLabelPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)
	bashRulePattern  = regexp.MustCompile(`^Bash\((.*)\)$`)
	fetchRulePattern = regexp.MustCompile(`^WebFetch\(domain:(.+)\)$`)
)

// MaxHookArgs is the largest number of arguments of a hook command.
const MaxHookArgs = 8

// parseHookCommand splits "${ARGUS_HOOKS}/<file> [args]". The file is one path segment of
// letters, digits, . _ and -, starts with a letter or digit and so is never "." or "..".
// Each argument is 1 to 64 characters of letters, digits and . _ = : -, never holds "..",
// and at most MaxHookArgs follow. Arguments are separated by single spaces.
func parseHookCommand(cmd string) (file string, args []string, ok bool) {
	rest, found := strings.CutPrefix(cmd, HooksVariable+"/")
	if !found {
		return "", nil, false
	}
	parts := strings.Split(rest, " ")
	if !hookFilePattern.MatchString(parts[0]) || len(parts)-1 > MaxHookArgs {
		return "", nil, false
	}
	for _, a := range parts[1:] {
		if !hookArgPattern.MatchString(a) || strings.Contains(a, "..") {
			return "", nil, false
		}
	}
	return parts[0], parts[1:], true
}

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
	if !utf8.Valid(src) {
		return ToolSettings{}, errors.New("the file is not valid UTF-8")
	}
	// Go matches field names without regard to case and keeps the last of two equal keys.
	// The walk below insists on the exact spelling and on every key once.
	if err := checkExactKeys(src); err != nil {
		return ToolSettings{}, err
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

// keyNode describes the keys that an object may hold. children lists the fixed keys, any
// describes the value of every key of a map such as the hook events, elem describes the
// items of a list.
type keyNode struct {
	children map[string]*keyNode
	any      *keyNode
	elem     *keyNode
}

var leaf = &keyNode{}

var settingsKeys = &keyNode{children: map[string]*keyNode{
	"permissions": {children: map[string]*keyNode{"allow": {elem: leaf}, "deny": {elem: leaf}}},
	"sandbox": {children: map[string]*keyNode{
		"network":    {children: map[string]*keyNode{"allowedDomains": {elem: leaf}, "deniedDomains": {elem: leaf}}},
		"filesystem": {children: map[string]*keyNode{"allowWrite": {elem: leaf}, "denyWrite": {elem: leaf}, "denyRead": {elem: leaf}}},
	}},
	"hooks": {any: &keyNode{elem: &keyNode{children: map[string]*keyNode{
		"matcher": leaf,
		"hooks":   {elem: &keyNode{children: map[string]*keyNode{"type": leaf, "command": leaf}}},
	}}}},
}}

// checkExactKeys walks the JSON tokens and refuses a key with another case than the schema
// names and a key that appears twice in one object.
func checkExactKeys(src []byte) error {
	if !json.Valid(src) {
		// The decoder below reports a syntax error with its position.
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(src))
	if err := walkKeys(dec, settingsKeys, 0); err != nil {
		if _, ok := err.(*json.SyntaxError); ok || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			// The decoder below reports syntax errors with a position.
			return nil
		}
		return err
	}
	return nil
}

func walkKeys(dec *json.Decoder, n *keyNode, depth int) error {
	if depth > 8 {
		return errors.New("the JSON is nested too deeply")
	}
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	d, ok := tok.(json.Delim)
	if !ok {
		return nil
	}
	switch d {
	case '{':
		seen := map[string]bool{}
		for dec.More() {
			kt, err := dec.Token()
			if err != nil {
				return err
			}
			key, _ := kt.(string)
			if seen[key] {
				return fmt.Errorf("the key %s appears twice", shortName(key))
			}
			seen[key] = true
			child := n.children[key]
			if child == nil {
				child = n.any
			}
			if child == nil {
				for k := range n.children {
					if strings.EqualFold(k, key) {
						return fmt.Errorf("the key %s must be written exactly as %s", shortName(key), k)
					}
				}
				return fmt.Errorf("the key %s is not accepted in the tool settings", shortName(key))
			}
			if err := walkKeys(dec, child, depth+1); err != nil {
				return err
			}
		}
		_, err := dec.Token()
		return err
	case '[':
		elem := n.elem
		if elem == nil {
			elem = leaf
		}
		for dec.More() {
			if err := walkKeys(dec, elem, depth+1); err != nil {
				return err
			}
		}
		_, err := dec.Token()
		return err
	}
	return nil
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
	if s.Permissions.Allow, err = cleanList("permissions.allow", s.Permissions.Allow, nil, checkAllowRule); err != nil {
		return err
	}
	if s.Permissions.Deny, err = cleanList("permissions.deny", s.Permissions.Deny, nil, checkAnyRule); err != nil {
		return err
	}
	n := &s.Sandbox.Network
	if n.AllowedDomains, err = cleanList("sandbox.network.allowedDomains", n.AllowedDomains, normHost, checkAllowedDomain); err != nil {
		return err
	}
	if n.DeniedDomains, err = cleanList("sandbox.network.deniedDomains", n.DeniedDomains, normHost, checkDeniedDomain); err != nil {
		return err
	}
	f := &s.Sandbox.Filesystem
	if f.AllowWrite, err = cleanList("sandbox.filesystem.allowWrite", f.AllowWrite, normFSPath, checkFSPath); err != nil {
		return err
	}
	if f.DenyWrite, err = cleanList("sandbox.filesystem.denyWrite", f.DenyWrite, normFSPath, checkFSPath); err != nil {
		return err
	}
	if f.DenyRead, err = cleanList("sandbox.filesystem.denyRead", f.DenyRead, normFSPath, checkFSPath); err != nil {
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
				if _, _, ok := parseHookCommand(h.Command); !ok {
					return fmt.Errorf("hooks.%s: a command must be %s/<file> with at most %d arguments of letters, digits and . _ = : -, separated by single spaces", ev, HooksVariable, MaxHookArgs)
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
				if f, _, ok := parseHookCommand(h.Command); ok {
					set[f] = true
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

// cleanList trims every entry, applies norm when it is not nil, checks it and returns the
// entries de-duplicated and sorted.
func cleanList(field string, in []string, norm func(string) string, check func(string) error) ([]string, error) {
	if len(in) > MaxListLen {
		return nil, fmt.Errorf("%s: more than %d entries", field, MaxListLen)
	}
	set := map[string]bool{}
	for _, e := range in {
		e = strings.TrimSpace(e)
		if norm != nil {
			e = norm(e)
		}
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
		// U+FFFD is what the JSON decoder writes for a broken escape or byte.
		if r < 0x20 || r == 0x7f || unicode.IsControl(r) || r == utf8.RuneError || frontmatter.HiddenRune(r) || frontmatter.BlankRune(r) {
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
	// The library cannot keep a command out of a Bash rule by its text: spellings such as
	// "git  push", "git -C x push", "env git push" or "sh -c ..." all reach git. A push is
	// prevented elsewhere. The session holds no credential, and the runner always adds its
	// own deny rules, which win over any allow rule. What this check does is narrower:
	// the body must be one plain line and must name something, and a rule that is only
	// wildcards is refused as too broad. Every added allow entry is also a loosening item,
	// so the owner confirms it apart.
	switch {
	case e == "WebSearch":
		return nil
	case bashRulePattern.MatchString(e):
		body := bashRulePattern.FindStringSubmatch(e)[1]
		if strings.Trim(body, " :*?[]") == "" {
			return errors.New("a Bash rule must name a command, a rule of only wildcards is too broad")
		}
		return nil
	}
	if m := fetchRulePattern.FindStringSubmatch(e); m != nil {
		if strings.HasPrefix(m[1], "*") {
			return errors.New("WebFetch takes a host name without wildcard")
		}
		return checkAllowedDomain(m[1])
	}
	return errors.New("an allow rule must be Bash(<command>), WebFetch(domain:<host>) or WebSearch")
}

// sharedSuffixes are well-known domains below which anybody can register a name. A
// wildcard whose base is one of them, or lies below one of them, would name every tenant
// of a hosting service. The standard library has no public suffix list, so this is a guard
// and not a complete list. Every added domain is confirmed by the owner anyway.
var sharedSuffixes = []string{
	"github.io", "githubusercontent.com", "amazonaws.com", "cloudfront.net",
	"azurewebsites.net", "azurestaticapps.net", "web.app", "firebaseapp.com", "pages.dev",
	"workers.dev", "r2.dev", "vercel.app", "netlify.app", "herokuapp.com", "blogspot.com",
	"appspot.com", "fly.dev", "onrender.com", "repl.co", "glitch.me", "trycloudflare.com",
	"ngrok.io", "ngrok-free.app", "nip.io", "sslip.io",
}

// embeddedAddressSuffixes name hosts that resolve to the address written in the name, so an
// exact host below them is an IP address in disguise.
var embeddedAddressSuffixes = []string{"nip.io", "sslip.io"}

// localSuffixes are the last labels of names that are local or reserved.
var localSuffixes = map[string]bool{
	"localhost": true, "local": true, "internal": true, "lan": true, "test": true, "example": true,
	"invalid": true, "localdomain": true, "corp": true, "intranet": true,
}

var (
	countrySuffixPattern = regexp.MustCompile(`^(co|com|org|net|ac|gov|edu|ne|or|go)\.[a-z]{2}$`)
	numericLabelPattern  = regexp.MustCompile(`^(0x[0-9a-f]*|[0-9]+)$`)
)

func underSuffix(h, suffix string) bool { return h == suffix || strings.HasSuffix(h, "."+suffix) }

// checkHost checks an exact host name. It must be lower case, have at least two labels, end
// in a name with a letter, and be no IP address in any spelling (dotted decimal, octal,
// hex, integer, IPv6 or bracketed), no port, no path and no trailing dot. localhost and
// the names ending in .localhost, .local and .internal are refused.
func checkHost(h string) error {
	if h == "" || len(h) > MaxHostLen {
		return errors.New("the host name is empty or too long")
	}
	for i := 0; i < len(h); i++ {
		if h[i] >= utf8.RuneSelf {
			return errors.New("a host name must be ASCII, write an international name as an xn-- label")
		}
	}
	labels := strings.Split(h, ".")
	for _, label := range labels {
		if len(label) > 63 || !hostLabelPattern.MatchString(label) {
			return errors.New("a host name must be lower case letters, digits, - and dots, with no port, path, trailing dot or IP address")
		}
	}
	if len(labels) < 2 {
		return errors.New("a host name needs at least two labels")
	}
	last := labels[len(labels)-1]
	if numericLabelPattern.MatchString(last) || strings.Trim(last, "0123456789-") == "" {
		return errors.New("an IP address is not allowed, name the host")
	}
	if localSuffixes[last] || underSuffix(h, "home.arpa") {
		return errors.New("local, reserved and internal host names are not allowed")
	}
	return nil
}

// normHost lower-cases an entry that is plain ASCII. A name with another character stays as
// written, so the check refuses it instead of the folding changing it (U+212A KELVIN SIGN
// would become "k").
func normHost(e string) string {
	for i := 0; i < len(e); i++ {
		if e[i] >= utf8.RuneSelf {
			return e
		}
	}
	return strings.ToLower(e)
}

// checkDeniedDomain checks an entry of deniedDomains. It is a host or a wildcard with at
// least three labels. A broad suffix may be denied, so the shared suffix guard does not apply.
func checkDeniedDomain(e string) error {
	_, err := checkDomain(e)
	return err
}

// checkAllowedDomain checks an entry of allowedDomains or the host of WebFetch. On top of
// checkDomain, a wildcard must not name every tenant of a shared suffix, an exact host must
// not be a shared suffix itself, and no exact host may lie below nip.io or sslip.io, which
// resolve to the address in the name.
func checkAllowedDomain(e string) error {
	base, err := checkDomain(e)
	if err != nil {
		return err
	}
	wildcard := strings.HasPrefix(e, "*.")
	for _, s := range sharedSuffixes {
		if wildcard && underSuffix(base, s) || !wildcard && base == s {
			return errors.New("a domain that is, or sits below, a shared or public suffix names too many sites")
		}
	}
	if countrySuffixPattern.MatchString(base) {
		return errors.New("a domain that is a shared or public suffix names too many sites")
	}
	for _, s := range embeddedAddressSuffixes {
		if strings.HasSuffix(base, "."+s) {
			return errors.New("a host below nip.io or sslip.io is an IP address in disguise")
		}
	}
	return nil
}

// checkDomain checks the shape of an entry, already lower case. A wildcard is "*." plus a
// domain, needs at least three labels in total. It returns the host without the wildcard.
func checkDomain(e string) (base string, err error) {
	if e == "*" {
		return "", errors.New("a bare * is not allowed")
	}
	rest, ok := strings.CutPrefix(e, "*.")
	if !ok {
		return e, checkHost(e)
	}
	if strings.Count(rest, ".") < 1 {
		return "", errors.New("a wildcard needs a domain with at least two labels, for example *.example.com")
	}
	return rest, checkHost(rest)
}

// checkFSPath checks a file system entry of the sandbox. It is a syntax check. The list of
// protected paths, such as ~/.ssh or /etc, belongs to the runner floor (F4), which checks
// every entry again on the device. Until then the loosening list is the guard.
func checkFSPath(e string) error {
	_, err := cleanFSPath(e)
	return err
}

// normFSPath returns the cleaned form of an entry, or the entry unchanged when it is
// invalid, so that the check reports it.
func normFSPath(e string) string {
	if c, err := cleanFSPath(e); err == nil {
		return c
	}
	return e
}

// cleanFSPath cleans an entry and checks the cleaned form: repeated slashes collapse, "."
// segments and a trailing slash go, and a ".." segment is an error. The root and the home
// directory are refused in every spelling ("/", "//", "/.", "~/", "~//", "~/./"). The
// cleaned form is what the settings store and what the runner sees.
func cleanFSPath(e string) (string, error) {
	if len(e) > MaxPathLen || !plainText(e) {
		return "", fmt.Errorf("a path must be at most %d characters without control characters", MaxPathLen)
	}
	if strings.ContainsAny(e, "$*?`\\") {
		return "", errors.New("a path must not hold $, *, ?, a backtick or a backslash")
	}
	var prefix string
	switch {
	case e == "~":
		return "", errors.New("the whole file system or the whole home directory is not allowed")
	case strings.HasPrefix(e, "/"):
		prefix = "/"
	case strings.HasPrefix(e, "~/"):
		prefix = "~/"
	case strings.HasPrefix(e, "./"):
		prefix = "./"
	default:
		return "", errors.New("a path must start with ./, ~/ or /")
	}
	var segs []string
	for _, seg := range strings.Split(e[strings.IndexByte(prefix, '/'):], "/") {
		switch seg {
		case "", ".":
		case "..":
			return "", errors.New("a path must not hold a parent directory segment")
		default:
			segs = append(segs, seg)
		}
	}
	if len(segs) == 0 {
		if prefix == "./" {
			return "./", nil
		}
		return "", errors.New("the whole file system or the whole home directory is not allowed")
	}
	return prefix + strings.Join(segs, "/"), nil
}

// LooseItem is one change that makes the sandbox or the permissions weaker.
type LooseItem struct {
	// Kind is one of the Loose* constants.
	Kind string `json:"kind"`
	// Value is the entry. For a hook it is "<event> <matcher> <command> sha256:<digest of
	// the script>". For a hook file it is "<name> sha256:<digest>", and for a changed file
	// "<name> sha256:<old> -> sha256:<new>". The digests make the token depend on the bytes.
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

	// The items of hooks carry the SHA-256 of the script they run. Two different scripts
	// under one name give two different lists and so two different tokens.
	was, now := hookEntries(active, activeHooks), hookEntries(next, nextHooks)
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
			out = append(out, LooseItem{LooseHookFileAdded, n + " sha256:" + digest(b)})
		case !inB:
			out = append(out, LooseItem{LooseHookFileRemoved, n + " sha256:" + digest(a)})
		case a != b:
			out = append(out, LooseItem{LooseHookFileChanged, n + " sha256:" + digest(a) + " -> sha256:" + digest(b)})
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
func hookEntries(s ToolSettings, files map[string]string) []string {
	set := map[string]bool{}
	for ev, groups := range s.Hooks {
		for _, g := range groups {
			for _, h := range g.Hooks {
				sum := "missing"
				if f, _, ok := parseHookCommand(h.Command); ok {
					if body, found := files[f]; found {
						sum = digest(body)
					}
				}
				set[ev+" "+g.Matcher+" "+h.Command+" sha256:"+sum] = true
			}
		}
	}
	return sortedKeys(set)
}

func digest(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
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
