package store

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/core"
)

func proposal(title string) api.ADRProposal {
	return api.ADRProposal{Title: title, Context: "Why " + title, Decision: "Do " + title, Consequences: "Cost of " + title}
}

func newADR(repo, title, status string) NewADR {
	return NewADR{NewADR: api.NewADR{ADRProposal: proposal(title), RepositoryID: repo, Status: status}}
}

func mustADR(t *testing.T, s *Store, n NewADR) api.ADR {
	t.Helper()
	a, err := s.CreateADR(context.Background(), n)
	if err != nil {
		t.Fatalf("create ADR %q: %v", n.Title, err)
	}
	return a
}

func TestADRNumbersCountPerScope(t *testing.T) {
	s := newTestStore(t)
	repo, _, _ := fixture(t, s)
	other, err := s.CreateRepository(context.Background(), "ostendorf-cloud/other")
	if err != nil {
		t.Fatal(err)
	}
	a := mustADR(t, s, newADR(repo, "a", ""))
	b := mustADR(t, s, newADR(repo, "b", api.ADRProposed))
	g := mustADR(t, s, newADR("", "g", ""))
	o := mustADR(t, s, newADR(other, "o", ""))
	g2 := mustADR(t, s, newADR("", "g2", ""))
	if a.Number != 1 || b.Number != 2 || g.Number != 1 || o.Number != 1 || g2.Number != 2 {
		t.Fatalf("numbers: %d %d %d %d %d", a.Number, b.Number, g.Number, o.Number, g2.Number)
	}
	if a.Status != api.ADRAccepted || b.Status != api.ADRProposed || a.Scope != api.ADRScopeRepository || g.Scope != api.ADRScopeGlobal {
		t.Fatalf("status and scope: %+v %+v %+v", a, b, g)
	}
	if a.RepositoryName != "ostendorf-cloud/argus" || g.RepositoryName != "" || g.RepositoryID != "" {
		t.Fatalf("repository: %+v %+v", a, g)
	}
	if len(a.Events) != 1 || a.Events[0].Status != api.ADRAccepted {
		t.Fatalf("events: %+v", a.Events)
	}
	if _, err := s.CreateADR(context.Background(), newADR("missing", "x", "")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown repository: %v", err)
	}
}

func TestListADRsFilters(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	repo, _, _ := fixture(t, s)
	mustADR(t, s, newADR(repo, "queue", ""))
	mustADR(t, s, newADR(repo, "cache", api.ADRProposed))
	mustADR(t, s, newADR("", "language", ""))

	count := func(f ADRFilter) int {
		t.Helper()
		list, err := s.ListADRs(ctx, f)
		if err != nil {
			t.Fatal(err)
		}
		return len(list)
	}
	for name, tc := range map[string]struct {
		f    ADRFilter
		want int
	}{
		"all":               {ADRFilter{}, 3},
		"global":            {ADRFilter{Scope: api.ADRScopeGlobal}, 1},
		"repository scope":  {ADRFilter{Scope: api.ADRScopeRepository}, 2},
		"one repository":    {ADRFilter{RepositoryID: repo}, 2},
		"with global":       {ADRFilter{RepositoryID: repo, WithGlobal: true}, 3},
		"proposed":          {ADRFilter{Status: api.ADRProposed}, 1},
		"search the decide": {ADRFilter{Query: "queue"}, 1},
		"search none":       {ADRFilter{Query: "nothing"}, 0},
	} {
		if got := count(tc.f); got != tc.want {
			t.Errorf("%s: %d, want %d", name, got, tc.want)
		}
	}
}

func TestSupersedeReplacesAnAcceptedRecordOfTheSameScope(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	repo, _, _ := fixture(t, s)
	old := mustADR(t, s, newADR(repo, "old", ""))
	global := mustADR(t, s, newADR("", "global", ""))
	proposed := mustADR(t, s, newADR(repo, "p", api.ADRProposed))

	replace := func(of api.ADR, scope, status string) error {
		n := newADR(scope, "new", status)
		n.SupersedesID = of.ID
		_, err := s.CreateADR(ctx, n)
		return err
	}
	if err := replace(old, "", ""); !errors.Is(err, ErrADRScope) {
		t.Fatalf("another scope: %v", err)
	}
	if err := replace(global, repo, ""); !errors.Is(err, ErrADRScope) {
		t.Fatalf("another scope: %v", err)
	}
	if err := replace(proposed, repo, ""); !errors.Is(err, ErrADRState) {
		t.Fatalf("a proposed record: %v", err)
	}
	if err := replace(old, repo, api.ADRProposed); !errors.Is(err, ErrADRState) {
		t.Fatalf("a proposed replacement: %v", err)
	}

	n := newADR(repo, "new", "")
	n.SupersedesID = old.ID
	next, err := s.CreateADR(ctx, n)
	if err != nil {
		t.Fatal(err)
	}
	if next.SupersedesID != old.ID || next.Number != 3 || next.Status != api.ADRAccepted {
		t.Fatalf("new record: %+v", next)
	}
	got, err := s.GetADR(ctx, old.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != api.ADRSuperseded || got.SupersededByID != next.ID {
		t.Fatalf("old record: %+v", got)
	}
	if len(got.Events) != 2 || got.Events[1].Status != api.ADRSuperseded || got.Events[1].Note != next.ID {
		t.Fatalf("events of the old record: %+v", got.Events)
	}
	// A record is replaced once.
	if err := replace(got, repo, ""); !errors.Is(err, ErrADRState) {
		t.Fatalf("a superseded record: %v", err)
	}
}

func TestAnAcceptedRecordKeepsItsDecisionButTheTitleCanBeFixed(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	repo, _, _ := fixture(t, s)
	a := mustADR(t, s, newADR(repo, "Use a quue", ""))

	str := func(v string) *string { return &v }
	fixed, err := s.PatchADR(ctx, a.ID, api.ADRPatch{Title: str("Use a queue")})
	if err != nil || fixed.Title != "Use a queue" || fixed.Decision != a.Decision {
		t.Fatalf("fix the title: %+v, %v", fixed, err)
	}
	for _, p := range []api.ADRPatch{{Decision: str("Something else")}, {Context: str("x")}, {Consequences: str("y")}} {
		if _, err := s.PatchADR(ctx, a.ID, p); !errors.Is(err, ErrADRLocked) {
			t.Fatalf("edit of an accepted record: %v", err)
		}
	}
	// The same text is no edit.
	if _, err := s.PatchADR(ctx, a.ID, api.ADRPatch{Decision: str(a.Decision), Title: str("Use a queue!")}); err != nil {
		t.Fatalf("same text: %v", err)
	}
	if _, err := s.PatchADR(ctx, a.ID, api.ADRPatch{Title: str("")}); err == nil {
		t.Fatal("an empty title must fail")
	} else {
		var invalid *ADRInvalid
		if !errors.As(err, &invalid) {
			t.Fatalf("want ADRInvalid, got %v", err)
		}
	}
	if _, err := s.PatchADR(ctx, "missing", api.ADRPatch{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing record: %v", err)
	}

	p := mustADR(t, s, newADR(repo, "draft", api.ADRProposed))
	edited, err := s.PatchADR(ctx, p.ID, api.ADRPatch{Decision: str("A better decision")})
	if err != nil || edited.Decision != "A better decision" {
		t.Fatalf("edit of a proposed record: %+v, %v", edited, err)
	}
}

func TestStatusChangesAreRecorded(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	repo, _, _ := fixture(t, s)
	a := mustADR(t, s, newADR(repo, "a", api.ADRProposed))
	b := mustADR(t, s, newADR(repo, "b", api.ADRProposed))

	accepted, err := s.SetADRStatus(ctx, a.ID, api.ADRAccepted)
	if err != nil || accepted.Status != api.ADRAccepted || len(accepted.Events) != 2 {
		t.Fatalf("accept: %+v, %v", accepted, err)
	}
	rejected, err := s.SetADRStatus(ctx, b.ID, api.ADRRejected)
	if err != nil || rejected.Status != api.ADRRejected {
		t.Fatalf("reject: %+v, %v", rejected, err)
	}
	if _, err := s.SetADRStatus(ctx, a.ID, api.ADRRejected); !errors.Is(err, ErrADRState) {
		t.Fatalf("reject an accepted record: %v", err)
	}
	if _, err := s.SetADRStatus(ctx, a.ID, api.ADRSuperseded); !errors.Is(err, ErrADRState) {
		t.Fatalf("supersede by status: %v", err)
	}
	if _, err := s.SetADRStatus(ctx, "missing", api.ADRAccepted); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing record: %v", err)
	}
}

func TestPromoteADecision(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	repo, _, _ := fixture(t, s)
	w := startedItem(t, s, repo)
	card := openCard(t, s, w, core.CardQuestion, nil)
	if _, err := s.AnswerCard(ctx, card.ID, "Use PostgreSQL"); err != nil {
		t.Fatal(err)
	}
	ds, err := s.ListDecisions(ctx, DecisionFilter{})
	if err != nil || len(ds) != 1 {
		t.Fatalf("decisions: %+v, %v", ds, err)
	}

	n := newADR(repo, "Database", api.ADRProposed)
	n.DecisionID = ds[0].ID
	a := mustADR(t, s, n)
	if a.DecisionID != ds[0].ID || a.WorkItemID != w.ID {
		t.Fatalf("source: %+v", a)
	}
	got, err := s.GetDecision(ctx, ds[0].ID)
	if err != nil || got.Kind != api.DecisionADR || got.ADRID != a.ID {
		t.Fatalf("decision after the promotion: %+v, %v", got, err)
	}
	// A decision becomes a record once.
	if _, err := s.CreateADR(ctx, n); !errors.Is(err, ErrADRPromoted) {
		t.Fatalf("second promotion: %v", err)
	}
	// A rejected record gives the decision its kind back and frees it for another record.
	if _, err := s.SetADRStatus(ctx, a.ID, api.ADRRejected); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetDecision(ctx, ds[0].ID)
	if got.Kind != api.DecisionDecision || got.ADRID != "" {
		t.Fatalf("decision after the rejection: %+v", got)
	}
	n.Status = ""
	if _, err := s.CreateADR(ctx, n); err != nil {
		t.Fatalf("promotion after a rejection: %v", err)
	}
	if _, err := s.CreateADR(ctx, NewADR{NewADR: api.NewADR{ADRProposal: proposal("x"), DecisionID: "missing"}}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing decision: %v", err)
	}
}

func TestBriefADRsAreBoundedAndNewestFirst(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	repo, _, _ := fixture(t, s)
	other, err := s.CreateRepository(ctx, "ostendorf-cloud/other")
	if err != nil {
		t.Fatal(err)
	}
	mustADR(t, s, newADR(repo, "first", ""))
	mustADR(t, s, newADR(other, "of another repository", ""))
	mustADR(t, s, newADR("", "global", ""))
	mustADR(t, s, newADR(repo, "proposed", api.ADRProposed))
	rej := mustADR(t, s, newADR(repo, "rejected one", api.ADRProposed))
	if _, err := s.SetADRStatus(ctx, rej.ID, api.ADRRejected); err != nil {
		t.Fatal(err)
	}
	mustADR(t, s, newADR(repo, "last", ""))

	accepted, rejected, more, err := s.BriefADRs(ctx, repo)
	if err != nil || more {
		t.Fatalf("brief ADRs: %v, more = %v", err, more)
	}
	var titles []string
	for _, a := range accepted {
		titles = append(titles, a.Title)
	}
	if !slices.Equal(titles, []string{"last", "global", "first"}) {
		t.Fatalf("accepted titles = %v", titles)
	}
	if !slices.Equal(rejected, []string{"rejected one"}) {
		t.Fatalf("rejected titles = %v", rejected)
	}

	for i := 0; i < BriefADRLimit; i++ {
		mustADR(t, s, newADR("", "more "+strings.Repeat("x", i%3), ""))
	}
	accepted, _, more, err = s.BriefADRs(ctx, repo)
	if err != nil || len(accepted) != BriefADRLimit || !more {
		t.Fatalf("a long list: %d records, more = %v, %v", len(accepted), more, err)
	}
}

func TestPlanProposalsBecomeRecordsAtTheGate(t *testing.T) {
	f := newPlanFix(t)
	ctx := context.Background()
	p := planOf(slice("a"))
	p.ADRs = []api.ADRProposal{proposal("one"), proposal("two"), proposal("three")}
	f.planned(t, p)

	row, err := f.s.LatestPlan(ctx, f.item.ID)
	if err != nil || len(row.Plan.ADRs) != 3 || len(row.ADRStates) != 3 || row.ADRStates[0].State != "proposed" {
		t.Fatalf("plan row: %+v, %v", row, err)
	}
	approve := func(choices []api.ADRChoice) error {
		_, err := f.s.ApprovePlan(ctx, f.item.ID, PlanDecision{Round: 1, Plan: p, Bodies: bodiesOf(p), ADRs: choices})
		return err
	}
	if err := approve(nil); !errors.Is(err, ErrADRDecision) {
		t.Fatalf("no choice: %v", err)
	}
	if err := approve([]api.ADRChoice{{Decision: api.ADRAccept}}); !errors.Is(err, ErrADRDecision) {
		t.Fatalf("too few choices: %v", err)
	}
	bad := []api.ADRChoice{{Decision: api.ADRAccept}, {Decision: "maybe"}, {Decision: api.ADRReject}}
	if err := approve(bad); !errors.Is(err, ErrADRDecision) {
		t.Fatalf("unknown choice: %v", err)
	}
	edited := proposal("two edited")
	empty := proposal("three")
	empty.Decision = ""
	var invalid *ADRInvalid
	if err := approve([]api.ADRChoice{{Decision: api.ADRAccept}, {Decision: api.ADRAccept, Proposal: &empty}, {Decision: api.ADRReject}}); !errors.As(err, &invalid) {
		t.Fatalf("invalid edit: %v", err)
	}
	// Every failure rolled back: the gate is still open and no record exists.
	if list, _ := f.s.ListADRs(ctx, ADRFilter{}); len(list) != 0 {
		t.Fatalf("records after failed approvals: %+v", list)
	}

	if err := approve([]api.ADRChoice{{Decision: api.ADRAccept}, {Decision: api.ADRAccept, Proposal: &edited}, {Decision: api.ADRReject}}); err != nil {
		t.Fatal(err)
	}
	list, err := f.s.ListADRs(ctx, ADRFilter{RepositoryID: f.repo})
	if err != nil || len(list) != 3 {
		t.Fatalf("records: %+v, %v", list, err)
	}
	byTitle := map[string]api.ADR{}
	for _, a := range list {
		byTitle[a.Title] = a
	}
	one, two, three := byTitle["one"], byTitle["two edited"], byTitle["three"]
	if one.Status != api.ADRAccepted || two.Status != api.ADRAccepted || three.Status != api.ADRRejected {
		t.Fatalf("statuses: %s %s %s", one.Status, two.Status, three.Status)
	}
	if one.WorkItemID != f.item.ID || one.Number != 1 || two.Number != 2 || three.Number != 3 {
		t.Fatalf("source and numbers: %+v %+v %+v", one, two, three)
	}
	row, _ = f.s.LatestPlan(ctx, f.item.ID)
	if row.ADRStates[0].State != "accepted" || row.ADRStates[0].ID != one.ID || row.ADRStates[2].State != "rejected" ||
		row.Plan.ADRs[1].Title != "two edited" {
		t.Fatalf("plan row after the gate: %+v %+v", row.ADRStates, row.Plan.ADRs)
	}
	audit, _ := f.s.ListAudit(ctx, f.item.ID)
	var events []string
	for _, a := range audit {
		if strings.HasPrefix(a.Event, "adr_") {
			events = append(events, a.Event)
		}
	}
	if !slices.Equal(events, []string{"adr_accepted", "adr_accepted", "adr_rejected"}) {
		t.Fatalf("audit events: %v", events)
	}
}

func TestChoicesWithoutProposalsAreRefused(t *testing.T) {
	f := newPlanFix(t)
	p := planOf(slice("a"))
	f.planned(t, p)
	_, err := f.s.ApprovePlan(context.Background(), f.item.ID, PlanDecision{Round: 1, Plan: p, Bodies: bodiesOf(p),
		ADRs: []api.ADRChoice{{Decision: api.ADRAccept}}})
	if !errors.Is(err, ErrADRDecision) {
		t.Fatalf("got %v", err)
	}
}

func TestSendingAPlanBackDiscardsItsProposals(t *testing.T) {
	f := newPlanFix(t)
	ctx := context.Background()
	p := planOf(slice("a"))
	p.ADRs = []api.ADRProposal{proposal("one")}
	f.planned(t, p)
	if _, err := f.s.RejectPlan(ctx, f.item.ID, 1, "no records, please"); err != nil {
		t.Fatal(err)
	}
	row, _ := f.s.LatestPlan(ctx, f.item.ID)
	if len(row.ADRStates) != 1 || row.ADRStates[0].State != "discarded" || row.ADRStates[0].ID != "" {
		t.Fatalf("states: %+v", row.ADRStates)
	}
	if list, _ := f.s.ListADRs(ctx, ADRFilter{}); len(list) != 0 {
		t.Fatalf("a discarded proposal is no record: %+v", list)
	}
}
