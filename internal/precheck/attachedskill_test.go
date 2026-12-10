package precheck

import (
	"strings"
	"testing"
)

const skillContent = "---\nname: passkey-login\ndescription: Add passkey login.\n---\n\nSteps.\n"

func skillAttached() Attached {
	return Attached{Target: "skills/passkey-login", File: "SKILL.md", Content: skillContent}
}

func TestAnAttachedSkillThatTheDiffAddsUnchangedPasses(t *testing.T) {
	d := mustParse(t, addedDiff("skills/passkey-login/SKILL.md", "100644", skillContent))
	if got := CheckAttached(d, []Attached{skillAttached()}, nil); len(got) != 0 {
		t.Fatalf("findings: %s", messages(got))
	}
}

func TestAnAttachedSkillIsComparedByteForByte(t *testing.T) {
	d := mustParse(t, addedDiff("skills/passkey-login/SKILL.md", "100644", strings.Replace(skillContent, "Steps.", "Other steps.", 1)))
	got := messages(CheckAttached(d, []Attached{skillAttached()}, nil))
	if !strings.Contains(got, "differs from the attached text") {
		t.Fatalf("findings: %s", got)
	}
}

func TestAnAttachedSkillMustBeAtItsPathAndNoOtherFileMayJoinIt(t *testing.T) {
	// Another name for the skill is not the attached file.
	other := mustParse(t, addedDiff("skills/other/SKILL.md", "100644", skillContent))
	if got := messages(CheckAttached(other, []Attached{skillAttached()}, nil)); !strings.Contains(got, "does not add the attached file skills/passkey-login/SKILL.md") {
		t.Fatalf("findings: %s", got)
	}
	// A second file in the directory of the skill is a finding.
	two := mustParse(t, addedDiff("skills/passkey-login/SKILL.md", "100644", skillContent)+addedDiff("skills/passkey-login/extra.sh", "100644", "echo hi\n"))
	if got := messages(CheckAttached(two, []Attached{skillAttached()}, nil)); !strings.Contains(got, "skills/passkey-login/extra.sh") {
		t.Fatalf("findings: %s", got)
	}
	// A file outside the directory is not this check's business.
	outside := mustParse(t, addedDiff("skills/passkey-login/SKILL.md", "100644", skillContent)+addedDiff("README.md", "100644", "hi\n"))
	if got := CheckAttached(outside, []Attached{skillAttached()}, nil); len(got) != 0 {
		t.Fatalf("findings: %s", messages(got))
	}
}
