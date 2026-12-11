// Package knowledge reads and checks the files of a configuration repository: the manifest,
// the global instructions, the skills, the tool settings and the decision records. It
// builds the bundle that a runner installs.
//
// The package is pure. It reads from memory, calls no network and no database, and it
// reads bytes that other people write. Every cap is a constant of limits.go and is checked
// before the data is read into memory where the format allows it.
package knowledge

import "fmt"

// Caps on what a state may hold.
const (
	// MaxSkillsPerState is the largest number of skills in a configuration repository. The
	// global skills and the skills below repositories/ count together.
	MaxSkillsPerState = 200
	// MaxRuleDirs is the largest number of directories below repositories/ in one state.
	MaxRuleDirs = 50
	// MaxRuleInstructions is the largest repositories/<owner>/<name>/AGENTS.md in bytes.
	MaxRuleInstructions = 32 << 10
	// MaxRuleDirSkills is the largest number of skills in one directory below repositories/.
	MaxRuleDirSkills = 50
	// MaxRuleOwner and MaxRuleName are the longest owner and repository name of a directory
	// below repositories/, as GitHub allows them.
	MaxRuleOwner = 39
	MaxRuleName  = 100
	// MaxBundleSkills is the largest number of skills in a bundle: the skills of the state and
	// the skills that Argus generates from the decision records: one for the global records and
	// one for each directory below repositories/.
	MaxBundleSkills = MaxSkillsPerState + 1 + MaxRuleDirs
	// MaxSkillsPerRepository is the largest number of skills that Argus indexes in a target repository.
	MaxSkillsPerRepository = 100
	// MaxSkillFile is the largest SKILL.md in bytes.
	MaxSkillFile = 64 << 10
	// MaxSkillDirFiles is the largest number of files in one skill directory.
	MaxSkillDirFiles = 20
	// MaxSkillDirBytes is the largest total size of one skill directory in bytes.
	MaxSkillDirBytes = 512 << 10
	// MaxSkillDepth is the deepest nesting of a file below its skill directory, counted in path segments.
	MaxSkillDepth = 3
	// MaxInstructions is the largest AGENTS.md in bytes.
	MaxInstructions = 32 << 10
	// WarnInstructionLines is the line count above which AGENTS.md gets a warning.
	WarnInstructionLines = 200
	// MaxSettingsFile is the largest tools/claude/settings.json in bytes.
	MaxSettingsFile = 64 << 10
	// MaxHookFiles is the largest number of files in tools/claude/hooks.
	MaxHookFiles = 10
	// MaxHookFile is the largest hook file in bytes.
	MaxHookFile = 64 << 10
	// MaxRecordFiles is the largest number of decision record files.
	MaxRecordFiles = 500
	// MaxRecordFile is the largest decision record file in bytes.
	MaxRecordFile = 64 << 10
	// MaxManifest is the largest argus.yaml in bytes.
	MaxManifest = 8 << 10
	// MaxOtherToolFile is the largest file below tools/ that Argus stores but does not read.
	MaxOtherToolFile = 64 << 10
	// MaxBundle is the largest bundle in bytes.
	MaxBundle = 4 << 20
)

// Caps on the archive. The archive is the tarball of one commit.
const (
	// MaxTarballCompressed is the largest archive as it is sent, in bytes.
	MaxTarballCompressed = 5 << 20
	// MaxTarballExtracted is the largest archive after decompression, in bytes. It counts
	// headers, padding and the entries that are skipped.
	MaxTarballExtracted = 20 << 20
	// MaxTarballEntries is the largest number of entries in the archive.
	MaxTarballEntries = 3000
	// MaxPathComponent is the longest path component in bytes.
	MaxPathComponent = 255
	// MaxPathBytes is the longest path in bytes.
	MaxPathBytes = 1024
	// MaxPathDepth is the largest number of segments in a path of the archive, the wrapper
	// directory included. It bounds the directories the reader has to track.
	MaxPathDepth = 40
	// MaxProblems is the largest number of problems that a reader collects. Further ones are dropped.
	MaxProblems = 100
)

// Problem is something wrong with a file. A problem with Warning false makes the state invalid.
type Problem struct {
	// Path is the path of the file inside the repository, or empty for a problem of the whole state.
	Path string `json:"path,omitempty"`
	// Line counts from 1, or is 0 when the problem has no line.
	Line int `json:"line,omitempty"`
	// Message is plain English and carries no content of the file beyond a short key name.
	Message string `json:"message"`
	// Warning marks a problem that does not invalidate the state.
	Warning bool `json:"warning,omitempty"`
	// Field names the field of a pipeline definition that the problem belongs to, for example
	// "steps[1].model". It is set by the pipeline parser only and never stored or sent.
	Field string `json:"-"`
}

func (p Problem) String() string {
	switch {
	case p.Path != "" && p.Line > 0:
		return fmt.Sprintf("%s:%d: %s", p.Path, p.Line, p.Message)
	case p.Path != "":
		return fmt.Sprintf("%s: %s", p.Path, p.Message)
	default:
		return p.Message
	}
}

// HasErrors reports whether any problem is not a warning.
func HasErrors(ps []Problem) bool {
	for _, p := range ps {
		if !p.Warning {
			return true
		}
	}
	return false
}

// shortName returns s for the message of a problem when it is a short plain key name,
// otherwise a neutral word. It keeps file content out of messages.
func shortName(s string) string {
	if len(s) == 0 || len(s) > 40 {
		return "(unreadable name)"
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		letter := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
		if !letter && (c < '0' || c > '9') && c != '_' && c != '-' && c != '.' {
			return "(unreadable name)"
		}
	}
	return s
}
