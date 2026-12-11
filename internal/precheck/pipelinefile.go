package precheck

import "fmt"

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
