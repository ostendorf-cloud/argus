package runner

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/api"
)

// verifies reports whether the commit carries a good signature of the key.
func (e *env) verifies(t *testing.T, sha, pub string) bool {
	t.Helper()
	signers := filepath.Join(t.TempDir(), "allowed_signers")
	if err := os.WriteFile(signers, []byte(testIdentity.Email+" namespaces=\"git\" "+pub+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("git", "-c", "gpg.format=ssh", "-c", "gpg.ssh.allowedSignersFile="+signers, "verify-commit", sha)
	cmd.Dir = e.remote
	// The host configuration of git has no say in the check.
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	out, err := cmd.CombinedOutput()
	return err == nil && strings.Contains(string(out), `Good "git" signature for `+testIdentity.Email)
}

func TestADeviceOffersEveryKeyOfItsAgent(t *testing.T) {
	requireAgentTools(t)
	_, priv1, pub1 := agentKey(t)
	_, priv2, pub2 := agentKey(t)
	_, priv3, pub3 := agentKey(t)
	sock := startAgent(t, priv1, priv2, priv3)
	t.Setenv("HOME", t.TempDir())
	t.Setenv(AgentSocketEnv, sock)
	t.Setenv(SigningKeyEnv, "")

	state := t.TempDir()
	inv := CollectInventory(context.Background(), "test", "", state)
	if want := []string{pub1, pub2, pub3}; strings.Join(inv.SigningKeys, "\n") != strings.Join(want, "\n") {
		t.Fatalf("keys = %v, want %v", inv.SigningKeys, want)
	}
	// The first key stays in the old field for servers of protocol 1, and no comment goes out.
	if inv.SigningKey != pub1 {
		t.Fatalf("signing_key = %q, want %q", inv.SigningKey, pub1)
	}
	for _, k := range inv.SigningKeys {
		if len(strings.Fields(k)) != 2 {
			t.Errorf("key %q has a comment", k)
		}
	}
	if c := signingCheck(state); !c.OK || c.Version != "ssh-ed25519 (agent, 3 keys)" {
		t.Fatalf("check = %+v", c)
	}

	// ARGUS_SIGNING_KEY limits the offer to that key.
	t.Setenv(SigningKeyEnv, pub2+" a comment")
	inv = CollectInventory(context.Background(), "test", "", state)
	if len(inv.SigningKeys) != 1 || inv.SigningKeys[0] != pub2 || inv.SigningKey != pub2 {
		t.Fatalf("limited offer = %v, %q", inv.SigningKeys, inv.SigningKey)
	}
}

func TestADeviceOffersAtMostTwentyKeys(t *testing.T) {
	requireAgentTools(t)
	var keys []string
	for range api.MaxSigningKeys + 3 {
		_, priv, _ := agentKey(t)
		keys = append(keys, priv)
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv(AgentSocketEnv, startAgent(t, keys...))
	t.Setenv(SigningKeyEnv, "")
	got, err := SigningKeys(t.TempDir())
	if err != nil || len(got) != api.MaxSigningKeys {
		t.Fatalf("keys = %d, err = %v", len(got), err)
	}
}

func TestAGeneratedKeyAndAKeyFileOfferOneKey(t *testing.T) {
	e := newEnv(t, "commit")
	got, err := SigningKeys(e.state)
	if err != nil || len(got) != 1 {
		t.Fatalf("generated key: %v, %v", got, err)
	}
	inv := CollectInventory(context.Background(), "test", "", e.state)
	if len(inv.SigningKeys) != 1 || inv.SigningKey == "" || !strings.HasPrefix(inv.SigningKey, inv.SigningKeys[0]) {
		t.Fatalf("inventory = %v, %q", inv.SigningKeys, inv.SigningKey)
	}
}

func TestAJobSignsWithTheKeyItNames(t *testing.T) {
	requireAgentTools(t)
	for _, tc := range []struct {
		name  string
		named int // index of the key the job names, -1 for none
		want  int // index of the key that must sign
	}{
		{"the second key", 1, 1},
		{"the first key", 0, 0},
		{"the third key", 2, 2},
		{"no key named: the first of the device", -1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, "commit")
			var privs, pubs []string
			for range 3 {
				_, priv, pub := agentKey(t)
				privs, pubs = append(privs, priv), append(pubs, pub)
			}
			t.Setenv("HOME", t.TempDir())
			t.Setenv(AgentSocketEnv, startAgent(t, privs...))
			t.Setenv(SigningKeyEnv, "")

			job := e.job(stepImplement)
			if tc.named >= 0 {
				job.SigningKey = pubs[tc.named]
			}
			fin := e.runJob(job)
			if fin.Outcome != api.OutcomeSucceeded {
				t.Fatalf("finish = %+v", fin)
			}
			for i, pub := range pubs {
				if got := e.verifies(t, fin.HeadSHA, pub); got != (i == tc.want) {
					t.Errorf("key %d verifies = %v, want %v", i, got, i == tc.want)
				}
			}
		})
	}
}

func TestAJobFailsBeforeTheSessionWhenTheDeviceDoesNotOfferItsKey(t *testing.T) {
	requireAgentTools(t)
	_, priv, _ := agentKey(t)
	_, _, stranger := agentKey(t)
	for name, setup := range map[string]func(t *testing.T){
		"agent": func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			t.Setenv(AgentSocketEnv, startAgent(t, priv))
		},
		"generated key": func(t *testing.T) {},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, "commit")
			setup(t)
			job := e.job(stepImplement)
			job.SigningKey = stranger
			fin := e.runJob(job)
			if fin.Outcome != api.OutcomeFailed || !strings.Contains(fin.Error, "does not offer the signing key") ||
				!strings.Contains(fin.Error, "SHA256:") {
				t.Fatalf("finish = %+v", fin)
			}
			// It failed before a session spent anything, and nothing was pushed.
			if _, err := os.Stat(filepath.Join(e.fakeDir, "prompt")); err == nil {
				t.Fatal("a session ran")
			}
			if e.remoteHas("argus/wi-1") {
				t.Fatal("the branch was pushed")
			}
		})
	}
}

func TestAJobKeyThatIsNoKeyLineIsRefused(t *testing.T) {
	e := newEnv(t, "commit")
	for name, bad := range map[string]string{
		"with a comment": "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl me@host",
		"text":           "not a key",
	} {
		job := e.job(stepImplement)
		job.SigningKey = bad
		if fin := e.runJob(job); fin.Outcome != api.OutcomeFailed || !strings.Contains(fin.Error, "signing key") {
			t.Errorf("%s: finish = %+v", name, fin)
		}
	}
}
