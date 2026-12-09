package server

import (
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/ghoauth"
	"github.com/ostendorf-cloud/argus/internal/github"
	"github.com/ostendorf-cloud/argus/internal/sshkey"
)

const (
	keyWork  = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl"
	keyOther = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIGuBIlYk1aJYe9WRXAHxFYFNWRlr0YpzZ8pTzWWhRfT0"
)

var workIdentity = api.GitIdentity{Name: "Ada Work", Email: "ada@work.example"}

// commitOf is a commit that keeps every rule for the identity.
func commitOf(sha string, id api.GitIdentity) github.Commit {
	c := goodCommit(sha)
	c.Message = "feat: named sum\n\nSigned-off-by: " + id.Name + " <" + id.Email + ">"
	c.AuthorName, c.AuthorEmail, c.CommitterName, c.CommitterEmail = id.Name, id.Email, id.Name, id.Email
	return c
}

// addProfile creates the profile Work of the owner and returns its id.
func (e *env) addProfile(label string, id api.GitIdentity, key string) string {
	e.t.Helper()
	var p api.Profile
	e.must(http.StatusOK, http.MethodPost, "/api/v1/profile/identities",
		api.IdentityProfileInput{Label: label, GitName: id.Name, GitEmail: id.Email, SigningKey: key}, &p)
	for _, entry := range p.Profiles {
		if entry.Label == label {
			return entry.ID
		}
	}
	e.t.Fatalf("the profile %q is not in %+v", label, p.Profiles)
	return ""
}

// useProfile gives the repository acme/app the profile.
func (e *env) useProfile(profileID string) api.Repository {
	e.t.Helper()
	var repo api.Repository
	e.must(http.StatusOK, http.MethodPatch, "/api/v1/repositories/"+e.repo().ID, api.RepositoryPatch{ProfileID: &profileID}, &repo)
	return repo
}

// pollWith polls as a runner that offers the keys and returns the job, if any.
func (e *env) pollWith(d device, keys ...string) *api.Job {
	e.t.Helper()
	var resp api.PollResponse
	inv := api.Inventory{Protocol: api.ProtocolVersion, OS: "darwin", CPUCores: 8, SigningKeys: keys}
	if len(keys) > 0 {
		inv.SigningKey = keys[0]
	}
	if status := e.runner(d, "/runner/v1/poll", api.PollRequest{Inventory: inv}, &resp); status != http.StatusOK {
		e.t.Fatalf("poll = %d", status)
	}
	return resp.Job
}

func (e *env) profiles() []api.IdentityProfile {
	e.t.Helper()
	var p api.Profile
	e.must(http.StatusOK, http.MethodGet, "/api/v1/profile", nil, &p)
	return p.Profiles
}

func TestTheOldProfileIsTheDefaultAndTheDefaultCannotBeDeleted(t *testing.T) {
	e := newEnv(t)
	list := e.profiles()
	if len(list) != 1 || !list[0].Default || list[0].GitEmail != testIdentity.Email || list[0].SigningKey != "" {
		t.Fatalf("profiles = %+v", list)
	}
	e.must(http.StatusConflict, http.MethodDelete, "/api/v1/profile/identities/"+list[0].ID, nil, nil)
	work := e.addProfile("Work", workIdentity, keyWork)
	// A second default is impossible: making Work the default takes the mark from the old one.
	var p api.Profile
	e.must(http.StatusOK, http.MethodPost, "/api/v1/profile/identities/"+work+"/default", nil, &p)
	defaults := 0
	for _, entry := range p.Profiles {
		if entry.Default {
			defaults++
			if entry.ID != work {
				t.Fatalf("the default is %+v", entry)
			}
		}
	}
	if defaults != 1 || p.GitEmail != workIdentity.Email || p.Profiles[0].ID != work {
		t.Fatalf("profile after the change = %+v", p)
	}
	e.must(http.StatusConflict, http.MethodDelete, "/api/v1/profile/identities/"+work, nil, nil)
	e.must(http.StatusOK, http.MethodDelete, "/api/v1/profile/identities/"+list[0].ID, nil, nil)
	e.must(http.StatusNotFound, http.MethodDelete, "/api/v1/profile/identities/"+list[0].ID, nil, nil)
}

func TestProfileInputIsChecked(t *testing.T) {
	e := newEnv(t)
	good := api.IdentityProfileInput{Label: "Work", GitName: "Ada Work", GitEmail: "ada@work.example", SigningKey: keyWork + " comment@host"}
	var p api.Profile
	e.must(http.StatusOK, http.MethodPost, "/api/v1/profile/identities", good, &p)
	// The comment of the key is not stored.
	if got := p.Profiles[len(p.Profiles)-1]; got.SigningKey != keyWork || got.Fingerprint != sshkey.Fingerprint(keyWork) || !strings.HasPrefix(got.Fingerprint, "SHA256:") {
		t.Fatalf("stored profile = %+v", got)
	}
	for name, mutate := range map[string]func(*api.IdentityProfileInput){
		"label in use":         func(in *api.IdentityProfileInput) { in.Label = "work" },
		"empty label":          func(in *api.IdentityProfileInput) { in.Label = " " },
		"long label":           func(in *api.IdentityProfileInput) { in.Label = strings.Repeat("l", 65) },
		"control in the label": func(in *api.IdentityProfileInput) { in.Label = "a\nb" },
		"no name":              func(in *api.IdentityProfileInput) { in.Label, in.GitName = "n1", "" },
		"bad email":            func(in *api.IdentityProfileInput) { in.Label, in.GitEmail = "n2", "example.com" },
		"line break in name":   func(in *api.IdentityProfileInput) { in.Label, in.GitName = "n3", "Ada\nSigned-off-by: X <x@y.z>" },
		"key is no key":        func(in *api.IdentityProfileInput) { in.Label, in.SigningKey = "n4", "not a key" },
		"private key block": func(in *api.IdentityProfileInput) {
			in.Label, in.SigningKey = "n5", "-----BEGIN OPENSSH PRIVATE KEY-----"
		},
		"two lines of keys":     func(in *api.IdentityProfileInput) { in.Label, in.SigningKey = "n6", keyWork+"\n"+keyOther },
		"key of the wrong type": func(in *api.IdentityProfileInput) { in.Label, in.SigningKey = "n7", "rsa AAAA" },
	} {
		in := good
		mutate(&in)
		status := e.call(e.owner, http.MethodPost, "/api/v1/profile/identities", in, nil, func(r *http.Request, _ []byte) { r.Header.Set("X-Argus-CSRF", "1") })
		want := http.StatusBadRequest
		if name == "label in use" {
			want = http.StatusConflict
		}
		if status != want {
			t.Errorf("%s: status %d, want %d", name, status, want)
		}
	}
	// A refused request changed nothing.
	if got := e.profiles(); len(got) != 2 {
		t.Fatalf("profiles = %+v", got)
	}
}

func TestSetupNeedsOnlyTheDefaultProfile(t *testing.T) {
	e := newEnv(t)
	m := e.newMember("gate")
	m.must(http.StatusOK, http.MethodPut, "/api/v1/profile/token", api.TokenUpload{Token: "ghp_fake_gate"}, nil)
	var me api.Me
	m.must(http.StatusOK, http.MethodGet, "/api/v1/me", nil, &me)
	if me.SetupComplete {
		t.Fatal("the setup is complete with an empty default profile")
	}
	// A repository cannot be added yet, although another profile could be complete.
	m.must(http.StatusOK, http.MethodPost, "/api/v1/profile/identities", api.IdentityProfileInput{Label: "Work", GitName: "Ada", GitEmail: "ada@work.example"}, nil)
	if status := m.api(http.MethodPost, "/api/v1/repositories", api.NewRepository{Name: "acme/gate"}, nil); status != http.StatusConflict {
		t.Fatalf("add a repository: %d", status)
	}
	m.must(http.StatusOK, http.MethodPut, "/api/v1/profile", api.ProfileUpdate{GitName: "Ada", GitEmail: "ada@example.com"}, nil)
	m.must(http.StatusOK, http.MethodGet, "/api/v1/me", nil, &me)
	if !me.SetupComplete {
		t.Fatal("the setup is not complete with a complete default profile")
	}
}

func TestEveryRepositoryHasAProfileAndItFallsBackToTheDefault(t *testing.T) {
	e := newEnv(t)
	def := e.profiles()[0]
	work := e.addProfile("Work", workIdentity, "")
	// Without a choice the default profile is shown.
	var repo api.Repository
	e.must(http.StatusOK, http.MethodPost, "/api/v1/repositories", api.NewRepository{Name: "acme/app"}, &repo)
	if repo.ProfileID != def.ID || repo.ProfileLabel != def.Label {
		t.Fatalf("repository = %+v", repo)
	}
	// A repository can be added with a profile.
	var second api.Repository
	e.must(http.StatusOK, http.MethodPost, "/api/v1/repositories", api.NewRepository{Name: "acme/work", ProfileID: work}, &second)
	if second.ProfileID != work || second.ProfileLabel != "Work" {
		t.Fatalf("repository with a profile = %+v", second)
	}
	// An unknown profile is refused, and the repository is not added.
	if status := e.call(e.owner, http.MethodPost, "/api/v1/repositories", api.NewRepository{Name: "acme/bad", ProfileID: "nope"}, nil,
		func(r *http.Request, _ []byte) { r.Header.Set("X-Argus-CSRF", "1") }); status != http.StatusBadRequest {
		t.Fatalf("unknown profile: %d", status)
	}
	// The profile changes later, and the delete sends the repository back to the default.
	e.useProfile(work)
	var repos []api.Repository
	e.must(http.StatusOK, http.MethodGet, "/api/v1/repositories", nil, &repos)
	for _, r := range repos {
		if r.ProfileID != work {
			t.Fatalf("repository %s has the profile %s", r.Name, r.ProfileID)
		}
	}
	for _, entry := range e.profiles() {
		if entry.ID == work && entry.Repositories != 2 {
			t.Fatalf("profile %+v is used by %d repositories", entry, entry.Repositories)
		}
	}
	e.must(http.StatusOK, http.MethodDelete, "/api/v1/profile/identities/"+work, nil, nil)
	e.must(http.StatusOK, http.MethodGet, "/api/v1/repositories", nil, &repos)
	for _, r := range repos {
		if r.ProfileID != def.ID {
			t.Fatalf("repository %s did not fall back to the default: %+v", r.Name, r)
		}
	}
	// A profile of another user is no profile of this one.
	other := e.newMember("other")
	other.setup("Bob", "bob@example.com", "ghp_fake_bob")
	var otherRepo api.Repository
	other.must(http.StatusOK, http.MethodPost, "/api/v1/repositories", api.NewRepository{Name: "acme/bob"}, &otherRepo)
	if status := other.api(http.MethodPatch, "/api/v1/repositories/"+otherRepo.ID, api.RepositoryPatch{ProfileID: &def.ID}, nil); status != http.StatusBadRequest {
		t.Fatalf("a profile of another user: %d", status)
	}
}

func TestTheJobCarriesTheIdentityAndTheKeyOfTheProfileOfItsRepository(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	e.newItem("Default profile")
	job := e.job(dev)
	if job.Identity != testIdentity || job.SigningKey != "" {
		t.Fatalf("job = %+v, want the default identity and no key", job)
	}
	e.must(http.StatusOK, http.MethodPost, "/api/v1/work-items/"+job.WorkItemID+"/cancel", nil, nil)

	work := e.addProfile("Work", workIdentity, keyWork)
	e.useProfile(work)
	e.newItem("Work profile")
	// The first device is busy with the cancelled run. Another one takes the new item.
	got := e.pollWith(e.enrol("second"), keyOther, keyWork)
	if got == nil {
		t.Fatal("the device offers the key and got no job")
	}
	if got.Identity != workIdentity || got.SigningKey != keyWork {
		t.Fatalf("job identity %+v, key %q", got.Identity, got.SigningKey)
	}
}

func TestAWorkItemGoesOnlyToADeviceThatOffersTheKeyOfItsProfile(t *testing.T) {
	e := newEnv(t)
	plain, keyed := e.enrol("plain"), e.enrol("keyed")
	e.useProfile(e.addProfile("Work", workIdentity, keyWork))
	item := e.newItem("Needs the key")

	// No device offers the key: the item waits and says why, and nothing is tried again.
	if job := e.pollWith(plain, keyOther); job != nil {
		t.Fatalf("a device without the key got %+v", job)
	}
	for range 3 {
		e.tick()
		if job := e.pollWith(plain); job != nil {
			t.Fatalf("a device without any key got %+v", job)
		}
	}
	d := e.state(item.ID, "ready", "implement")
	if d.Attempts != 0 || len(d.Runs) != 0 {
		t.Fatalf("a waiting item was tried: attempts %d, runs %d", d.Attempts, len(d.Runs))
	}
	if d.WaitMsg == nil || d.WaitMsg.Key != "wait.noKeyDevice" || d.WaitMsg.Params["profile"] != "Work" ||
		d.WaitMsg.Params["fingerprint"] != sshkey.Fingerprint(keyWork) {
		t.Fatalf("wait message = %+v", d.WaitMsg)
	}
	var list []api.WorkItem
	e.must(http.StatusOK, http.MethodGet, "/api/v1/work-items", nil, &list)
	if len(list) != 1 || list[0].WaitMsg == nil {
		t.Fatalf("the list does not say why the item waits: %+v", list)
	}

	// The device that offers the key takes it, and the reason is gone.
	job := e.pollWith(keyed, keyOther, keyWork)
	if job == nil || job.WorkItemID != item.ID || job.SigningKey != keyWork {
		t.Fatalf("job = %+v", job)
	}
	if d := e.detail(item.ID); d.WaitMsg != nil {
		t.Fatalf("a running item still has a wait message: %+v", d.WaitMsg)
	}
}

// A profile that changes between the decision of the scheduler and the build of the job must
// not give a job that names a key the device was never checked for.
func TestAProfileChangeDuringTheAssignmentHandsOutNothing(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	work := e.addProfile("Work", workIdentity, keyWork)
	e.useProfile(work)
	item := e.newItem("Racing")
	wsID := e.store.WorkspaceID()
	mem := e.srv.memoryOf(wsID)
	// The owner moves the profile to another key after the scheduler picked this device.
	mem.afterAssign = func() {
		mem.afterAssign = nil
		e.must(http.StatusOK, http.MethodPut, "/api/v1/profile/identities/"+work,
			api.IdentityProfileInput{Label: "Work", GitName: workIdentity.Name, GitEmail: workIdentity.Email, SigningKey: keyOther}, nil)
	}
	if job := e.pollWith(dev, keyWork); job != nil {
		t.Fatalf("a job came out of a stale decision: %+v", job)
	}
	d := e.state(item.ID, "ready", "implement")
	if len(d.Runs) != 0 || d.Attempts != 0 {
		t.Fatalf("the assignment was not released: runs %d, attempts %d", len(d.Runs), d.Attempts)
	}
	// The next poll decides again: the device offers the old key only, so the item waits.
	if job := e.pollWith(dev, keyWork); job != nil {
		t.Fatalf("a device without the new key got %+v", job)
	}
	if d := e.detail(item.ID); d.WaitMsg == nil {
		t.Fatal("the item does not say that it waits for the new key")
	}
	// A device that offers the new key takes it, and the job names that key.
	job := e.pollWith(e.enrol("other"), keyOther)
	if job == nil || job.SigningKey != keyOther {
		t.Fatalf("job = %+v", job)
	}
}

func TestARunnerOfProtocolOneNeverGetsAJobItCannotSignCorrectly(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("legacy")
	e.useProfile(e.addProfile("Work", workIdentity, keyWork))
	e.newItem("Legacy with two keys")
	// A runner of protocol 1 with two keys would sign with the one it likes. It gets nothing.
	var resp api.PollResponse
	req := api.PollRequest{Inventory: api.Inventory{Protocol: 1, OS: "darwin", SigningKeys: []string{keyOther, keyWork}}}
	if status := e.runner(dev, "/runner/v1/poll", req, &resp); status != http.StatusOK || resp.Job != nil {
		t.Fatalf("poll = %d, job = %+v", status, resp.Job)
	}
	// With its single key it gets the job.
	req = api.PollRequest{Inventory: api.Inventory{Protocol: 1, OS: "darwin", SigningKey: keyWork}}
	if status := e.runner(dev, "/runner/v1/poll", req, &resp); status != http.StatusOK || resp.Job == nil || resp.Job.SigningKey != keyWork {
		t.Fatalf("poll = %d, job = %+v", status, resp.Job)
	}
}

func TestAPlanStepNeedsNoKey(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("plain")
	e.useProfile(e.addProfile("Work", workIdentity, keyWork))
	item := e.newIdea("An idea", "Make it better.")
	// The plan signs nothing: no wait message, and any device takes it, without a key in the job.
	if d := e.detail(item.ID); d.WaitMsg != nil {
		t.Fatalf("a plan step waits for a key: %+v", d.WaitMsg)
	}
	job := e.pollWith(dev)
	if job == nil || job.Step != "plan" || job.SigningKey != "" {
		t.Fatalf("job = %+v", job)
	}
}

func TestARevokedDeviceDoesNotCountAsAnOfferOfTheKey(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("old")
	e.useProfile(e.addProfile("Work", workIdentity, keyWork))
	// The device offered the key once, then it was revoked.
	e.pollWith(dev, keyWork)
	e.must(http.StatusOK, http.MethodPost, "/api/v1/devices/"+dev.id+"/revoke", nil, nil)
	item := e.newItem("Needs the key")
	if d := e.detail(item.ID); d.WaitMsg == nil {
		t.Fatal("the item does not wait although only a revoked device offers the key")
	}
}

func TestARunnerOfProtocolOneOffersItsOneKey(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("legacy")
	e.useProfile(e.addProfile("Work", workIdentity, keyWork))
	e.newItem("Legacy runner")
	// A runner of protocol 1 sends only signing_key, with the comment it always had.
	var resp api.PollResponse
	req := api.PollRequest{Inventory: api.Inventory{Protocol: 1, OS: "darwin", SigningKey: keyWork + " argus-runner"}}
	if status := e.runner(dev, "/runner/v1/poll", req, &resp); status != http.StatusOK || resp.Job == nil {
		t.Fatalf("poll = %d, job = %+v", status, resp.Job)
	}
	if resp.Job.SigningKey != keyWork {
		t.Fatalf("job key = %q", resp.Job.SigningKey)
	}
}

func TestADeviceReportsAtMostTwentyDifferentKeys(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("many")
	var keys []string
	for i := range 30 {
		// Distinct valid keys: the base64 part differs.
		keys = append(keys, "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAA"+strings.Repeat(string(rune('A'+i%26)), 20)+strings.Repeat(string(rune('a'+i/26)), 20))
	}
	keys = append(keys, keys[0], "not a key", keys[0]+" comment")
	e.pollWith(dev, keys...)
	var devices []api.Device
	e.must(http.StatusOK, http.MethodGet, "/api/v1/devices", nil, &devices)
	if got := len(devices[0].Keys); got != api.MaxSigningKeys {
		t.Fatalf("the device card lists %d keys, want %d", got, api.MaxSigningKeys)
	}
	if got := len(devices[0].Inventory.SigningKeys); got != api.MaxSigningKeys {
		t.Fatalf("the inventory holds %d keys", got)
	}
	for _, k := range devices[0].Keys {
		if strings.Contains(k.Key, "comment") || k.Fingerprint == "" {
			t.Fatalf("key %+v", k)
		}
	}
}

func TestThePreCheckUsesTheProfileOfTheRepository(t *testing.T) {
	// A commit of the default identity in a repository of the profile Work is a finding.
	e := newEnv(t)
	dev := e.enrol("mac")
	e.useProfile(e.addProfile("Work", workIdentity, ""))
	item := e.newItem("Work commits")
	job := e.job(dev)
	if job.Identity != workIdentity {
		t.Fatalf("job identity = %+v", job.Identity)
	}
	e.implemented(dev, job, sha1)
	e.gh.setCI(sha1, github.CIResult{State: github.CIGreen})
	e.gh.commits = []github.Commit{goodCommit(sha1)} // author, committer and sign-off of the default profile
	e.ticks(2)
	d := e.state(item.ID, "ready", "rework")
	for _, want := range []string{`author email "ada@example.com", not "ada@work.example"`, `Signed-off-by: Ada Work <ada@work.example>`} {
		if !strings.Contains(d.Feedback, want) {
			t.Errorf("feedback lacks %q:\n%s", want, d.Feedback)
		}
	}

	// The same repository accepts a commit of the profile.
	e2 := newEnv(t)
	dev2 := e2.enrol("mac")
	e2.useProfile(e2.addProfile("Work", workIdentity, ""))
	item2 := e2.newItem("Work commits")
	e2.implemented(dev2, e2.job(dev2), sha1)
	e2.gh.setCI(sha1, github.CIResult{State: github.CIGreen})
	e2.gh.commits = []github.Commit{commitOf(sha1, workIdentity)}
	e2.ticks(2)
	e2.state(item2.ID, "ready", "review")
}

func TestTheSquashCommitCarriesTheSignOffOfTheProfile(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	e.useProfile(e.addProfile("Work", workIdentity, ""))
	item := e.newItem("Merge me")
	e.implemented(dev, e.job(dev), sha1)
	e.gh.setCI(sha1, github.CIResult{State: github.CIGreen})
	e.gh.commits = []github.Commit{commitOf(sha1, workIdentity)}
	e.ticks(2)
	e.state(item.ID, "ready", "review")
	e.finish(dev, e.job(dev), api.FinishRequest{Outcome: api.OutcomeSucceeded, HeadSHA: sha1, Result: api.RunResult{Verdict: "approve"}})
	e.ticks(4)
	e.state(item.ID, "done", "merge")
	message := e.gh.squash[1]
	if !strings.HasSuffix(message, "Signed-off-by: Ada Work <ada@work.example>") || strings.Contains(message, "ada@example.com") {
		t.Fatalf("squash message = %q", message)
	}
}

// enrolWith enrols a device with the enrolment token of a member.
func enrolWith(e *env, token, name string) device {
	e.t.Helper()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		e.t.Fatal(err)
	}
	var resp api.EnrolResponse
	if status := e.call(e.anon, http.MethodPost, "/runner/v1/enrol",
		api.EnrolRequest{Token: token, Name: name, PublicKey: pub, Inventory: api.Inventory{Protocol: api.ProtocolVersion, OS: "darwin"}}, &resp, nil); status != http.StatusOK {
		e.t.Fatalf("enrol = %d", status)
	}
	return device{id: resp.DeviceID, key: key}
}

// ---- profiles of a user who signed in with GitHub -----------------------------------

func TestAGitHubUserSavesProfilesOnlyWithAVerifiedEmail(t *testing.T) {
	e := newEnv(t)
	m := e.newGitHubMember()
	var p api.Profile
	// The name is free text, the email is one of the verified addresses.
	m.must(http.StatusOK, http.MethodPost, "/api/v1/profile/identities",
		api.IdentityProfileInput{Label: "Work", GitName: "Grace at Work", GitEmail: "GRACE@example.com"}, &p)
	var work api.IdentityProfile
	for _, entry := range p.Profiles {
		if entry.Label == "Work" {
			work = entry
		}
	}
	if work.GitName != "Grace at Work" || work.GitEmail != "grace@example.com" {
		t.Fatalf("work profile = %+v", work)
	}
	for name, email := range map[string]string{"foreign": "eve@example.com", "empty": "", "unverified": "grace@unverified.example"} {
		in := api.IdentityProfileInput{Label: "Other " + name, GitName: "Grace", GitEmail: email}
		if status := m.api(http.MethodPost, "/api/v1/profile/identities", in, nil); status != http.StatusBadRequest {
			t.Errorf("%s email: status %d, want 400", name, status)
		}
		if status := m.api(http.MethodPut, "/api/v1/profile/identities/"+work.ID, in, nil); status != http.StatusBadRequest {
			t.Errorf("%s email on an update: status %d, want 400", name, status)
		}
	}
	// The check is made when the profile is saved: an address the account lost is refused then.
	e.inspectMu.Lock()
	e.accountEmails = []ghoauth.Email{ghNoreply}
	e.inspectMu.Unlock()
	if status := m.api(http.MethodPut, "/api/v1/profile/identities/"+work.ID,
		api.IdentityProfileInput{Label: "Work", GitName: "Grace", GitEmail: ghPrimary.Email}, nil); status != http.StatusBadRequest {
		t.Fatalf("an address the account lost: %d", status)
	}
	// GitHub does not answer: nothing is saved.
	e.inspectMu.Lock()
	e.accountEmailsErr = errBoom
	e.inspectMu.Unlock()
	if status := m.api(http.MethodPost, "/api/v1/profile/identities",
		api.IdentityProfileInput{Label: "Late", GitName: "Grace", GitEmail: ghNoreply.Email}, nil); status != http.StatusBadGateway {
		t.Fatalf("GitHub down: %d", status)
	}
	m.must(http.StatusOK, http.MethodGet, "/api/v1/profile", nil, &p)
	if len(p.Profiles) != 2 {
		t.Fatalf("profiles = %+v", p.Profiles)
	}
}

func TestOIDCAndOwnerUsersTypeNameAndEmailFreely(t *testing.T) {
	e := newEnv(t)
	m := e.newMember("oidc")
	e.inspectMu.Lock()
	e.accountEmails = nil // nothing is looked up for them
	e.inspectMu.Unlock()
	m.must(http.StatusOK, http.MethodPost, "/api/v1/profile/identities",
		api.IdentityProfileInput{Label: "Any", GitName: "Anyone", GitEmail: "anyone@nowhere.example"}, nil)
	e.addProfile("Owner free", api.GitIdentity{Name: "Anyone", Email: "free@nowhere.example"}, "")
	e.inspectMu.Lock()
	defer e.inspectMu.Unlock()
	if len(e.emailTokens) != 0 {
		t.Fatalf("GitHub was asked about addresses: %v", e.emailTokens)
	}
}

// ---- registering a key at GitHub ----------------------------------------------------

// keyEnv is a GitHub user with a profile Work that holds keyWork, and a device that offers
// keyWork and keyOther.
func keyEnv(t *testing.T, scopes ...string) (*env, *member, string, string) {
	t.Helper()
	e := newEnv(t)
	m := e.newGitHubMemberWith(scopes...)
	var p api.Profile
	m.must(http.StatusOK, http.MethodPost, "/api/v1/profile/identities",
		api.IdentityProfileInput{Label: "Work", GitName: "Grace", GitEmail: ghPrimary.Email, SigningKey: keyWork}, &p)
	var work string
	for _, entry := range p.Profiles {
		if entry.Label == "Work" {
			work = entry.ID
		}
	}
	var token api.EnrolmentToken
	m.must(http.StatusOK, http.MethodPost, "/api/v1/enrolment-tokens", nil, &token)
	d := enrolWith(e, token.Token, "laptop")
	e.pollWith(d, keyWork, keyOther)
	var devices []api.Device
	m.must(http.StatusOK, http.MethodGet, "/api/v1/devices", nil, &devices)
	if len(devices) != 1 {
		t.Fatalf("devices = %+v", devices)
	}
	return e, m, work, devices[0].ID
}

func statusOf(t *testing.T, m *member) map[string]api.SigningKeyStatus {
	t.Helper()
	var out api.SigningKeyStatuses
	m.must(http.StatusOK, http.MethodGet, "/api/v1/signing-keys", nil, &out)
	got := map[string]api.SigningKeyStatus{}
	for _, k := range out.Keys {
		got[k.Key] = k
	}
	return got
}

func TestKeyStatesComeFromTheAccountAndNothingIsAddedByLooking(t *testing.T) {
	e, m, _, _ := keyEnv(t, "repo", "user:email", "write:ssh_signing_key")
	// The account has keyWork already, for example shared through a password manager.
	e.accountKeys = []ghoauth.SigningKey{{ID: 1, Key: keyWork + " shared@manager", Title: "shared"}}
	got := statusOf(t, m)
	if len(got) != 2 {
		t.Fatalf("states = %+v", got)
	}
	if s := got[keyWork]; s.State != api.KeyRegistered || s.CanRegister || s.Fingerprint != sshkey.Fingerprint(keyWork) {
		t.Fatalf("state of the key in the account = %+v", s)
	}
	if s := got[keyOther]; s.State != api.KeyNotRegistered || !s.CanRegister {
		t.Fatalf("state of the key not in the account = %+v", s)
	}
	if len(e.keyAdded) != 0 {
		t.Fatalf("looking added keys: %+v", e.keyAdded)
	}
}

func TestAKeyThatIsInTheAccountIsNotAddedAgain(t *testing.T) {
	e, m, work, _ := keyEnv(t, "repo", "user:email", "write:ssh_signing_key")
	e.accountKeys = []ghoauth.SigningKey{{ID: 1, Key: keyWork + " shared@manager", Title: "shared"}}
	var st api.SigningKeyStatus
	m.must(http.StatusOK, http.MethodPost, "/api/v1/signing-keys", api.SigningKeyRegistration{Key: keyWork, ProfileID: work}, &st)
	if st.State != api.KeyRegistered {
		t.Fatalf("state = %+v", st)
	}
	if len(e.keyAdded) != 0 {
		t.Fatalf("a key of the account was added again: %+v", e.keyAdded)
	}
}

func TestAKeyIsAddedAfterTheConfirmationWithANeutralTitle(t *testing.T) {
	e, m, work, device := keyEnv(t, "repo", "user:email", "write:ssh_signing_key")
	var st api.SigningKeyStatus
	m.must(http.StatusOK, http.MethodPost, "/api/v1/signing-keys", api.SigningKeyRegistration{Key: keyWork, ProfileID: work}, &st)
	if st.State != api.KeyRegistered {
		t.Fatalf("state = %+v", st)
	}
	// The key of a device gets the name of the device.
	m.must(http.StatusOK, http.MethodPost, "/api/v1/signing-keys", api.SigningKeyRegistration{Key: keyOther + " with a comment", DeviceID: device}, &st)
	want := []keyAddition{{Title: "Work", Key: keyWork}, {Title: "laptop", Key: keyOther}}
	if len(e.keyAdded) != len(want) || e.keyAdded[0] != want[0] || e.keyAdded[1] != want[1] {
		t.Fatalf("added = %+v, want %+v", e.keyAdded, want)
	}
	for _, a := range e.keyAdded {
		if strings.ContainsAny(a.Key, "@\n") || strings.Contains(strings.ToLower(a.Title), "argus") {
			t.Errorf("addition %+v names the tool or carries a comment", a)
		}
	}
	// Both keys are registered now.
	for key, s := range statusOf(t, m) {
		if s.State != api.KeyRegistered {
			t.Errorf("key %s: %+v", key, s)
		}
	}
}

func TestOnlyAKeyOfAProfileOrOfADeviceIsRegistered(t *testing.T) {
	e, m, work, device := keyEnv(t, "repo", "user:email", "write:ssh_signing_key")
	stranger := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIStrangerStrangerStrangerStrangerStranger0"
	for name, in := range map[string]api.SigningKeyRegistration{
		"key of nobody":          {Key: stranger, ProfileID: work},
		"key of another source":  {Key: keyOther, ProfileID: work},
		"no source":              {Key: keyWork},
		"no key":                 {ProfileID: work},
		"device without the key": {Key: stranger, DeviceID: device},
		"unknown profile":        {Key: keyWork, ProfileID: "nope"},
	} {
		if status := m.api(http.MethodPost, "/api/v1/signing-keys", in, nil); status < 400 {
			t.Errorf("%s: status %d", name, status)
		}
	}
	if len(e.keyAdded) != 0 {
		t.Fatalf("keys were added: %+v", e.keyAdded)
	}
}

func TestAKeyGitHubRefusesShowsTheReason(t *testing.T) {
	e, m, work, _ := keyEnv(t, "repo", "user:email", "write:ssh_signing_key")
	e.addKeyErr = &ghoauth.RefusedError{Reason: "Key is already in use"}
	var body map[string]any
	if status := m.api(http.MethodPost, "/api/v1/signing-keys", api.SigningKeyRegistration{Key: keyWork, ProfileID: work}, &body); status != http.StatusUnprocessableEntity {
		t.Fatalf("status %d", status)
	}
	// The error text is in the body of an error, which the call helper only decodes for 2xx.
	req, err := http.NewRequest(http.MethodPost, e.url+"/api/v1/signing-keys", strings.NewReader(`{"key":"`+keyWork+`","profile_id":"`+work+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Argus-CSRF", "1")
	resp, err := m.c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	answer, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(answer), "Key is already in use") || !strings.Contains(string(answer), "err.keyRefused") {
		t.Fatalf("answer = %s", answer)
	}
	if len(e.keyAdded) != 0 {
		t.Fatalf("added = %+v", e.keyAdded)
	}
}

func TestWithoutTheScopeTheKeyIsNotAvailableAndNothingIsAdded(t *testing.T) {
	e, m, work, _ := keyEnv(t, "repo", "user:email")
	for key, s := range statusOf(t, m) {
		if s.State != api.KeyUnavailable || s.CanRegister {
			t.Errorf("key %s: %+v", key, s)
		}
	}
	if status := m.api(http.MethodPost, "/api/v1/signing-keys", api.SigningKeyRegistration{Key: keyWork, ProfileID: work}, nil); status != http.StatusConflict {
		t.Fatalf("register without the scope: %d", status)
	}
	if len(e.keyAdded) != 0 {
		t.Fatalf("added = %+v", e.keyAdded)
	}
}

func TestTheReadScopeLooksButDoesNotAdd(t *testing.T) {
	e, m, work, _ := keyEnv(t, "repo", "user:email", "read:ssh_signing_key")
	got := statusOf(t, m)
	if s := got[keyWork]; s.State != api.KeyNotRegistered || s.CanRegister {
		t.Fatalf("state with the read scope = %+v", s)
	}
	if status := m.api(http.MethodPost, "/api/v1/signing-keys", api.SigningKeyRegistration{Key: keyWork, ProfileID: work}, nil); status != http.StatusConflict {
		t.Fatalf("register with the read scope: %d", status)
	}
	if len(e.keyAdded) != 0 {
		t.Fatalf("added = %+v", e.keyAdded)
	}
}

func TestGitHubFailingMakesTheStateUnknown(t *testing.T) {
	e, m, work, _ := keyEnv(t, "repo", "user:email", "write:ssh_signing_key")
	e.accountKeysErr = errBoom
	for key, s := range statusOf(t, m) {
		if s.State != api.KeyUnknown {
			t.Errorf("key %s: %+v", key, s)
		}
	}
	if status := m.api(http.MethodPost, "/api/v1/signing-keys", api.SigningKeyRegistration{Key: keyWork, ProfileID: work}, nil); status != http.StatusBadGateway {
		t.Fatalf("register while GitHub fails: %d", status)
	}
	if len(e.keyAdded) != 0 {
		t.Fatalf("added = %+v", e.keyAdded)
	}
}

func TestOwnerAndOIDCUsersCannotRegisterKeys(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	work := e.addProfile("Work", workIdentity, keyWork)
	e.pollWith(dev, keyWork)
	var st api.SigningKeyStatuses
	e.must(http.StatusOK, http.MethodGet, "/api/v1/signing-keys", nil, &st)
	if len(st.Keys) != 1 || st.Keys[0].State != api.KeyUnavailable || st.Keys[0].CanRegister {
		t.Fatalf("states = %+v", st)
	}
	if status := e.call(e.owner, http.MethodPost, "/api/v1/signing-keys", api.SigningKeyRegistration{Key: keyWork, ProfileID: work}, nil,
		func(r *http.Request, _ []byte) { r.Header.Set("X-Argus-CSRF", "1") }); status != http.StatusConflict {
		t.Fatalf("register as the owner: %d", status)
	}
	if len(e.keyAdded) != 0 {
		t.Fatalf("added = %+v", e.keyAdded)
	}
}

// ---- the signature card offers the registration -------------------------------------

func TestTheSignatureCardOffersToRegisterTheKeyOfTheProfile(t *testing.T) {
	e, m, work, laptop := keyEnv(t, "repo", "user:email", "write:ssh_signing_key")
	// The device of keyEnv offers the key too. It is revoked, so that the device below gets the
	// job and not whichever of the two the scheduler prefers.
	m.must(http.StatusOK, http.MethodPost, "/api/v1/devices/"+laptop+"/revoke", nil, nil)
	// The identity of the GitHub user is complete.
	m.must(http.StatusOK, http.MethodPut, "/api/v1/profile", api.ProfileUpdate{GitEmail: ghPrimary.Email}, nil)
	var repo api.Repository
	m.must(http.StatusOK, http.MethodPost, "/api/v1/repositories", api.NewRepository{Name: "acme/app", ProfileID: work}, &repo)
	var item api.WorkItem
	m.must(http.StatusOK, http.MethodPost, "/api/v1/work-items", api.NewWorkItem{RepositoryID: repo.ID, Title: "Sign me", Body: "Do it.",
		ReadySlice: true, CommitType: "feat", PlannedPaths: []string{"internal/foo"}}, &item)
	var dev device
	{
		var token api.EnrolmentToken
		m.must(http.StatusOK, http.MethodPost, "/api/v1/enrolment-tokens", nil, &token)
		dev = enrolWith(e, token.Token, "second")
	}
	job := e.pollWith(dev, keyWork)
	if job == nil || job.SigningKey != keyWork {
		t.Fatalf("job = %+v", job)
	}
	e.implemented(dev, *job, sha1)
	e.gh.setCI(sha1, github.CIResult{State: github.CIGreen})
	grace := api.GitIdentity{Name: "Grace", Email: ghPrimary.Email}
	unknown := commitOf(sha1, grace)
	unknown.Verified, unknown.Reason = false, "unknown_key"
	e.gh.commits = []github.Commit{unknown}
	e.ticks(2)

	var cards []api.Card
	m.must(http.StatusOK, http.MethodGet, "/api/v1/cards", nil, &cards)
	if len(cards) != 1 || cards[0].Reason != string(core.CardSignature) {
		t.Fatalf("cards = %+v", cards)
	}
	k := cards[0].RegisterKey
	if k == nil || k.Key != keyWork || k.ProfileID != work || k.ProfileLabel != "Work" || !k.CanRegister || k.Fingerprint != sshkey.Fingerprint(keyWork) {
		t.Fatalf("register key = %+v", k)
	}
	// The card shows the key of the profile, which signed the commit.
	if !strings.Contains(cards[0].Question, keyWork) {
		t.Fatalf("card text lacks the key: %s", cards[0].Question)
	}
}

func TestNoRegistrationIsOfferedForOtherReasonsOrOtherLogins(t *testing.T) {
	e := newEnv(t)
	dev := e.enrol("mac")
	e.useProfile(e.addProfile("Work", workIdentity, keyWork))
	e.newItem("Sign me")
	job := e.pollWith(dev, keyWork)
	e.implemented(dev, *job, sha1)
	e.gh.setCI(sha1, github.CIResult{State: github.CIGreen})
	c := commitOf(sha1, workIdentity)
	c.Verified, c.Reason = false, "unknown_key"
	e.gh.commits = []github.Commit{c}
	e.ticks(2)
	var cards []api.Card
	e.must(http.StatusOK, http.MethodGet, "/api/v1/cards", nil, &cards)
	if len(cards) != 1 || cards[0].RegisterKey != nil {
		t.Fatalf("an owner token user is offered a registration: %+v", cards)
	}
}

func TestTheKeyTitleNeverNamesTheTool(t *testing.T) {
	for name, want := range map[string]string{
		"Work":                   "Work",
		"laptop of Ada":          "laptop of Ada",
		"  spaced \n out ":       "spaced out",
		"":                       "Signing key",
		"Argus runner":           "Signing key",
		"my-ARGUS-box":           "Signing key",
		"claude machine":         "Signing key",
		"Anthropic":              "Signing key",
		strings.Repeat("x", 200): strings.Repeat("x", 80),
	} {
		if got := keyTitle(name); got != want {
			t.Errorf("keyTitle(%q) = %q, want %q", name, got, want)
		}
	}
}
