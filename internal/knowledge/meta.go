package knowledge

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

// Keys of the skill metadata that Argus reads. Every other key with the prefix "argus-" is an error.
const (
	MetaPaths  = "argus-paths"
	MetaTags   = "argus-tags"
	MetaCIJob  = "argus-ci-job"
	metaPrefix = "argus-"
)

// Caps on the metadata values.
const (
	MaxMetaPaths = 20
	MaxMetaTags  = 10
	MaxCIJob     = 100
)

var tagPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

// Meta is what Argus reads from the metadata of a skill.
type Meta struct {
	// Paths are globs of the files that the skill applies to.
	Paths []string
	// Tags are lower case labels.
	Tags []string
	// CIJob names the CI job that enforces the convention.
	CIJob string
}

// ParseMeta checks the metadata of a skill and returns what Argus reads from it. Keys
// without the prefix "argus-" pass through unread. The error names the key and the rule.
func ParseMeta(md map[string]string) (Meta, error) {
	var m Meta
	keys := make([]string, 0, len(md))
	for k := range md {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := md[k]
		if !strings.HasPrefix(k, metaPrefix) {
			continue
		}
		switch k {
		case MetaPaths:
			items, err := splitList(v, MaxMetaPaths)
			if err != nil {
				return Meta{}, fmt.Errorf("%s: %w", k, err)
			}
			for _, g := range items {
				if err := CheckGlob(g); err != nil {
					return Meta{}, fmt.Errorf("%s: %w", k, err)
				}
			}
			m.Paths = items
		case MetaTags:
			items, err := splitList(v, MaxMetaTags)
			if err != nil {
				return Meta{}, fmt.Errorf("%s: %w", k, err)
			}
			for _, tag := range items {
				if !tagPattern.MatchString(tag) {
					return Meta{}, fmt.Errorf("%s: a tag must be lower case letters, digits and - and at most 32 characters", k)
				}
			}
			m.Tags = items
		case MetaCIJob:
			job := strings.TrimSpace(v)
			switch {
			case strings.ContainsAny(job, "\n\r"):
				return Meta{}, fmt.Errorf("%s: the value must be one line", k)
			case utf8.RuneCountInString(job) > MaxCIJob:
				return Meta{}, fmt.Errorf("%s: the value is longer than %d characters", k, MaxCIJob)
			}
			m.CIJob = job
		default:
			return Meta{}, fmt.Errorf("the metadata key %s is not known, Argus reads only %s, %s and %s", shortName(k), MetaPaths, MetaTags, MetaCIJob)
		}
	}
	return m, nil
}

// splitList splits a comma-joined value. An empty value is an empty list. Duplicates drop out.
func splitList(v string, limit int) ([]string, error) {
	if strings.ContainsAny(v, "\n\r") {
		return nil, fmt.Errorf("the value must be one line")
	}
	if strings.TrimSpace(v) == "" {
		return nil, nil
	}
	var out []string
	seen := map[string]bool{}
	for _, part := range strings.Split(v, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			return nil, fmt.Errorf("the list has an empty entry")
		}
		if seen[part] {
			continue
		}
		seen[part] = true
		out = append(out, part)
		if len(out) > limit {
			return nil, fmt.Errorf("the list has more than %d entries", limit)
		}
	}
	return out, nil
}
