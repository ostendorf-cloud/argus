package store

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

func cfgSHA(n int) string { return fmt.Sprintf("%040x", n) }

func newState(n int, valid bool, refs ...ConfigRef) NewConfigState {
	st := NewConfigState{CommitSHA: cfgSHA(n), RefName: "ref", RefKind: "tag", Refs: refs, FetchedAt: time.Now().UTC(), Valid: valid,
		Files:  []NewConfigFile{{Path: "argus.yaml", SHA256: "x", Size: 11, Content: []byte("version: 1\n")}},
		Skills: []ConfigSkill{{Name: "review", Description: "d", Tags: []string{"a", "b"}}}}
	if valid {
		st.Bundle = []byte(fmt.Sprintf(`{"n":%d}`, n))
		st.BundleHash = fmt.Sprintf("hash%d", n)
	}
	return st
}

func tagRef(name string) ConfigRef { return ConfigRef{Name: name, Kind: "tag"} }

func configWS(t *testing.T) (*Store, context.Context) {
	t.Helper()
	d := newTestDB(t)
	s := d.Workspace(DefaultWorkspaceID)
	ctx := context.Background()
	if err := s.SetConfigRepo(ctx, "acme/config", ""); err != nil {
		t.Fatal(err)
	}
	return s, ctx
}

func TestAStateIsIdentifiedByItsCommitAndNeverChanges(t *testing.T) {
	s, ctx := configWS(t)
	first, created, err := s.UpsertConfigState(ctx, "acme/config", newState(1, true, tagRef("v1")))
	if err != nil || !created {
		t.Fatalf("first upsert = %+v, %v, %v", first, created, err)
	}
	// The same commit again, with another ref and other content: nothing changes.
	again := newState(1, false, tagRef("v2"))
	again.RefName = "v2"
	got, created, err := s.UpsertConfigState(ctx, "acme/config", again)
	if err != nil || created || got.ID != first.ID || !got.Valid || got.RefName != "ref" {
		t.Fatalf("second upsert = %+v, %v, %v, want the stored state unchanged", got, created, err)
	}
	if first.SkillCount != 1 || first.BundleSize == 0 || first.BundleHash != "hash1" {
		t.Fatalf("state = %+v", first)
	}
	files, err := s.ConfigFiles(ctx, first.ID)
	if err != nil || len(files) != 1 || string(files[0].Content) != "version: 1\n" {
		t.Fatalf("files = %+v, %v", files, err)
	}
	skills, err := s.ConfigSkills(ctx, first.ID)
	if err != nil || len(skills) != 1 || len(skills[0].Tags) != 2 {
		t.Fatalf("skills = %+v, %v", skills, err)
	}
	// A state for a repository the workspace does not name is refused.
	if _, _, err := s.UpsertConfigState(ctx, "acme/other", newState(2, true)); !errors.Is(err, ErrConfigRepoChanged) {
		t.Fatalf("upsert for another repository = %v, want ErrConfigRepoChanged", err)
	}
}

func TestAnInvalidStateIsStoredAndCanNeverBeActivated(t *testing.T) {
	s, ctx := configWS(t)
	bad, _, err := s.UpsertConfigState(ctx, "acme/config", newState(1, false, tagRef("v1")))
	if err != nil || bad.Valid {
		t.Fatalf("state = %+v, %v", bad, err)
	}
	if _, err := s.ConfigBundle(ctx, bad.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("bundle of an invalid state = %v, want ErrNotFound", err)
	}
	_, err = s.ActivateConfigState(ctx, ConfigActivateParams{StateID: bad.ID, Kind: ConfigActivate, At: time.Now()})
	if !errors.Is(err, ErrConfigStateInvalid) {
		t.Fatalf("activate an invalid state = %v, want ErrConfigStateInvalid", err)
	}
	// The database refuses a valid row without a bundle, so no code path can store one.
	n := newState(2, true)
	n.Bundle = nil
	if _, _, err := s.UpsertConfigState(ctx, "acme/config", n); err == nil {
		t.Fatal("a valid state without a bundle was stored")
	}
	repo, err := s.GetConfigRepo(ctx)
	if err != nil || repo.ActiveStateID != "" {
		t.Fatalf("repo = %+v, %v, want no active state", repo, err)
	}
}

func TestActivationMovesThePointersAndWritesTheHistory(t *testing.T) {
	s, ctx := configWS(t)
	a, _, _ := s.UpsertConfigState(ctx, "acme/config", newState(1, true, tagRef("v1")))
	b, _, _ := s.UpsertConfigState(ctx, "acme/config", newState(2, true, tagRef("v2")))
	at := time.Now().UTC()

	repo, err := s.ActivateConfigState(ctx, ConfigActivateParams{StateID: a.ID, Kind: ConfigActivate, UserID: "u1", At: at,
		Loosening: []byte(`[{"kind":"network-allow-added","value":"example.com"}]`)})
	if err != nil || repo.ActiveStateID != a.ID || repo.PreviousStateID != "" {
		t.Fatalf("first activation = %+v, %v", repo, err)
	}
	if commit, hash, size, err := s.ActiveKnowledge(ctx); err != nil || commit != a.CommitSHA || hash != "hash1" || size == 0 {
		t.Fatalf("active knowledge = %q %q %d, %v", commit, hash, size, err)
	}
	// The caller compared with another active state: refused.
	if _, err := s.ActivateConfigState(ctx, ConfigActivateParams{StateID: b.ID, Kind: ConfigActivate, ExpectActive: "", At: at}); !errors.Is(err, ErrConfigActiveMoved) {
		t.Fatalf("activate against a stale active state = %v, want ErrConfigActiveMoved", err)
	}
	if _, err := s.ActivateConfigState(ctx, ConfigActivateParams{StateID: a.ID, Kind: ConfigActivate, ExpectActive: a.ID, At: at}); !errors.Is(err, ErrConfigAlreadyActive) {
		t.Fatalf("activate the active state = %v, want ErrConfigAlreadyActive", err)
	}
	if _, err := s.ActivateConfigState(ctx, ConfigActivateParams{StateID: a.ID, Kind: ConfigRollback, ExpectActive: a.ID, At: at}); !errors.Is(err, ErrConfigNoPrevious) {
		t.Fatalf("rollback without a previous state = %v, want ErrConfigNoPrevious", err)
	}

	repo, err = s.ActivateConfigState(ctx, ConfigActivateParams{StateID: b.ID, Kind: ConfigActivate, ExpectActive: a.ID, UserID: "u2", At: at.Add(time.Minute)})
	if err != nil || repo.ActiveStateID != b.ID || repo.PreviousStateID != a.ID {
		t.Fatalf("second activation = %+v, %v", repo, err)
	}
	// A rollback names the previous state the caller saw.
	if _, err := s.ActivateConfigState(ctx, ConfigActivateParams{StateID: b.ID, Kind: ConfigRollback, ExpectActive: b.ID, At: at}); !errors.Is(err, ErrConfigActiveMoved) {
		t.Fatalf("rollback to a state that is not the previous one = %v, want ErrConfigActiveMoved", err)
	}
	repo, err = s.ActivateConfigState(ctx, ConfigActivateParams{StateID: a.ID, Kind: ConfigRollback, ExpectActive: b.ID, UserID: "u3", At: at.Add(2 * time.Minute)})
	if err != nil || repo.ActiveStateID != a.ID || repo.PreviousStateID != b.ID {
		t.Fatalf("rollback = %+v, %v", repo, err)
	}

	hist, err := s.ConfigHistory(ctx, 10)
	if err != nil || len(hist) != 3 {
		t.Fatalf("history = %+v, %v", hist, err)
	}
	if hist[0].Kind != ConfigRollback || hist[0].UserID != "u3" || hist[0].CommitSHA != a.CommitSHA || hist[0].FromCommitSHA != b.CommitSHA {
		t.Errorf("newest history row = %+v", hist[0])
	}
	if hist[2].UserID != "u1" || string(hist[2].Loosening) == "[]" || hist[2].FromCommitSHA != "" {
		t.Errorf("oldest history row = %+v, want the confirmed list of the first activation", hist[2])
	}
}

func TestRefsFollowTheTagsAndAMovedTagLeavesTheOldStateWithoutOne(t *testing.T) {
	s, ctx := configWS(t)
	a, _, _ := s.UpsertConfigState(ctx, "acme/config", newState(1, true, tagRef("v1")))
	// The tag v1 moves to commit 2.
	b, _, _ := s.UpsertConfigState(ctx, "acme/config", newState(2, true, tagRef("v1")))
	err := s.SetConfigRefs(ctx, "acme/config", map[string][]ConfigRef{cfgSHA(2): {tagRef("v1")}})
	if err != nil {
		t.Fatal(err)
	}
	a2, _ := s.GetConfigState(ctx, a.ID)
	b2, _ := s.GetConfigState(ctx, b.ID)
	if len(a2.Refs) != 0 || len(b2.Refs) != 1 || b2.Refs[0].Name != "v1" {
		t.Fatalf("refs after the move: old %+v, new %+v", a2.Refs, b2.Refs)
	}
	if a2.ID == b2.ID || a2.CommitSHA == b2.CommitSHA {
		t.Fatal("the moved tag changed the old state instead of adding a new one")
	}
	if err := s.SetConfigRefs(ctx, "acme/other", nil); !errors.Is(err, ErrConfigRepoChanged) {
		t.Fatalf("refs for another repository = %v, want ErrConfigRepoChanged", err)
	}
}

func TestNamingAnotherRepositoryRemovesTheStatesAndKeepsTheHistory(t *testing.T) {
	s, ctx := configWS(t)
	a, _, _ := s.UpsertConfigState(ctx, "acme/config", newState(1, true, tagRef("v1")))
	if _, err := s.ActivateConfigState(ctx, ConfigActivateParams{StateID: a.ID, Kind: ConfigActivate, UserID: "u", At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	// The same name keeps everything.
	if err := s.SetConfigRepo(ctx, "acme/config", ""); err != nil {
		t.Fatal(err)
	}
	if r, _ := s.GetConfigRepo(ctx); r.ActiveStateID != a.ID {
		t.Fatalf("naming the same repository dropped the active state: %+v", r)
	}
	if err := s.SetConfigRepo(ctx, "acme/second", ""); err != nil {
		t.Fatal(err)
	}
	r, err := s.GetConfigRepo(ctx)
	if err != nil || r.Repository != "acme/second" || r.ActiveStateID != "" || r.TagsETag != "" {
		t.Fatalf("repo = %+v, %v", r, err)
	}
	if states, _ := s.ListConfigStates(ctx); len(states) != 0 {
		t.Fatalf("states = %+v, want none", states)
	}
	if commit, _, _, _ := s.ActiveKnowledge(ctx); commit != "" {
		t.Fatalf("active commit = %q after the switch", commit)
	}
	if h, _ := s.ConfigHistory(ctx, 10); len(h) != 0 {
		t.Fatalf("history of the new repository = %+v, want none", h)
	}
	// Going back shows the old history again.
	if err := s.SetConfigRepo(ctx, "acme/config", ""); err != nil {
		t.Fatal(err)
	}
	if h, _ := s.ConfigHistory(ctx, 10); len(h) != 1 {
		t.Fatalf("history after naming the first repository again = %+v, want one row", h)
	}
	if err := s.ClearConfigRepo(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetConfigRepo(ctx); !errors.Is(err, ErrNotFound) {
		t.Fatalf("repo after clearing = %v, want ErrNotFound", err)
	}
	if err := s.ClearConfigRepo(ctx); err != nil {
		t.Fatalf("clearing twice = %v", err)
	}
}

func TestACheckIsRecordedOnlyForTheCurrentRepositoryAndKeepsTheETag(t *testing.T) {
	s, ctx := configWS(t)
	etag := `"abc"`
	at := time.Now().UTC()
	if err := s.RecordConfigCheck(ctx, "acme/config", ConfigCheck{At: at, ETag: &etag}); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordConfigCheck(ctx, "acme/config", ConfigCheck{At: at.Add(time.Minute), Err: "boom", Kind: "failed"}); err != nil {
		t.Fatal(err)
	}
	r, _ := s.GetConfigRepo(ctx)
	if r.TagsETag != etag || r.CheckError != "boom" || r.CheckErrorKind != "failed" || r.CheckedAt == nil {
		t.Fatalf("repo = %+v, want the ETag kept and the error stored", r)
	}
	if err := s.RecordConfigCheck(ctx, "acme/other", ConfigCheck{At: at}); !errors.Is(err, ErrConfigRepoChanged) {
		t.Fatalf("check of another repository = %v, want ErrConfigRepoChanged", err)
	}
}

func TestPruningKeepsThePointersTheRefsAndTheNewest(t *testing.T) {
	s, ctx := configWS(t)
	var ids []string
	for i := 1; i <= 20; i++ {
		n := newState(i, true)
		n.FetchedAt = time.Now().UTC().Add(time.Duration(i) * time.Second)
		st, _, err := s.UpsertConfigState(ctx, "acme/config", n)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, st.ID)
	}
	// State 1 is active, state 2 previous, state 3 still has a tag.
	for _, id := range ids[:2] {
		if _, err := s.ActivateConfigState(ctx, ConfigActivateParams{StateID: id, Kind: ConfigActivate, ExpectActive: activeOf(t, s), At: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SetConfigRefs(ctx, "acme/config", map[string][]ConfigRef{cfgSHA(3): {tagRef("v3")}}); err != nil {
		t.Fatal(err)
	}
	n, err := s.PruneConfigStates(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// 20 states: active, previous, one with a ref and the 10 newest of the other 17 stay.
	states, _ := s.ListConfigStates(ctx)
	if n != 7 || len(states) != 13 {
		t.Fatalf("pruned %d, %d states left, want 7 and 13", n, len(states))
	}
	have := map[string]bool{}
	for _, st := range states {
		have[st.ID] = true
	}
	for _, i := range []int{0, 1, 2, 19, 18, 10} {
		if !have[ids[i]] {
			t.Errorf("state %d was pruned", i+1)
		}
	}
	if have[ids[3]] {
		t.Error("an old state without a ref was kept")
	}
	// Pruning is idempotent.
	if n, _ := s.PruneConfigStates(ctx); n != 0 {
		t.Fatalf("second prune deleted %d", n)
	}
}

func activeOf(t *testing.T, s *Store) string {
	t.Helper()
	r, err := s.GetConfigRepo(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return r.ActiveStateID
}

func TestClearingTheRepositoryOfOneWorkspaceKeepsTheOther(t *testing.T) {
	d := newTestDB(t)
	ctx := context.Background()
	a := newIsoWS(t, d, DefaultWorkspaceID, "isoa", "")
	b := newIsoWS(t, d, "other", "isob", "")
	if err := b.s.ClearConfigRepo(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := b.s.GetConfigState(ctx, b.cfgState); !errors.Is(err, ErrNotFound) {
		t.Fatalf("state of the cleared workspace = %v, want ErrNotFound", err)
	}
	r, err := a.s.GetConfigRepo(ctx)
	if err != nil || r.ActiveStateID != a.cfgState {
		t.Fatalf("repo of the other workspace = %+v, %v", r, err)
	}
	if files, err := a.s.ConfigFiles(ctx, a.cfgState); err != nil || len(files) != 1 {
		t.Fatalf("files of the other workspace = %+v, %v", files, err)
	}
}

func TestTheConfigurationRepositoryIsNotRemovedAsARepository(t *testing.T) {
	s, ctx := configWS(t)
	id, err := s.CreateRepository(ctx, "acme/config")
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.CreateRepository(ctx, "acme/other")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetConfigRepo(ctx, "acme/config", id); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveRepository(ctx, id); !errors.Is(err, ErrRepositoryIsConfig) {
		t.Fatalf("remove the configuration repository = %v, want ErrRepositoryIsConfig", err)
	}
	if err := s.RemoveRepository(ctx, other); err != nil {
		t.Fatalf("remove another repository = %v", err)
	}
	// Naming another repository frees the first one.
	if err := s.SetConfigRepo(ctx, "acme/second", ""); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveRepository(ctx, id); err != nil {
		t.Fatalf("remove after naming another = %v", err)
	}
}

func TestARunRecordsTheActiveCommit(t *testing.T) {
	s, ctx := configWS(t)
	_, device, item := fixture(t, s)
	run, err := s.CreateRun(ctx, item.ID, item.Next, device, "", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if info, _ := s.GetRunInfo(ctx, run.ID); info.ConfigCommit != "" {
		t.Fatalf("config commit of a new run = %q, want empty", info.ConfigCommit)
	}
	if err := s.SetRunKnowledge(ctx, run.ID, cfgSHA(7), "hash7"); err != nil {
		t.Fatal(err)
	}
	if info, _ := s.GetRunInfo(ctx, run.ID); info.ConfigCommit != cfgSHA(7) {
		t.Fatalf("config commit = %q", info.ConfigCommit)
	}
}
