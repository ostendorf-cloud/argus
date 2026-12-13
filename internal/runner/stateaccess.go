package runner

import (
	"os"
	"path/filepath"
	"slices"
)

// stateKept are the children of the state directory that are never denied as a whole,
// because the session needs a path through them. work holds the own work tree, bin holds the
// `argus` link, and cache and reference are denied by baseSettings below their own roots
// and given back for one directory, as F10 and F11 describe. runskills is the same for the
// skills directory of the run (F12). knowledge is no longer kept: the bundle store holds the
// skills of every repository, so restrictState denies it with the other children.
var stateKept = []string{"work", "bin", "cache", "reference", "runskills"}

// restrictState adds the read rules for the state directory of the runner to base. A session
// reads nothing of it except its own work tree, its cache, its reference checkouts and the
// directory of the `argus` link.
//
// No entry names the state directory, the work directory or any ancestor of what the session
// needs, so the own work tree never depends on how the sandbox orders a narrow allow entry
// against a wide deny entry. The entries are enumerated at the start of the session: every
// child of the state directory that is not on a path to something the job needs, and every
// other work tree below work. The sandbox list and the Read tool get the same entries. A
// run that starts later is not covered for a session that already runs. workDir may be
// empty, then no work tree is spared.
func (r *Runner) restrictState(base *runnerSettings, workDir string) {
	rule := func(path string) string { return "Read(/" + filepath.ToSlash(path) + ")" }
	deny := func(path string) {
		for _, p := range resolved(path) {
			base.DenyRead = appendNew(base.DenyRead, p)
			base.Deny = appendNew(base.Deny, rule(p))
			base.Deny = appendNew(base.Deny, rule(p+"/**"))
		}
	}
	configs := r.configDirs()
	if entries, err := os.ReadDir(r.opts.Dir); err == nil {
		for _, e := range entries {
			child := filepath.Join(r.opts.Dir, e.Name())
			if slices.Contains(stateKept, e.Name()) || onPathTo(child, configs) {
				continue
			}
			deny(child)
		}
	}
	// The temporary directory holds the files of every run. It is not kept above.
	deny(filepath.Join(r.opts.Dir, "tmp"))
	workRoot := filepath.Join(r.opts.Dir, "work")
	own := resolved(workDir)
	if entries, err := os.ReadDir(workRoot); err == nil {
		for _, e := range entries {
			dir := filepath.Join(workRoot, e.Name())
			if workDir != "" && (dir == workDir || slices.ContainsFunc(own, func(o string) bool { return within(o, dir) || within(dir, o) })) {
				continue
			}
			deny(dir)
		}
	}
}

// restrictRunSkills denies the skills directory of every other run that exists now, one by one,
// for the sandbox and the file tools. It never denies the root of the directories: the root is
// an ancestor of the directory the session needs, so a deny entry there would depend on how
// the sandbox orders a narrow allow entry against a wide deny entry. The own directory gets
// no entry at all. A session cannot write it anyway: the sandbox allows writes in the work
// tree only, and the file tools ask for a permission that no one gives. own may be empty.
// Known gap: the directory of a run that starts later is not covered.
func (r *Runner) restrictRunSkills(base *runnerSettings, own string) {
	rule := func(path string) string { return "Read(/" + filepath.ToSlash(path) + ")" }
	writeDeny := func(path string) {
		for _, p := range resolved(path) {
			base.DenyWrite = appendNew(base.DenyWrite, p)
			base.Deny = appendNew(base.Deny, "Edit(/"+filepath.ToSlash(p)+"/**)")
			base.Deny = appendNew(base.Deny, "Write(/"+filepath.ToSlash(p)+"/**)")
		}
	}
	root := RunSkillsRoot(r.opts.Dir)
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	ownForms := resolved(own)
	for _, e := range entries {
		dir := filepath.Join(root, e.Name())
		if own != "" && slices.ContainsFunc(ownForms, func(o string) bool { return within(o, dir) || within(dir, o) }) {
			continue
		}
		writeDeny(dir)
		for _, p := range resolved(dir) {
			base.DenyRead = appendNew(base.DenyRead, p)
			base.Deny = appendNew(base.Deny, rule(p))
			base.Deny = appendNew(base.Deny, rule(p+"/**"))
		}
	}
}

// onPathTo reports whether child is, contains or lies inside one of the targets.
func onPathTo(child string, targets []string) bool {
	for _, t := range targets {
		for _, c := range resolved(child) {
			for _, tt := range resolved(t) {
				if within(c, tt) || within(tt, c) {
					return true
				}
			}
		}
	}
	return false
}

func appendNew(list []string, s string) []string {
	if slices.Contains(list, s) {
		return list
	}
	return append(list, s)
}
