//go:build unix

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// makeCache creates a build cache of a repository with one file of the given size.
func makeCache(t *testing.T, state, name string, size int) {
	t.Helper()
	dir := filepath.Join(state, "cache", name, "go-build")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "blob"), make([]byte, size), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestCacheListAndClear(t *testing.T) {
	state := filepath.Join(t.TempDir(), "argus")
	t.Setenv("ARGUS_HOME", state)

	if code, stdout, _ := invoke("argus-runner", "cache", "list"); code != 0 || !strings.Contains(stdout, "No build caches") {
		t.Fatalf("empty list: code %d, stdout %q", code, stdout)
	}
	if code, stdout, _ := invoke("argus-runner", "cache", "clear", "--all"); code != 0 || !strings.Contains(stdout, "nothing to clear") {
		t.Fatalf("clear without caches: code %d, stdout %q", code, stdout)
	}

	makeCache(t, state, "acme+widget", 2048)
	makeCache(t, state, "acme+other", 1024)
	code, stdout, _ := invoke("argus-runner", "cache", "list")
	if code != 0 || !strings.Contains(stdout, "acme/widget") || !strings.Contains(stdout, "2.0 KiB") || !strings.Contains(stdout, "total") || !strings.Contains(stdout, "3.0 KiB") {
		t.Fatalf("list: code %d, stdout:\n%s", code, stdout)
	}

	// One repository, then the rest.
	if code, stdout, _ := invoke("argus-runner", "cache", "clear", "acme/widget"); code != 0 || !strings.Contains(stdout, "cleared acme/widget, 2.0 KiB") {
		t.Fatalf("clear one: code %d, stdout %q", code, stdout)
	}
	if _, err := os.Stat(filepath.Join(state, "cache", "acme+widget")); err == nil {
		t.Fatal("the cache is still there")
	}
	if _, err := os.Stat(filepath.Join(state, "cache", "acme+other")); err != nil {
		t.Fatal("clear of one repository removed another")
	}
	if code, _, _ := invoke("argus-runner", "cache", "clear", "--all"); code != 0 {
		t.Fatalf("clear all: code %d", code)
	}

	// Wrong calls.
	for _, args := range [][]string{{"cache", "clear"}, {"cache", "clear", "--all", "acme/widget"}, {"cache", "clear", "../x/y"}, {"cache", "nope"}} {
		if code, _, _ := invoke(append([]string{"argus-runner"}, args...)...); code == 0 {
			t.Errorf("%v: code 0, want a failure", args)
		}
	}
}

func TestDoctorShowsTheBuildCaches(t *testing.T) {
	state := filepath.Join(t.TempDir(), "argus")
	t.Setenv("ARGUS_HOME", state)
	t.Setenv("PATH", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	makeCache(t, state, "acme+widget", 1024)
	_, stdout, _ := invoke("argus-runner", "doctor")
	want := "Build caches: " + filepath.Join(state, "cache") + ", 1 repositories, 1.0 KiB"
	if !strings.Contains(stdout, want) {
		t.Fatalf("doctor output lacks %q:\n%s", want, stdout)
	}
}

func TestRunRejectsAnInvalidCacheLimit(t *testing.T) {
	t.Setenv("ARGUS_HOME", filepath.Join(t.TempDir(), "argus"))
	t.Setenv("ARGUS_LOG_FORMAT", "")
	t.Setenv("ARGUS_LOG_LEVEL", "")
	t.Setenv("ARGUS_CACHE_LIMIT", "lots")
	if code, _, stderr := invoke("argus-runner", "run"); code != 1 || !strings.Contains(stderr, "lots") || !strings.Contains(stderr, "cache limit") {
		t.Fatalf("env: code %d, stderr %q", code, stderr)
	}
	t.Setenv("ARGUS_CACHE_LIMIT", "")
	if code, _, stderr := invoke("argus-runner", "run", "--cache-limit", "-3"); code != 1 || !strings.Contains(stderr, "cache limit") {
		t.Fatalf("flag: code %d, stderr %q", code, stderr)
	}
}

func TestEnvironmentHelpNamesTheCacheLimit(t *testing.T) {
	if _, stdout, _ := invoke("argus-runner", "help", "environment"); !strings.Contains(stdout, "ARGUS_CACHE_LIMIT") {
		t.Fatalf("help environment lacks ARGUS_CACHE_LIMIT:\n%s", stdout)
	}
}
