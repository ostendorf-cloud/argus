package server

import (
	"context"
	"strings"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/store"
)

// cleanReferences keeps the references that name a repository registered in the workspace,
// other than the target repository. The name takes the spelling of the registered one, so
// "Acme/Widget" and "acme/widget" are one. A name is kept once, and at most
// api.MaxSliceReferences stay. The dropped names are returned in the order they came.
func cleanReferences(in []api.SliceReference, repos []store.Repository, target string) (kept []api.SliceReference, dropped []string) {
	registered := make(map[string]string, len(repos))
	for _, r := range repos {
		registered[strings.ToLower(r.Name)] = r.Name
	}
	seen := map[string]bool{}
	for _, ref := range in {
		key := strings.ToLower(ref.Repository)
		name, ok := registered[key]
		switch {
		case !ok || key == strings.ToLower(target) || seen[key] || len(kept) >= api.MaxSliceReferences:
			dropped = append(dropped, ref.Repository)
		default:
			seen[key] = true
			kept = append(kept, api.SliceReference{Repository: name, Why: oneLine(ref.Why)})
		}
	}
	return kept, dropped
}

// dropUnknownReferences cleans the references of every slice of a plan against the
// repositories of the workspace. It returns the dropped names, each once.
func dropUnknownReferences(p *api.Plan, repos []store.Repository, target string) []string {
	var dropped []string
	seen := map[string]bool{}
	for i := range p.Slices {
		kept, gone := cleanReferences(p.Slices[i].References, repos, target)
		p.Slices[i].References = kept
		for _, name := range gone {
			if !seen[name] {
				seen[name] = true
				dropped = append(dropped, name)
			}
		}
	}
	return dropped
}

// nonNilReferences gives a list that marshals as an empty array, never null.
func nonNilReferences(in []api.SliceReference) []api.SliceReference {
	if in == nil {
		return []api.SliceReference{}
	}
	return in
}

// jobReferences turns the references stored for a work item into those a job carries. A
// repository that was removed since the plan is left out, and so is the target itself.
func jobReferences(stored []api.SliceReference, repos []store.Repository, target string) []api.JobReference {
	kept, _ := cleanReferences(stored, repos, target)
	branches := make(map[string]string, len(repos))
	for _, r := range repos {
		branches[r.Name] = r.DefaultBranch
	}
	out := make([]api.JobReference, 0, len(kept))
	for _, ref := range kept {
		out = append(out, api.JobReference{Repository: ref.Repository, DefaultBranch: branches[ref.Repository], Why: ref.Why})
	}
	return out
}

// referenceTargets tells whether the workspace has a repository besides the target. A plan
// brief asks for references only then.
func (s *wsCtx) referenceTargets(ctx context.Context, target string) (bool, []store.Repository, error) {
	repos, err := s.store.ListRepositories(ctx)
	if err != nil {
		return false, nil, err
	}
	for _, r := range repos {
		if !strings.EqualFold(r.Name, target) {
			return true, repos, nil
		}
	}
	return false, repos, nil
}

// referenceDeliver is the line of the plan brief about the `references` key. It points at the
// list of earlier work as the usual source.
func referenceDeliver(in briefInput) string {
	if !in.ReferenceTargets {
		return ""
	}
	return "\n- Add to a slice the key `references` only when another repository of this workspace already solved a part of it: " +
		"at most 2 objects `{\"repository\": \"owner/name\", \"why\": \"<one line>\"}`. The earlier work above names such repositories. " +
		"The implementer gets a read only checkout. Leave the key out otherwise."
}
