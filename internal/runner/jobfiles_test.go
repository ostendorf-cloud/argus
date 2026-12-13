//go:build unix

package runner

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/knowledge"
)

func TestTheFilesOfAJobAreWrittenBelowTheOutDirectoryBeforeTheSession(t *testing.T) {
	e := newEnv(t, "approve")
	job := e.job(stepReview)
	job.Files = []api.JobFile{
		{Name: "use-a-queue.md", Content: "---\nstatus: accepted\n---\n\n# Use a queue\n"},
		{Name: "use-cron.md", Content: "# Use cron\n"},
	}
	fin := e.runJob(job)
	if fin.Outcome != api.OutcomeSucceeded {
		t.Fatalf("outcome = %s: %s", fin.Outcome, fin.Error)
	}
	seen := e.read(filepath.Join(e.fakeDir, "jobfiles"))
	want := "== use-a-queue.md -rw-r--r--\n---\nstatus: accepted\n---\n\n# Use a queue\n== use-cron.md -rw-r--r--\n# Use cron\n"
	if seen != want {
		t.Fatalf("the session saw\n%q\nwant\n%q", seen, want)
	}
	e.checkClean()
}

func TestTheGeneratedSkillOfTheGlobalRecordsReachesTheSessionInItsSkillsDirectory(t *testing.T) {
	e := newEnv(t, "approve")
	record := knowledge.RenderRecord(knowledge.Record{Number: 2, Slug: "owner-language", Title: "Owner language", Status: knowledge.StatusAccepted,
		Date: "2026-12-08", Context: "Why.", Decision: "What.", Consequences: "Cost."})
	fin := e.runJob(e.knowledgeJob(map[string]string{"decisions/0002-owner-language.md": record}, 1))
	if fin.Outcome != api.OutcomeSucceeded {
		t.Fatalf("outcome = %s: %s", fin.Outcome, fin.Error)
	}
	got := e.read(filepath.Join(e.fakeDir, "pluginfiles"))
	if !strings.Contains(got, "./skills/argus-decisions/SKILL.md\n") || !strings.Contains(got, "./skills/argus-decisions/records/0002-owner-language.md\n") {
		t.Fatalf("the session found %q", got)
	}
	// It is not in the shared configuration directory.
	if _, err := os.Lstat(filepath.Join(e.runner.configDir, "skills")); err == nil {
		t.Fatal("a skill was installed in the shared configuration directory")
	}
}

func TestAJobWithoutFilesMakesNoFilesDirectory(t *testing.T) {
	e := newEnv(t, "approve")
	if fin := e.runJob(e.job(stepReview)); fin.Outcome != api.OutcomeSucceeded {
		t.Fatalf("outcome = %s: %s", fin.Outcome, fin.Error)
	}
	if _, err := os.Stat(filepath.Join(e.fakeDir, "jobfiles")); err == nil {
		t.Fatal("the session found a files directory")
	}
}

func TestAnUnsafeFileOfAJobFailsTheJobBeforeTheSession(t *testing.T) {
	big := strings.Repeat("x", api.MaxJobFile+1)
	many := make([]api.JobFile, api.MaxJobFiles+1)
	for i := range many {
		many[i] = api.JobFile{Name: "f" + strings.Repeat("a", i) + ".md", Content: "x"}
	}
	for name, files := range map[string][]api.JobFile{
		"a path":              {{Name: "../x.md", Content: "x"}},
		"a nested path":       {{Name: "a/b.md", Content: "x"}},
		"an absolute path":    {{Name: "/etc/passwd.md", Content: "x"}},
		"a backslash":         {{Name: "a\\b.md", Content: "x"}},
		"a dot name":          {{Name: ".md", Content: "x"}},
		"a hidden name":       {{Name: ".hidden.md", Content: "x"}},
		"another extension":   {{Name: "x.sh", Content: "x"}},
		"upper case":          {{Name: "X.md", Content: "x"}},
		"no name":             {{Name: "", Content: "x"}},
		"a long name":         {{Name: strings.Repeat("a", 81) + ".md", Content: "x"}},
		"a NUL in the name":   {{Name: "a\x00.md", Content: "x"}},
		"a name used twice":   {{Name: "x.md", Content: "1"}, {Name: "x.md", Content: "2"}},
		"a file over the cap": {{Name: "x.md", Content: big}},
		"too many files":      many,
		"a NUL in the text":   {{Name: "x.md", Content: "a\x00b"}},
		"invalid UTF-8":       {{Name: "x.md", Content: "a\xffb"}},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, "approve")
			job := e.job(stepReview)
			job.Files = files
			fin := e.runJob(job)
			if fin.Outcome != api.OutcomeFailed || !strings.Contains(fin.Error, "job") {
				t.Fatalf("outcome = %s: %s", fin.Outcome, fin.Error)
			}
			if _, err := os.Stat(filepath.Join(e.fakeDir, "prompt")); err == nil {
				t.Fatal("the session started")
			}
		})
	}
}

func TestAFileOfAJobAtTheCapsIsWritten(t *testing.T) {
	files := make([]api.JobFile, api.MaxJobFiles)
	for i := range files {
		files[i] = api.JobFile{Name: "f" + strings.Repeat("a", i) + ".md", Content: strings.Repeat("x", api.MaxJobFile)}
	}
	if err := validateJobFiles(files); err != nil {
		t.Fatal(err)
	}
}

func TestWritingTheFilesOfAJobFollowsNoLinkAndOverwritesNothing(t *testing.T) {
	files := []api.JobFile{{Name: "x.md", Content: "text"}}
	t.Run("a plain directory", func(t *testing.T) {
		out := t.TempDir()
		if err := writeJobFiles(out, files); err != nil {
			t.Fatal(err)
		}
		if b, err := os.ReadFile(filepath.Join(out, "files", "x.md")); err != nil || string(b) != "text" {
			t.Fatalf("file = %q, %v", b, err)
		}
	})
	t.Run("the out directory is a link", func(t *testing.T) {
		target, base := t.TempDir(), t.TempDir()
		out := filepath.Join(base, "out")
		if err := os.Symlink(target, out); err != nil {
			t.Fatal(err)
		}
		if err := writeJobFiles(out, files); err == nil {
			t.Fatal("a link as the out directory was followed")
		}
		if entries, _ := os.ReadDir(target); len(entries) != 0 {
			t.Fatalf("the target of the link holds %d entries", len(entries))
		}
	})
	t.Run("the files directory is a link", func(t *testing.T) {
		out, target := t.TempDir(), t.TempDir()
		if err := os.Symlink(target, filepath.Join(out, "files")); err != nil {
			t.Fatal(err)
		}
		if err := writeJobFiles(out, files); err == nil {
			t.Fatal("a link as the files directory was followed")
		}
		if entries, _ := os.ReadDir(target); len(entries) != 0 {
			t.Fatalf("the target of the link holds %d entries", len(entries))
		}
	})
	t.Run("a file is a link", func(t *testing.T) {
		out, victim := t.TempDir(), filepath.Join(t.TempDir(), "victim")
		if err := os.Mkdir(filepath.Join(out, "files"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(victim, []byte("keep"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(victim, filepath.Join(out, "files", "x.md")); err != nil {
			t.Fatal(err)
		}
		// The directory exists already, so the write stops there.
		if err := writeJobFiles(out, files); err == nil {
			t.Fatal("the write went on in an existing files directory")
		}
		if b, _ := os.ReadFile(victim); string(b) != "keep" {
			t.Fatalf("the file behind the link changed: %q", b)
		}
	})
}
