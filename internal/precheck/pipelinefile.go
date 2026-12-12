package precheck

import "fmt"

// CheckPipelineDelete checks the work item that removes one pipeline file. The diff must
// delete exactly this file and show no other change.
func CheckPipelineDelete(d Diff, path string) []Finding {
	var out []Finding
	red := func(file, format string, args ...any) {
		out = append(out, Finding{Check: CheckAttachedFile, Severity: SeverityRed, File: file, Message: fmt.Sprintf(format, args...)})
	}
	deleted := 0
	for _, f := range d.Files {
		switch {
		case f.Status == StatusDeleted && f.OldPath == path && f.NewPath == "":
			deleted++
		case f.OldPath == path || f.NewPath == path:
			red(path, "the file %s must be deleted, not changed, renamed or copied", path)
		default:
			p := f.Path()
			red(p, "the change touches %s, but the work item only deletes %s", p, path)
		}
	}
	switch {
	case deleted > 1:
		red(path, "the diff holds more than one entry for %s", path)
	case deleted == 0 && len(out) == 0:
		red(path, "the diff does not delete the file %s", path)
	}
	return out
}

// CheckPipelineFile checks the pipeline file that the server attached to a work item. The
// file is the same kind of whole document as the concept file, new or changed in place, so
// the blob of the head commit is compared with the blob of the attached text. The change
// must touch no other file: the work item exists to carry this file and nothing else.
func CheckPipelineFile(d Diff, path, content string, head ConceptFile) []Finding {
	out := CheckConceptFile(d, path, content, head)
	for _, f := range d.Files {
		for _, p := range []string{f.OldPath, f.NewPath} {
			if p == "" || p == path {
				continue
			}
			out = append(out, Finding{Check: CheckAttachedFile, Severity: SeverityRed, File: p,
				Message: fmt.Sprintf("the change touches %s, but the work item changes only %s", p, path)})
		}
	}
	return out
}
