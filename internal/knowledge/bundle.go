package knowledge

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/frontmatter"
)

// Modes of the files in a bundle.
const (
	ModeFile = 0o644
	ModeExec = 0o755
)

// CanonicalSkill writes the SKILL.md that the runner installs. The front matter holds name,
// description, license, compatibility and metadata only, in that order, with the keys of
// the metadata sorted. Every value is a double-quoted scalar. The body follows byte for byte.
// The same skill always gives the same bytes.
func CanonicalSkill(sk Skill) []byte {
	var b strings.Builder
	b.WriteString("---\n")
	b.WriteString("name: " + frontmatter.Quote(sk.Name) + "\n")
	b.WriteString("description: " + frontmatter.Quote(sk.Description) + "\n")
	if sk.License != "" {
		b.WriteString("license: " + frontmatter.Quote(sk.License) + "\n")
	}
	if sk.Compatibility != "" {
		b.WriteString("compatibility: " + frontmatter.Quote(sk.Compatibility) + "\n")
	}
	if len(sk.Metadata) > 0 {
		b.WriteString("metadata:\n")
		keys := make([]string, 0, len(sk.Metadata))
		for k := range sk.Metadata {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			b.WriteString("  " + k + ": " + frontmatter.Quote(sk.Metadata[k]) + "\n")
		}
	}
	b.WriteString("---\n")
	out := []byte(b.String())
	return append(out, sk.Body...)
}

// Build checks a tree and writes its bundle. It returns the struct, the exact bytes of its
// JSON form and the lower case hexadecimal SHA-256 of those bytes. An invalid tree is an
// error that names the first problem. Equal trees give equal bytes: skills, files and
// settings are sorted and every skill is written in its canonical form.
func Build(tree Tree) (api.KnowledgeBundle, []byte, string, error) {
	st, ps := Validate(tree)
	for _, p := range ps {
		if !p.Warning {
			return api.KnowledgeBundle{}, nil, "", fmt.Errorf("the state is not valid: %s", p)
		}
	}
	// Only what goes into the bundle counts: the instructions, the settings, the skill files
	// and the hook files. Other tool files do not. The generated skill of the decision records
	// has caps of its own, and the size of the finished bundle is checked below.
	total := len(st.Instructions) + len(st.SettingsJSON)
	for _, sk := range st.Skills {
		for _, b := range sk.Files {
			total += len(b)
		}
	}
	for _, b := range st.Hooks {
		total += len(b)
	}
	for _, rules := range st.Rules {
		total += len(rules.Instructions)
		for _, sk := range rules.Skills {
			for _, b := range sk.Files {
				total += len(b)
			}
		}
	}
	// Base64 adds a third, so a tree of more than three quarters of the cap cannot fit.
	if total > MaxBundle/4*3 {
		return api.KnowledgeBundle{}, nil, "", fmt.Errorf("%w: the bundle would be larger than %d MiB", ErrLimit, MaxBundle>>20)
	}

	bundle := api.KnowledgeBundle{
		Version:      api.KnowledgeBundleVersion,
		Commit:       tree.Commit,
		Instructions: st.Instructions,
		Skills:       []api.BundleSkill{},
		Settings:     json.RawMessage(st.SettingsJSON),
		Hooks:        []api.BundleFile{},
	}
	bundleSkill := func(sk Skill) api.BundleSkill {
		bs := api.BundleSkill{Name: sk.Name, Repository: sk.Repository}
		// SourcePath is <dir>/SKILL.md, the files lie next to it.
		base := strings.TrimSuffix(sk.SourcePath, SkillFile)
		rels := make([]string, 0, len(sk.Files))
		for rel := range sk.Files {
			rels = append(rels, rel)
		}
		sort.Strings(rels)
		for _, rel := range rels {
			content := sk.Files[rel]
			mode := ModeFile
			if tree.Exec[base+rel] {
				mode = ModeExec
			}
			if rel == SkillFile {
				content, mode = CanonicalSkill(sk), ModeFile
			}
			bs.Files = append(bs.Files, newBundleFile(rel, mode, content))
		}
		return bs
	}
	for _, sk := range st.Skills {
		bundle.Skills = append(bundle.Skills, bundleSkill(sk))
	}
	for _, rules := range st.Rules {
		if rules.Instructions != "" {
			bundle.Repositories = append(bundle.Repositories, api.BundleRepository{Name: rules.Key, Instructions: rules.Instructions})
		}
		for _, sk := range rules.Skills {
			bundle.Skills = append(bundle.Skills, bundleSkill(sk))
		}
		// The accepted records of one repository of other people reach only its sessions.
		if sk, ok := ruleRecordsSkill(rules.Key, rules.Records); ok {
			bundle.Skills = append(bundle.Skills, sk)
		}
	}
	// The accepted global records reach a session as one generated skill.
	if sk, ok := decisionsSkill(st.Records); ok {
		bundle.Skills = append(bundle.Skills, sk)
	}
	// Skill names are unique in a state, so the name alone gives the order.
	sort.Slice(bundle.Skills, func(i, j int) bool { return bundle.Skills[i].Name < bundle.Skills[j].Name })
	names := make([]string, 0, len(st.Hooks))
	for n := range st.Hooks {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		bundle.Hooks = append(bundle.Hooks, newBundleFile(n, ModeExec, st.Hooks[n]))
	}

	raw, err := json.Marshal(bundle)
	if err != nil {
		return api.KnowledgeBundle{}, nil, "", fmt.Errorf("writing the bundle: %w", err)
	}
	if len(raw) > MaxBundle {
		return api.KnowledgeBundle{}, nil, "", fmt.Errorf("%w: the bundle is larger than %d MiB", ErrLimit, MaxBundle>>20)
	}
	sum := sha256.Sum256(raw)
	return bundle, raw, hex.EncodeToString(sum[:]), nil
}

func newBundleFile(path string, mode int, content []byte) api.BundleFile {
	sum := sha256.Sum256(content)
	return api.BundleFile{Path: path, Mode: mode, SHA256: hex.EncodeToString(sum[:]), Content: content}
}
