package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"path"
	"reflect"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/ostendorf-cloud/argus/internal/commitrules"
)

// decodeStrict reads a JSON value the way the runner reads a plan or learnings file: no unknown
// field and exactly one value.
func decodeStrict(b []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if dec.More() {
		return errors.New("more than one JSON value")
	}
	return nil
}

func hasCycle(ss []Slice) bool {
	deps := map[string][]string{}
	for _, s := range ss {
		deps[s.Key] = s.DependsOn
	}
	state := map[string]int{}
	var visit func(k string) bool
	visit = func(k string) bool {
		switch state[k] {
		case 1:
			return true
		case 2:
			return false
		}
		state[k] = 1
		for _, d := range deps[k] {
			if visit(d) {
				return true
			}
		}
		state[k] = 2
		return false
	}
	for _, s := range ss {
		if visit(s.Key) {
			return true
		}
	}
	return false
}

func cleanText(s string, multiline bool) bool {
	if !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if r == '\t' || r == '\n' && multiline {
			continue
		}
		if r == 0 || unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// FuzzPlanJSON reads a plan answer and checks what a plan that passes must hold: every slice
// has a unique key, a valid branch name and relative paths without "..", the dependencies
// name slices of the plan and form no cycle, and the plan survives a round trip.
func FuzzPlanJSON(f *testing.F) {
	for _, p := range []Plan{
		okPlan(),
		okPlan(okSlice("a"), okSlice("b", "a"), okSlice("c", "a", "b")),
		okPlan(okSlice("a", "b"), okSlice("b", "a")),
	} {
		b, _ := json.Marshal(p)
		f.Add(b, 5000)
	}
	f.Add([]byte(`{"text":"x","slices":[]}`), 100)
	f.Add([]byte(`{"text":"x","slices":[{"key":"a","type":"feat","branch":"abc","title":"t","description":"d","acceptance":["a"],"depends_on":[],"estimated_lines":1,"planned_paths":["a/../b"],"generated_paths":[]}]}`), 100)
	f.Add([]byte(`{"text":"x","slices":null} {"x":1}`), 100)
	f.Add([]byte(`[]`), 1)
	f.Add([]byte(`{"slices":[{"key":"a\u0000"}]}`), -5)
	f.Fuzz(func(t *testing.T, raw []byte, maxLines int) {
		var p Plan
		if err := decodeStrict(raw, &p); err != nil {
			return
		}
		if err := p.Validate(maxLines); err != nil {
			return
		}
		if len(p.Slices) < 1 || len(p.Slices) > MaxSlices {
			t.Fatalf("%d slices accepted", len(p.Slices))
		}
		if !cleanText(p.Text, true) || strings.TrimSpace(p.Text) == "" {
			t.Fatalf("plan text %q accepted", p.Text)
		}
		keys := map[string]bool{}
		branches := map[string]bool{}
		for _, s := range p.Slices {
			if keys[s.Key] {
				t.Fatalf("key %q twice", s.Key)
			}
			keys[s.Key] = true
			name := commitrules.BranchName(s.Type, s.Branch)
			if err := commitrules.CheckBranch(name); err != nil || branches[name] {
				t.Fatalf("branch %q accepted: %v", name, err)
			}
			branches[name] = true
			if s.EstimatedLines < 1 || s.EstimatedLines > maxLines {
				t.Fatalf("estimate %d with limit %d", s.EstimatedLines, maxLines)
			}
			for _, list := range [][]string{s.PlannedPaths, s.GeneratedPaths} {
				for _, q := range list {
					if strings.HasPrefix(q, "/") || strings.Contains(q, "\\") || !cleanText(q, false) || strings.TrimSpace(q) == "" {
						t.Fatalf("path %q accepted", q)
					}
					for _, seg := range strings.Split(q, "/") {
						if seg == ".." {
							t.Fatalf("path %q leaves the repository", q)
						}
					}
					if c := path.Clean(q); c == ".." || strings.HasPrefix(c, "../") {
						t.Fatalf("path %q cleans to %q", q, c)
					}
				}
			}
			if !cleanText(s.Title, false) || strings.ContainsAny(s.Title, "\n\r") || !cleanText(s.Description, true) {
				t.Fatalf("slice %q has odd text", s.Key)
			}
		}
		for _, s := range p.Slices {
			for _, d := range s.DependsOn {
				if !keys[d] || d == s.Key {
					t.Fatalf("slice %q depends on %q", s.Key, d)
				}
			}
		}
		if hasCycle(p.Slices) {
			t.Fatal("a plan with a dependency cycle is accepted")
		}
		out, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		var back Plan
		if err := decodeStrict(out, &back); err != nil {
			t.Fatalf("a plan that passed does not read back: %v", err)
		}
		if err := back.Validate(maxLines); err != nil {
			t.Fatalf("a plan that passed fails after a round trip: %v", err)
		}
		if !reflect.DeepEqual(normalize(p), normalize(back)) {
			t.Fatal("the round trip changed the plan")
		}
	})
}

// normalize turns nil and empty slices into one form, which JSON does not tell apart.
func normalize(p Plan) Plan {
	b, _ := json.Marshal(p)
	var out Plan
	_ = json.Unmarshal(b, &out)
	b, _ = json.Marshal(out)
	var again Plan
	_ = json.Unmarshal(b, &again)
	return again
}

// FuzzLearningsJSON reads a learnings answer. A malformed answer is an error. A valid one
// names no slice, holds clean text and reads back.
func FuzzLearningsJSON(f *testing.F) {
	f.Add([]byte(`{}`))
	f.Add([]byte(`{"adrs":[{"title":"T","context":"c","decision":"d","consequences":"q"}]}`))
	f.Add([]byte(`{"adrs":[{"title":"T","context":"## Decision Outcome","decision":"d","consequences":"q"}]}`))
	f.Add([]byte(`{"global_skills":[{"name":"argus-decisions","description":"d","text":"t"}]}`))
	f.Add([]byte(`{"adrs":[{"title":"T","slice":"a","context":"c","decision":"d","consequences":"q"}]}`))
	f.Add([]byte(`null`))
	f.Add([]byte(`{"adrs":null,"global_skills":[]} 1`))
	f.Fuzz(func(t *testing.T, raw []byte) {
		var l Learnings
		if err := decodeStrict(raw, &l); err != nil {
			return
		}
		if err := l.Validate(); err != nil {
			return
		}
		for _, a := range l.ADRs {
			if a.Slice != "" || !cleanText(a.Title, false) || strings.ContainsAny(a.Title, "\r\n") {
				t.Fatalf("record proposal %+v accepted", a)
			}
			for _, tx := range []string{a.Context, a.Decision, a.Consequences} {
				if strings.TrimSpace(tx) == "" {
					t.Fatal("blank record text accepted")
				}
				for _, line := range strings.Split(tx, "\n") {
					switch strings.TrimRight(line, " ") {
					case RecordHeadingContext, RecordHeadingDecision, RecordHeadingConsequences:
						t.Fatalf("heading line in %q", tx)
					}
				}
			}
		}
		seen := map[string]bool{}
		for _, s := range l.GlobalSkills {
			if seen[s.Name] || reservedSkillRE.MatchString(s.Name) || !skillNameRE.MatchString(s.Name) {
				t.Fatalf("skill name %q accepted", s.Name)
			}
			seen[s.Name] = true
		}
		out, _ := json.Marshal(l)
		var back Learnings
		if err := decodeStrict(out, &back); err != nil || back.Validate() != nil {
			t.Fatalf("learnings do not read back: %v", err)
		}
		if g := l.Global(); len(g.ADRs) != len(l.ADRs) {
			t.Fatal("Global changed the number of records")
		}
	})
}
