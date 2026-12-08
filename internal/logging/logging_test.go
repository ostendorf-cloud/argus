package logging

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func env(vars map[string]string) func(string) string {
	return func(name string) string { return vars[name] }
}

func TestFormatFollowsTheVariableOrTheDefault(t *testing.T) {
	cases := []struct {
		name     string
		vars     map[string]string
		def      string
		wantJSON bool
	}{
		{"default json", nil, JSON, true},
		{"default text", nil, Text, false},
		{"variable beats default", map[string]string{FormatEnv: "text"}, JSON, false},
		{"variable json", map[string]string{FormatEnv: "json"}, Text, true},
		{"case and spaces", map[string]string{FormatEnv: " JSON "}, Text, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var buf bytes.Buffer
			log, err := New(&buf, env(c.vars), c.def)
			if err != nil {
				t.Fatal(err)
			}
			log.Info("server started", "listen", ":8080")
			line := strings.TrimSpace(buf.String())
			var parsed map[string]any
			isJSON := json.Unmarshal([]byte(line), &parsed) == nil
			if isJSON != c.wantJSON {
				t.Fatalf("line %q, json = %v, want %v", line, isJSON, c.wantJSON)
			}
			// The attributes of a line stay the same in both formats.
			if !strings.Contains(line, "listen") || !strings.Contains(line, "server started") {
				t.Fatalf("line lacks the message or the attribute: %s", line)
			}
			if isJSON && (parsed["msg"] != "server started" || parsed["listen"] != ":8080" || parsed["level"] != "INFO") {
				t.Fatalf("json line = %v", parsed)
			}
		})
	}
}

func TestLevel(t *testing.T) {
	cases := []struct {
		level string
		want  []string
	}{
		{"", []string{"info", "warn", "error"}},
		{"info", []string{"info", "warn", "error"}},
		{"debug", []string{"debug", "info", "warn", "error"}},
		{"WARN", []string{"warn", "error"}},
		{"error", []string{"error"}},
	}
	for _, c := range cases {
		t.Run(c.level, func(t *testing.T) {
			var buf bytes.Buffer
			log, err := New(&buf, env(map[string]string{LevelEnv: c.level}), Text)
			if err != nil {
				t.Fatal(err)
			}
			log.Debug("m-debug")
			log.Info("m-info")
			log.Warn("m-warn")
			log.Error("m-error")
			var got []string
			for _, l := range []string{"debug", "info", "warn", "error"} {
				if strings.Contains(buf.String(), "m-"+l) {
					got = append(got, l)
				}
			}
			if strings.Join(got, ",") != strings.Join(c.want, ",") {
				t.Fatalf("level %q logged %v, want %v", c.level, got, c.want)
			}
		})
	}
}

func TestInvalidValuesFailWithTheVariableName(t *testing.T) {
	_, err := New(&bytes.Buffer{}, env(map[string]string{FormatEnv: "yaml"}), JSON)
	if err == nil || !strings.Contains(err.Error(), "ARGUS_LOG_FORMAT") || !strings.Contains(err.Error(), "json or text") {
		t.Fatalf("format error = %v", err)
	}
	_, err = New(&bytes.Buffer{}, env(map[string]string{LevelEnv: "loud"}), JSON)
	if err == nil || !strings.Contains(err.Error(), "ARGUS_LOG_LEVEL") || !strings.Contains(err.Error(), "debug, info, warn or error") {
		t.Fatalf("level error = %v", err)
	}
	if _, err := ParseLevel("trace"); err == nil {
		t.Fatal("trace is no level")
	}
	if l, err := ParseLevel("warn"); err != nil || l != slog.LevelWarn {
		t.Fatalf("warn = %v, %v", l, err)
	}
}

func TestRunnerDefaultIsJSONWithoutATerminal(t *testing.T) {
	file, err := os.Create(filepath.Join(t.TempDir(), "stderr"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	null, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = null.Close() }()
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = read.Close(); _ = write.Close() }()
	for name, f := range map[string]*os.File{"file": file, "null device": null, "pipe": write} {
		if IsTerminal(f) || RunnerDefault(f) != JSON {
			t.Fatalf("%s counts as a terminal", name)
		}
	}
}
