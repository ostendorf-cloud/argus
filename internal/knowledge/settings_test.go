package knowledge

import (
	"reflect"
	"strings"
	"testing"
)

func mustSettings(t *testing.T, src string) ToolSettings {
	t.Helper()
	s, err := ParseToolSettings([]byte(src))
	if err != nil {
		t.Fatalf("%s: %v", src, err)
	}
	return s
}

func TestParseToolSettingsValid(t *testing.T) {
	src := `{
  "permissions": {
    "allow": ["WebSearch", "Bash(go test:*)", " Bash(go test:*) ", "WebFetch(domain:docs.example.com)"],
    "deny": ["Read(~/.ssh/**)", "Bash(rm -rf:*)"]
  },
  "sandbox": {
    "network": {"allowedDomains": ["proxy.golang.org", "*.example.com", "b.example.com"], "deniedDomains": ["evil.example.com"]},
    "filesystem": {"allowWrite": ["./out", "~/.cache/go-build", "/tmp/x"], "denyWrite": ["./.git"], "denyRead": ["~/.aws"]}
  },
  "hooks": {
    "PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "${ARGUS_HOOKS}/guard.sh --strict=1 a.b:c"}]}],
    "Stop": [{"matcher": "", "hooks": [{"type": "command", "command": "${ARGUS_HOOKS}/report.sh"}]}]
  }
}`
	s := mustSettings(t, src)
	if !reflect.DeepEqual(s.Permissions.Allow, []string{"Bash(go test:*)", "WebFetch(domain:docs.example.com)", "WebSearch"}) {
		t.Fatalf("allow = %q", s.Permissions.Allow)
	}
	if !reflect.DeepEqual(s.Sandbox.Network.AllowedDomains, []string{"*.example.com", "b.example.com", "proxy.golang.org"}) {
		t.Fatalf("domains = %q", s.Sandbox.Network.AllowedDomains)
	}
	if got := s.HookFiles(); !reflect.DeepEqual(got, []string{"guard.sh", "report.sh"}) {
		t.Fatalf("hook files = %q", got)
	}
	if err := CheckHookFiles(s, map[string][]byte{"guard.sh": nil, "report.sh": nil}); err != nil {
		t.Fatal(err)
	}
	if err := CheckHookFiles(s, map[string][]byte{"guard.sh": nil}); err == nil || !strings.Contains(err.Error(), "report.sh") {
		t.Fatalf("err = %v, want the missing file", err)
	}
}

func TestParseToolSettingsEmpty(t *testing.T) {
	for _, src := range []string{`{}`, ` {"permissions": {}, "sandbox": {"network": {}, "filesystem": {}}, "hooks": {}} `, `{"hooks": null}`} {
		s := mustSettings(t, src)
		if got := string(s.MarshalCanonical()); got != `{}` {
			t.Fatalf("%s gives %s", src, got)
		}
	}
}

func TestParseToolSettingsRejects(t *testing.T) {
	hook := func(cmd string) string {
		return `{"hooks": {"Stop": [{"matcher": "", "hooks": [{"type": "command", "command": "` + cmd + `"}]}]}}`
	}
	tests := []struct {
		name string
		src  string
		msg  string
	}{
		{name: "empty file", src: ``, msg: "ends too early"},
		{name: "not json", src: `{"a": }`, msg: "line 1: the JSON is not valid"},
		{name: "error line", src: "{\n\n\"a\": }", msg: "line 3"},
		{name: "second value", src: `{} {}`, msg: "more than one"},
		{name: "trailing text", src: `{} x`, msg: "more than one"},
		{name: "array at top", src: `[]`, msg: "must be an object"},
		{name: "unknown top key", src: `{"env": {"A": "b"}}`, msg: "key env is not accepted"},
		{name: "defaultMode", src: `{"permissions": {"defaultMode": "bypassPermissions"}}`, msg: "key defaultMode is not accepted"},
		{name: "additionalDirectories", src: `{"permissions": {"additionalDirectories": ["/"]}}`, msg: "additionalDirectories"},
		{name: "sandbox enabled", src: `{"sandbox": {"enabled": false}}`, msg: "key enabled is not accepted"},
		{name: "excludedCommands", src: `{"sandbox": {"excludedCommands": ["x"]}}`, msg: "excludedCommands"},
		{name: "unknown network key", src: `{"sandbox": {"network": {"allowLocalBinding": true}}}`, msg: "allowLocalBinding"},
		{name: "disableAllHooks", src: `{"disableAllHooks": true}`, msg: "disableAllHooks"},
		{name: "apiKeyHelper", src: `{"apiKeyHelper": "x"}`, msg: "apiKeyHelper"},
		{name: "wrong type", src: `{"permissions": {"allow": "x"}}`, msg: "permissions.allow must be a list"},
		{name: "wrong entry type", src: `{"permissions": {"allow": [1]}}`, msg: "must be text"},
		{name: "unknown field with odd name", src: `{"` + strings.Repeat("x", 50) + `": 1}`, msg: "unreadable"},

		{name: "allow other tool", src: `{"permissions": {"allow": ["Edit(/etc/**)"]}}`, msg: "allow rule must be"},
		{name: "allow bare Bash", src: `{"permissions": {"allow": ["Bash"]}}`, msg: "allow rule must be"},
		{name: "allow star", src: `{"permissions": {"allow": ["Bash(*)"]}}`, msg: "too broad"},
		{name: "allow colon star", src: `{"permissions": {"allow": ["Bash(:*)"]}}`, msg: "too broad"},
		{name: "allow padded star", src: `{"permissions": {"allow": ["Bash( * )"]}}`, msg: "too broad"},
		{name: "allow empty body", src: `{"permissions": {"allow": ["Bash()"]}}`, msg: "too broad"},
		{name: "allow spaces only", src: `{"permissions": {"allow": ["Bash(   )"]}}`, msg: "too broad"},
		{name: "allow multi line body", src: `{"permissions": {"allow": ["Bash(a\nb)"]}}`, msg: "control"},
		{name: "allow wildcard fetch", src: `{"permissions": {"allow": ["WebFetch(domain:*.example.com)"]}}`, msg: "host name"},
		{name: "fetch ip", src: `{"permissions": {"allow": ["WebFetch(domain:127.0.0.1)"]}}`, msg: "IP address"},
		{name: "fetch upper case", src: `{"permissions": {"allow": ["WebFetch(domain:Example.com)"]}}`, msg: "host name"},
		{name: "fetch single label", src: `{"permissions": {"allow": ["WebFetch(domain:intranet)"]}}`, msg: "two labels"},
		{name: "allow bad fetch host", src: `{"permissions": {"allow": ["WebFetch(domain:a b)"]}}`, msg: "host name"},
		{name: "allow empty", src: `{"permissions": {"allow": [""]}}`, msg: "1 to 500"},
		{name: "allow control char", src: `{"permissions": {"allow": ["Bash(a\nb)"]}}`, msg: "control"},
		{name: "deny too long", src: `{"permissions": {"deny": ["` + strings.Repeat("a", MaxRuleLen+1) + `"]}}`, msg: "1 to 500"},
		{name: "too many entries", src: `{"permissions": {"deny": [` + strings.TrimSuffix(strings.Repeat(`"x",`, MaxListLen+1), ",") + `]}}`, msg: "more than 200"},
		{name: "bare star domain", src: `{"sandbox": {"network": {"allowedDomains": ["*"]}}}`, msg: "bare *"},
		{name: "tld wildcard", src: `{"sandbox": {"network": {"allowedDomains": ["*.com"]}}}`, msg: "two labels"},
		{name: "denied bare star", src: `{"sandbox": {"network": {"deniedDomains": ["*"]}}}`, msg: "bare *"},
		{name: "wildcard in the middle", src: `{"sandbox": {"network": {"allowedDomains": ["a.*.com"]}}}`, msg: "host name"},
		{name: "domain with scheme", src: `{"sandbox": {"network": {"allowedDomains": ["https://a.com"]}}}`, msg: "host name"},
		{name: "domain with port", src: `{"sandbox": {"network": {"allowedDomains": ["a.com:443"]}}}`, msg: "host name"},
		{name: "domain empty label", src: `{"sandbox": {"network": {"allowedDomains": ["a..com"]}}}`, msg: "host name"},
		{name: "path without prefix", src: `{"sandbox": {"filesystem": {"allowWrite": ["out"]}}}`, msg: "must start with"},
		{name: "path with dotdot", src: `{"sandbox": {"filesystem": {"allowWrite": ["./a/../../b"]}}}`, msg: "parent directory"},
		{name: "home dotdot", src: `{"sandbox": {"filesystem": {"denyRead": ["~/../x"]}}}`, msg: "parent directory"},
		{name: "path control char", src: `{"sandbox": {"filesystem": {"denyWrite": ["/a\u0000b"]}}}`, msg: "control"},
		{name: "bare tilde", src: `{"sandbox": {"filesystem": {"allowWrite": ["~"]}}}`, msg: "whole"},
		{name: "tilde slash", src: `{"sandbox": {"filesystem": {"allowWrite": ["~/"]}}}`, msg: "whole"},
		{name: "root", src: `{"sandbox": {"filesystem": {"denyRead": ["/"]}}}`, msg: "whole"},
		{name: "other user home", src: `{"sandbox": {"filesystem": {"allowWrite": ["~root/x"]}}}`, msg: "must start with"},
		{name: "variable", src: `{"sandbox": {"filesystem": {"allowWrite": ["./$HOME/x"]}}}`, msg: "must not hold $"},
		{name: "braced variable", src: `{"sandbox": {"filesystem": {"allowWrite": ["/tmp/${X}"]}}}`, msg: "must not hold $"},
		{name: "star path", src: `{"sandbox": {"filesystem": {"allowWrite": ["./out/*"]}}}`, msg: "must not hold $"},
		{name: "question path", src: `{"sandbox": {"filesystem": {"allowWrite": ["./out?"]}}}`, msg: "must not hold $"},
		{name: "backtick path", src: `{"sandbox": {"filesystem": {"allowWrite": ["./a` + "`" + `b"]}}}`, msg: "must not hold $"},
		{name: "backslash path", src: `{"sandbox": {"filesystem": {"allowWrite": ["./a\\b"]}}}`, msg: "must not hold $"},

		// Exact key case, duplicate keys, broken UTF-8.
		{name: "upper case top key", src: `{"PERMISSIONS": {}}`, msg: "must be written exactly as permissions"},
		{name: "upper case nested key", src: `{"permissions": {"Allow": []}}`, msg: "must be written exactly as allow"},
		{name: "upper case hook key", src: `{"hooks": {"Stop": [{"Matcher": ""}]}}`, msg: "must be written exactly as matcher"},
		{name: "lower case hook event", src: `{"hooks": {"stop": [{"matcher": "", "hooks": [{"type": "command", "command": "${ARGUS_HOOKS}/a.sh"}]}]}}`, msg: "event stop is not supported"},
		{name: "duplicate key", src: `{"permissions": {"allow": ["WebSearch"], "allow": []}}`, msg: "appears twice"},
		{name: "duplicate top key", src: `{"permissions": {}, "permissions": {}}`, msg: "appears twice"},
		{name: "invalid utf8", src: "{\"permissions\": {\"deny\": [\"a\xffb\"]}}", msg: "not valid UTF-8"},
		{name: "lone surrogate escape", src: `{"permissions": {"deny": ["a\ud800b"]}}`, msg: "1 to 500"},
		{name: "replacement char", src: "{\"permissions\": {\"deny\": [\"a�b\"]}}", msg: "1 to 500"},
		{name: "bidi in rule", src: "{\"permissions\": {\"deny\": [\"" + hid(0x202e) + "\"]}}", msg: "1 to 500"},
		{name: "zero width in rule", src: "{\"permissions\": {\"deny\": [\"" + hid(0x200b) + "\"]}}", msg: "1 to 500"},

		// Network hosts.
		{name: "ipv4", src: `{"sandbox": {"network": {"allowedDomains": ["127.0.0.1"]}}}`, msg: "IP address"},
		{name: "metadata ip", src: `{"sandbox": {"network": {"allowedDomains": ["169.254.169.254"]}}}`, msg: "IP address"},
		{name: "hex ip", src: `{"sandbox": {"network": {"allowedDomains": ["0x7f.0.0.1"]}}}`, msg: "IP address"},
		{name: "hex ip all", src: `{"sandbox": {"network": {"allowedDomains": ["0x7f.0x0.0x0.0x1"]}}}`, msg: "IP address"},
		{name: "octal ip", src: `{"sandbox": {"network": {"allowedDomains": ["0177.0.0.01"]}}}`, msg: "IP address"},
		{name: "integer ip", src: `{"sandbox": {"network": {"allowedDomains": ["2130706433"]}}}`, msg: "two labels"},
		{name: "ipv6", src: `{"sandbox": {"network": {"allowedDomains": ["::1"]}}}`, msg: "host name"},
		{name: "bracketed ipv6", src: `{"sandbox": {"network": {"allowedDomains": ["[::1]"]}}}`, msg: "host name"},
		{name: "wildcard ip", src: `{"sandbox": {"network": {"allowedDomains": ["*.0.0.1"]}}}`, msg: "IP address"},
		{name: "localhost", src: `{"sandbox": {"network": {"allowedDomains": ["localhost"]}}}`, msg: "two labels"},
		{name: "dot localhost", src: `{"sandbox": {"network": {"allowedDomains": ["app.localhost"]}}}`, msg: "reserved and internal"},
		{name: "dot local", src: `{"sandbox": {"network": {"allowedDomains": ["printer.local"]}}}`, msg: "reserved and internal"},
		{name: "dot internal", src: `{"sandbox": {"network": {"allowedDomains": ["db.internal"]}}}`, msg: "reserved and internal"},
		{name: "wildcard internal", src: `{"sandbox": {"network": {"allowedDomains": ["*.corp.internal"]}}}`, msg: "reserved and internal"},
		{name: "trailing dot", src: `{"sandbox": {"network": {"allowedDomains": ["example.com."]}}}`, msg: "host name"},
		{name: "wildcard co.uk", src: `{"sandbox": {"network": {"allowedDomains": ["*.co.uk"]}}}`, msg: "shared or public suffix"},
		{name: "wildcard com.au", src: `{"sandbox": {"network": {"allowedDomains": ["*.com.au"]}}}`, msg: "shared or public suffix"},
		{name: "wildcard github.io", src: `{"sandbox": {"network": {"allowedDomains": ["*.github.io"]}}}`, msg: "shared or public suffix"},
		{name: "wildcard amazonaws", src: `{"sandbox": {"network": {"allowedDomains": ["*.amazonaws.com"]}}}`, msg: "shared or public suffix"},
		{name: "wildcard pages.dev", src: `{"sandbox": {"network": {"allowedDomains": ["*.pages.dev"]}}}`, msg: "shared or public suffix"},
		{name: "wildcard one label after star", src: `{"sandbox": {"network": {"deniedDomains": ["*.com"]}}}`, msg: "two labels"},
		{name: "upper case wildcard still shared", src: `{"sandbox": {"network": {"allowedDomains": ["*.GitHub.IO"]}}}`, msg: "shared or public suffix"},

		// Hook commands.
		{name: "hook dot file", src: hook("${ARGUS_HOOKS}/."), msg: "${ARGUS_HOOKS}"},
		{name: "hook dotdot file", src: hook("${ARGUS_HOOKS}/.."), msg: "${ARGUS_HOOKS}"},
		{name: "hook dash file", src: hook("${ARGUS_HOOKS}/-x.sh"), msg: "${ARGUS_HOOKS}"},
		{name: "hook hidden file", src: hook("${ARGUS_HOOKS}/.x.sh"), msg: "${ARGUS_HOOKS}"},
		{name: "hook long file", src: hook("${ARGUS_HOOKS}/" + strings.Repeat("a", 65)), msg: "${ARGUS_HOOKS}"},
		{name: "hook arg with slash", src: hook("${ARGUS_HOOKS}/h.sh ../../etc/passwd"), msg: "${ARGUS_HOOKS}"},
		{name: "hook arg with slash only", src: hook("${ARGUS_HOOKS}/h.sh a/b"), msg: "${ARGUS_HOOKS}"},
		{name: "hook arg dotdot", src: hook("${ARGUS_HOOKS}/h.sh a..b"), msg: "${ARGUS_HOOKS}"},
		{name: "hook nine args", src: hook("${ARGUS_HOOKS}/h.sh 1 2 3 4 5 6 7 8 9"), msg: "${ARGUS_HOOKS}"},
		{name: "hook long arg", src: hook("${ARGUS_HOOKS}/h.sh " + strings.Repeat("a", 65)), msg: "${ARGUS_HOOKS}"},
		{name: "hook double space", src: hook("${ARGUS_HOOKS}/h.sh  a"), msg: "${ARGUS_HOOKS}"},
		{name: "hook trailing space", src: hook("${ARGUS_HOOKS}/h.sh "), msg: "${ARGUS_HOOKS}"},

		{name: "unknown event", src: `{"hooks": {"UserPromptSubmit": []}}`, msg: "event UserPromptSubmit is not supported"},
		{name: "event with odd name", src: `{"hooks": {"` + strings.Repeat("x", 60) + `": []}}`, msg: "unreadable"},
		{name: "hook without command", src: `{"hooks": {"Stop": [{"matcher": "", "hooks": []}]}}`, msg: "between 1 and"},
		{name: "hook type prompt", src: `{"hooks": {"Stop": [{"hooks": [{"type": "prompt", "command": "${ARGUS_HOOKS}/a.sh"}]}]}}`, msg: "must be command"},
		{name: "hook timeout", src: `{"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "${ARGUS_HOOKS}/a.sh", "timeout": 5}]}]}}`, msg: "timeout"},
		{name: "hook absolute path", src: hook("/bin/sh -c x"), msg: "${ARGUS_HOOKS}"},
		{name: "hook other directory", src: hook("${ARGUS_HOOKS}/../x.sh"), msg: "${ARGUS_HOOKS}"},
		{name: "hook subdirectory", src: hook("${ARGUS_HOOKS}/sub/x.sh"), msg: "${ARGUS_HOOKS}"},
		{name: "hook shell chain", src: hook("${ARGUS_HOOKS}/a.sh; rm -rf /"), msg: "${ARGUS_HOOKS}"},
		{name: "hook substitution", src: hook("${ARGUS_HOOKS}/a.sh $(id)"), msg: "${ARGUS_HOOKS}"},
		{name: "hook pipe", src: hook("${ARGUS_HOOKS}/a.sh | sh"), msg: "${ARGUS_HOOKS}"},
		{name: "hook redirect", src: hook("${ARGUS_HOOKS}/a.sh > /etc/x"), msg: "${ARGUS_HOOKS}"},
		{name: "hook variable elsewhere", src: hook("${HOME}/a.sh"), msg: "${ARGUS_HOOKS}"},
		{name: "hook matcher too long", src: `{"hooks": {"Stop": [{"matcher": "` + strings.Repeat("a", MaxMatcherLen+1) + `", "hooks": [{"type": "command", "command": "${ARGUS_HOOKS}/a.sh"}]}]}}`, msg: "matcher"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseToolSettings([]byte(tc.src))
			if err == nil || !strings.Contains(err.Error(), tc.msg) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.msg)
			}
		})
	}
}

func TestParseToolSettingsLimit(t *testing.T) {
	src := `{"permissions": {"deny": ["` + strings.Repeat("a", MaxSettingsFile) + `"]}}`
	if _, err := ParseToolSettings([]byte(src)); err == nil || !strings.Contains(err.Error(), "larger than 64 KiB") {
		t.Fatalf("err = %v", err)
	}
}

func TestSettingsCanonicalIsStable(t *testing.T) {
	a := mustSettings(t, `{"sandbox": {"network": {"allowedDomains": ["b.com", "a.com", "a.com"]}}, "permissions": {"deny": ["z", "y"], "allow": ["WebSearch"]}}`)
	b := mustSettings(t, `{"permissions": {"allow": ["WebSearch"], "deny": ["y", "z"]}, "sandbox": {"network": {"allowedDomains": ["a.com", " b.com"]}}}`)
	if x, y := string(a.MarshalCanonical()), string(b.MarshalCanonical()); x != y {
		t.Fatalf("different bytes for equal settings:\n%s\n%s", x, y)
	}
	want := `{"permissions":{"allow":["WebSearch"],"deny":["y","z"]},"sandbox":{"network":{"allowedDomains":["a.com","b.com"]}}}`
	if got := string(a.MarshalCanonical()); got != want {
		t.Fatalf("got %s\nwant %s", got, want)
	}
	// The canonical form parses back to the same settings.
	again := mustSettings(t, want)
	if !reflect.DeepEqual(a, again) {
		t.Fatalf("round trip changed the settings: %+v and %+v", a, again)
	}
}

func TestLoosening(t *testing.T) {
	base := `{
  "permissions": {"allow": ["WebSearch"], "deny": ["Read(~/.ssh/**)"]},
  "sandbox": {
    "network": {"allowedDomains": ["a.example.com"], "deniedDomains": ["bad.example.com"]},
    "filesystem": {"allowWrite": ["./out"], "denyWrite": ["./.git"], "denyRead": ["~/.aws"]}
  },
  "hooks": {"PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "${ARGUS_HOOKS}/guard.sh"}]}]}
}`
	hooks := map[string]string{"guard.sh": "exit 0\n"}
	with := func(from, to string) string {
		if !strings.Contains(base, from) {
			t.Fatalf("base lacks %q", from)
		}
		return strings.Replace(base, from, to, 1)
	}
	tests := []struct {
		name      string
		next      string
		nextHooks map[string]string
		want      []LooseItem
	}{
		{name: "same", next: base, nextHooks: hooks},
		{name: "rule 1 network allow added", next: with(`["a.example.com"]`, `["a.example.com", "b.example.com"]`), nextHooks: hooks,
			want: []LooseItem{{LooseNetworkAllowAdded, "b.example.com"}}},
		{name: "rule 1 wildcard replaces host counts as addition", next: with(`["a.example.com"]`, `["*.example.com"]`), nextHooks: hooks,
			want: []LooseItem{{LooseNetworkAllowAdded, "*.example.com"}}},
		{name: "rule 1 network deny removed", next: with(`["bad.example.com"]`, `[]`), nextHooks: hooks,
			want: []LooseItem{{LooseNetworkDenyRemoved, "bad.example.com"}}},
		{name: "rule 2 permission allow added", next: with(`["WebSearch"]`, `["WebSearch", "Bash(make:*)"]`), nextHooks: hooks,
			want: []LooseItem{{LoosePermAllowAdded, "Bash(make:*)"}}},
		{name: "rule 2 permission deny removed", next: with(`["Read(~/.ssh/**)"]`, `[]`), nextHooks: hooks,
			want: []LooseItem{{LoosePermDenyRemoved, "Read(~/.ssh/**)"}}},
		{name: "rule 3 write allow added", next: with(`["./out"]`, `["./out", "~/.cache/x"]`), nextHooks: hooks,
			want: []LooseItem{{LooseWriteAllowAdded, "~/.cache/x"}}},
		{name: "rule 3 write deny removed", next: with(`["./.git"]`, `[]`), nextHooks: hooks,
			want: []LooseItem{{LooseWriteDenyRemoved, "./.git"}}},
		{name: "rule 3 read deny removed", next: with(`["~/.aws"]`, `[]`), nextHooks: hooks,
			want: []LooseItem{{LooseReadDenyRemoved, "~/.aws"}}},
		{name: "rule 4 hook added", next: with(`"hooks": {"PreToolUse"`, `"hooks": {"Stop": [{"matcher": "", "hooks": [{"type": "command", "command": "${ARGUS_HOOKS}/stop.sh"}]}], "PreToolUse"`),
			nextHooks: map[string]string{"guard.sh": "exit 0\n", "stop.sh": "x"},
			want:      []LooseItem{{LooseHookAdded, "Stop  ${ARGUS_HOOKS}/stop.sh sha256:" + digest("x")}, {LooseHookFileAdded, "stop.sh sha256:" + digest("x")}}},
		{name: "rule 4 guard hook removed", next: with(`"hooks": {"PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "${ARGUS_HOOKS}/guard.sh"}]}]}`, `"hooks": {}`), nextHooks: nil,
			want: []LooseItem{{LooseHookFileRemoved, "guard.sh sha256:" + digest("exit 0\n")}, {LooseHookRemoved, "PreToolUse Bash ${ARGUS_HOOKS}/guard.sh sha256:" + digest("exit 0\n")}}},
		{name: "rule 4 hook command changed", next: with(`guard.sh"`, `guard.sh --lax"`), nextHooks: hooks,
			want: []LooseItem{{LooseHookAdded, "PreToolUse Bash ${ARGUS_HOOKS}/guard.sh --lax sha256:" + digest("exit 0\n")}, {LooseHookRemoved, "PreToolUse Bash ${ARGUS_HOOKS}/guard.sh sha256:" + digest("exit 0\n")}}},
		{name: "rule 4 matcher changed", next: with(`"matcher": "Bash"`, `"matcher": "Edit"`), nextHooks: hooks,
			want: []LooseItem{{LooseHookAdded, "PreToolUse Edit ${ARGUS_HOOKS}/guard.sh sha256:" + digest("exit 0\n")}, {LooseHookRemoved, "PreToolUse Bash ${ARGUS_HOOKS}/guard.sh sha256:" + digest("exit 0\n")}}},
		{name: "rule 4 one byte of a hook file", next: base, nextHooks: map[string]string{"guard.sh": "exit 1\n"},
			want: []LooseItem{
				{LooseHookAdded, "PreToolUse Bash ${ARGUS_HOOKS}/guard.sh sha256:" + digest("exit 1\n")},
				{LooseHookFileChanged, "guard.sh sha256:" + digest("exit 0\n") + " -> sha256:" + digest("exit 1\n")},
				{LooseHookRemoved, "PreToolUse Bash ${ARGUS_HOOKS}/guard.sh sha256:" + digest("exit 0\n")},
			}},
		{name: "rule 4 unreferenced hook file added", next: base, nextHooks: map[string]string{"guard.sh": "exit 0\n", "extra.sh": ""},
			want: []LooseItem{{LooseHookFileAdded, "extra.sh sha256:" + digest("")}}},
		// Tightening is not loosening.
		{name: "allow removed", next: with(`["WebSearch"]`, `[]`), nextHooks: hooks},
		{name: "deny added", next: with(`["Read(~/.ssh/**)"]`, `["Read(~/.ssh/**)", "Read(~/.gnupg/**)"]`), nextHooks: hooks},
		{name: "network allow removed", next: with(`["a.example.com"]`, `[]`), nextHooks: hooks},
		{name: "network deny added", next: with(`["bad.example.com"]`, `["bad.example.com", "worse.example.com"]`), nextHooks: hooks},
		{name: "write deny added", next: with(`["./.git"]`, `["./.git", "./.github"]`), nextHooks: hooks},
		{name: "order only", next: with(`["WebSearch"]`, ` ["WebSearch"] `), nextHooks: hooks},
	}
	active := mustSettings(t, base)
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := Loosening(active, mustSettings(t, tc.next), hooks, tc.nextHooks)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got  %v\nwant %v", got, tc.want)
			}
			if (LooseningToken(got) == "") != (len(tc.want) == 0) {
				t.Fatal("the token must be empty exactly when nothing loosens")
			}
		})
	}
}

func TestLooseningFirstActivation(t *testing.T) {
	next := mustSettings(t, `{
  "permissions": {"allow": ["WebSearch"], "deny": ["Read(~/.ssh/**)"]},
  "sandbox": {"network": {"allowedDomains": ["a.example.com"], "deniedDomains": ["bad.example.com"]},
    "filesystem": {"allowWrite": ["./out"], "denyWrite": ["./.git"], "denyRead": ["~/.aws"]}},
  "hooks": {"Stop": [{"matcher": "", "hooks": [{"type": "command", "command": "${ARGUS_HOOKS}/r.sh"}]}]}
}`)
	got := Loosening(ToolSettings{}, next, nil, map[string]string{"r.sh": "x"})
	want := []LooseItem{
		{LooseHookAdded, "Stop  ${ARGUS_HOOKS}/r.sh sha256:" + digest("x")},
		{LooseHookFileAdded, "r.sh sha256:" + digest("x")},
		{LooseNetworkAllowAdded, "a.example.com"},
		{LoosePermAllowAdded, "WebSearch"},
		{LooseWriteAllowAdded, "./out"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %v\nwant %v", got, want)
	}
	// Denies on a first activation are additions to the empty set, never a loosening.
	if got := Loosening(ToolSettings{}, mustSettings(t, `{"permissions": {"deny": ["x"]}}`), nil, nil); len(got) != 0 {
		t.Fatalf("a first activation with only denies loosens: %v", got)
	}
	if got := Loosening(ToolSettings{}, ToolSettings{}, nil, nil); len(got) != 0 {
		t.Fatalf("empty to empty loosens: %v", got)
	}
}

func TestLooseningRollbackDirection(t *testing.T) {
	older := mustSettings(t, `{"sandbox": {"network": {"allowedDomains": ["a.example.com"]}}, "permissions": {"deny": ["Read(x)"]}}`)
	newer := mustSettings(t, `{"sandbox": {"network": {"allowedDomains": ["a.example.com", "b.example.com"]}}, "permissions": {"deny": ["Read(x)", "Read(y)"]}}`)
	// Activating the newer state loosens: b.example.com is new.
	fwd := Loosening(older, newer, nil, nil)
	if !reflect.DeepEqual(fwd, []LooseItem{{LooseNetworkAllowAdded, "b.example.com"}}) {
		t.Fatalf("forward: %v", fwd)
	}
	// Rolling back from newer to older removes the deny of Read(y) and loosens too.
	back := Loosening(newer, older, nil, nil)
	if !reflect.DeepEqual(back, []LooseItem{{LoosePermDenyRemoved, "Read(y)"}}) {
		t.Fatalf("rollback: %v", back)
	}
	if LooseningToken(fwd) == LooseningToken(back) {
		t.Fatal("different lists must give different tokens")
	}
}

func TestLooseningToken(t *testing.T) {
	a := []LooseItem{{LooseNetworkAllowAdded, "a.com"}, {LoosePermAllowAdded, "WebSearch"}}
	b := []LooseItem{{LoosePermAllowAdded, "WebSearch"}, {LooseNetworkAllowAdded, "a.com"}}
	if LooseningToken(a) == "" || LooseningToken(a) != LooseningToken(b) {
		t.Fatal("the token must not depend on the order")
	}
	if len(LooseningToken(a)) != 64 {
		t.Fatalf("token %q is no SHA-256 digest", LooseningToken(a))
	}
	c := []LooseItem{{LooseNetworkAllowAdded, "a.com"}}
	if LooseningToken(a) == LooseningToken(c) {
		t.Fatal("a different list must give a different token")
	}
	if LooseningToken(nil) != "" || LooseningToken([]LooseItem{}) != "" {
		t.Fatal("an empty list needs no token")
	}
	if a[0].Kind != LooseNetworkAllowAdded || b[0].Kind != LoosePermAllowAdded {
		t.Fatal("LooseningToken must not reorder its input")
	}
}
