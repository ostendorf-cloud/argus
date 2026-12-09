package precheck

import (
	"crypto/sha1" //nolint:gosec // The git blob id is a SHA-1. It names content and protects nothing.
	"encoding/hex"
	"fmt"
	"strconv"
)

// GitBlobSHA is the id git gives a blob with the content: the SHA-1 of "blob <size>\0" and the
// content.
func GitBlobSHA(content string) string {
	h := sha1.New() //nolint:gosec // See above.
	_, _ = h.Write([]byte("blob " + strconv.Itoa(len(content)) + "\x00"))
	_, _ = h.Write([]byte(content))
	return hex.EncodeToString(h.Sum(nil))
}

// ConceptFile is the state of the concept file on the head of the branch of the pull request,
// as the git tree shows it.
type ConceptFile struct {
	// Exists is false when the tree has no such file.
	Exists bool
	// Blob is the git blob sha and Mode the git mode of the file.
	Blob string
	Mode string
}

// CheckConceptFile checks the concept file that the server attached to a work item. The file
// replaces a whole document, so a diff cannot show its text: a changed file shows only its
// changed lines. The check compares the blob of the file on the head of the branch with the
// blob of the attached text. That makes the comparison exact for a new file and for a changed
// one. The diff must show the file as added or modified in place.
func CheckConceptFile(d Diff, path, content string, head ConceptFile) []Finding {
	var out []Finding
	red := func(format string, args ...any) {
		out = append(out, Finding{Check: CheckAttachedFile, Severity: SeverityRed, File: path, Message: fmt.Sprintf(format, args...)})
	}
	var f *File
	for i := range d.Files {
		if d.Files[i].Path() == path || d.Files[i].OldPath == path {
			if f != nil {
				red("the diff holds more than one entry for %s", path)
				return out
			}
			f = &d.Files[i]
		}
	}
	switch {
	case f == nil:
		red("the diff does not change the attached file %s", path)
	case f.Status == StatusDeleted, f.Status == StatusRenamed, f.NewPath != path, f.Status == StatusAdded && f.OldPath != "":
		red("the file must be added or changed in place, not deleted, renamed or copied")
	case f.IsLink():
		red("the file is a link")
	case f.Binary:
		red("the file is binary")
	case f.ModeChange:
		red("the file must keep a regular file with mode %s", regularMode)
	case !head.Exists:
		red("the file is not on the branch")
	case head.Mode != regularMode:
		red("the file must be a regular file with mode %s", regularMode)
	case head.Blob != GitBlobSHA(content):
		red("the text of the file differs from the attached text")
	}
	return out
}
