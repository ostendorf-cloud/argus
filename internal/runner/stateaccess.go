package runner

import (
	"os"
	"path/filepath"
	"slices"
)

// restrictState adds the read rules for the state directory of the runner to base. A session
// reads nothing of the state directory except its own work tree and the directory of the
// `argus` link. The work trees, the clones and the temporary files of other runs, the
// caches and the files of the runner stay unreadable, and so does anything the runner adds
// to the directory later.
//
// The sandbox entry names the whole directory, and narrower allowRead entries give back the
// work tree and the bin directory, as F10 does for the build cache. The Read tool has no
// allow-over-deny order, so its rules name the temporary directory and the work trees of the
// other runs that exist when the session starts. workDir may be empty, then nothing is
// given back.
func (r *Runner) restrictState(base *runnerSettings, workDir string) {
	rule := func(path string) string { return "Read(/" + filepath.ToSlash(path) + "/**)" }
	base.DenyRead = append(base.DenyRead, resolved(r.opts.Dir)...)
	for _, p := range resolved(filepath.Join(r.opts.Dir, "tmp")) {
		base.Deny = append(base.Deny, rule(p))
	}
	workRoot := filepath.Join(r.opts.Dir, "work")
	own := resolved(workDir)
	if entries, err := os.ReadDir(workRoot); err == nil {
		for _, e := range entries {
			dir := filepath.Join(workRoot, e.Name())
			if dir == workDir {
				continue
			}
			for _, p := range resolved(dir) {
				if !slices.Contains(own, p) {
					base.Deny = append(base.Deny, rule(p))
				}
			}
		}
	}
	if workDir != "" {
		base.AllowRead = append(base.AllowRead, own...)
	}
	if r.binDir != "" {
		base.AllowRead = append(base.AllowRead, resolved(r.binDir)...)
	}
}
