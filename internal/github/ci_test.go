package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// run builds a completed check run with a conclusion.
func run(name, conclusion string) checkRun {
	return checkRun{Name: name, Status: "completed", Conclusion: conclusion, HTMLURL: "https://github.test/runs/" + name}
}

// status builds a commit status.
func status(context, state string) commitStatus {
	return commitStatus{Context: context, State: state, TargetURL: "https://ci.test/" + context}
}

// serveCI registers the check run and status endpoints of a commit, with real pagination.
func serveCI(t *testing.T, mux *http.ServeMux, sha string, runs []checkRun, statuses []commitStatus) {
	t.Helper()
	page := func(r *http.Request, total int) (int, int) {
		q := r.URL.Query()
		if q.Get("per_page") != "100" {
			t.Errorf("%s: per_page = %q, want 100", r.URL.Path, q.Get("per_page"))
		}
		n, err := strconv.Atoi(q.Get("page"))
		if err != nil || n < 1 {
			t.Errorf("%s: page = %q", r.URL.Path, q.Get("page"))
			n = 1
		}
		return min((n-1)*100, total), min(n*100, total)
	}
	mux.HandleFunc("GET /repos/octo/widget/commits/"+sha+"/check-runs", func(w http.ResponseWriter, r *http.Request) {
		from, to := page(r, len(runs))
		items := make([]map[string]any, 0, to-from)
		for _, cr := range runs[from:to] {
			item := map[string]any{"name": cr.Name, "status": cr.Status, "conclusion": nil, "html_url": cr.HTMLURL}
			if cr.Conclusion != "" {
				item["conclusion"] = cr.Conclusion
			}
			items = append(items, item)
		}
		writeJSON(t, w, 200, map[string]any{"total_count": len(runs), "check_runs": items})
	})
	mux.HandleFunc("GET /repos/octo/widget/commits/"+sha+"/status", func(w http.ResponseWriter, r *http.Request) {
		from, to := page(r, len(statuses))
		items := make([]map[string]any, 0, to-from)
		for _, st := range statuses[from:to] {
			items = append(items, map[string]any{"context": st.Context, "state": st.State, "target_url": st.TargetURL})
		}
		// GitHub reports "pending" as the combined state of a commit without any status.
		writeJSON(t, w, 200, map[string]any{"state": "pending", "total_count": len(statuses), "statuses": items})
	})
}

func TestCI(t *testing.T) {
	queued := checkRun{Name: "queued", Status: "queued"}
	running := checkRun{Name: "running", Status: "in_progress"}
	cases := []struct {
		name     string
		runs     []checkRun
		statuses []commitStatus
		state    CIState
		infra    bool
		summary  []string
	}{
		{name: "nothing", state: CINone},
		{name: "all passed", runs: []checkRun{run("a", "success"), run("b", "neutral"), run("c", "skipped")}, state: CIGreen},
		{name: "status only success", statuses: []commitStatus{status("s", "success")}, state: CIGreen},
		{name: "runs and statuses passed", runs: []checkRun{run("a", "success")}, statuses: []commitStatus{status("s", "success")}, state: CIGreen},
		{name: "queued", runs: []checkRun{run("a", "success"), queued}, state: CIPending},
		{name: "in progress", runs: []checkRun{running}, state: CIPending},
		{name: "status pending", runs: []checkRun{run("a", "success")}, statuses: []commitStatus{status("s", "pending")}, state: CIPending},
		{name: "failed but another still runs", runs: []checkRun{run("a", "failure"), running}, state: CIPending,
			summary: []string{"a failure https://github.test/runs/a"}},
		{name: "status failed but a run is queued", runs: []checkRun{queued}, statuses: []commitStatus{status("s", "failure")}, state: CIPending,
			summary: []string{"s failure https://ci.test/s"}},
		{name: "failure", runs: []checkRun{run("a", "success"), run("b", "failure")}, state: CIRed,
			summary: []string{"b failure https://github.test/runs/b"}},
		{name: "action required", runs: []checkRun{run("a", "action_required")}, state: CIRed,
			summary: []string{"a action_required https://github.test/runs/a"}},
		{name: "cancelled", runs: []checkRun{run("a", "cancelled")}, state: CIRed, infra: true,
			summary: []string{"a cancelled https://github.test/runs/a"}},
		{name: "timed out", runs: []checkRun{run("a", "timed_out")}, state: CIRed, infra: true,
			summary: []string{"a timed_out https://github.test/runs/a"}},
		{name: "startup failure", runs: []checkRun{run("a", "startup_failure")}, state: CIRed, infra: true,
			summary: []string{"a startup_failure https://github.test/runs/a"}},
		{name: "stale", runs: []checkRun{run("a", "stale")}, state: CIRed, infra: true,
			summary: []string{"a stale https://github.test/runs/a"}},
		{name: "every infrastructure kind", runs: []checkRun{run("a", "cancelled"), run("b", "timed_out"), run("c", "success")},
			state: CIRed, infra: true,
			summary: []string{"a cancelled https://github.test/runs/a", "b timed_out https://github.test/runs/b"}},
		{name: "infrastructure and a real failure", runs: []checkRun{run("a", "cancelled"), run("b", "failure")}, state: CIRed,
			summary: []string{"a cancelled https://github.test/runs/a", "b failure https://github.test/runs/b"}},
		{name: "status failure", runs: []checkRun{run("a", "success")}, statuses: []commitStatus{status("s", "failure")}, state: CIRed,
			summary: []string{"s failure https://ci.test/s"}},
		{name: "status error", statuses: []commitStatus{status("s", "error")}, state: CIRed,
			summary: []string{"s error https://ci.test/s"}},
		{name: "cancelled run and status failure", runs: []checkRun{run("a", "cancelled")}, statuses: []commitStatus{status("s", "failure")},
			state: CIRed, summary: []string{"a cancelled https://github.test/runs/a", "s failure https://ci.test/s"}},
		{name: "unknown conclusion counts as a real failure", runs: []checkRun{run("a", "brand_new")}, state: CIRed,
			summary: []string{"a brand_new https://github.test/runs/a"}},
		{name: "completed without conclusion", runs: []checkRun{run("a", "")}, state: CIRed,
			summary: []string{"a unknown https://github.test/runs/a"}},
	}
	mux := http.NewServeMux()
	for i, tc := range cases {
		serveCI(t, mux, fmt.Sprintf("sha%d", i), tc.runs, tc.statuses)
	}
	c := tokenClient(t, mux)
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := c.CI(context.Background(), testRepo, fmt.Sprintf("sha%d", i))
			if err != nil {
				t.Fatalf("CI: %v", err)
			}
			want := CIResult{State: tc.state, Infrastructure: tc.infra, Summary: strings.Join(tc.summary, "\n")}
			if got != want {
				t.Errorf("CI = %+v\nwant %+v", got, want)
			}
		})
	}

	if _, err := c.CI(context.Background(), testRepo, "missing"); !errors.Is(err, ErrNotFound) {
		t.Errorf("CI of an unknown commit: error = %v, want ErrNotFound", err)
	}
}

func TestCIPagination(t *testing.T) {
	// 250 check runs and 130 statuses. The only failures sit on the last pages.
	var runs []checkRun
	for i := range 250 {
		runs = append(runs, run(fmt.Sprintf("run%d", i), "success"))
	}
	runs[249] = run("last", "failure")
	var statuses []commitStatus
	for i := range 130 {
		statuses = append(statuses, status(fmt.Sprintf("st%d", i), "success"))
	}
	statuses[129] = status("laststatus", "error")

	var mu sync.Mutex
	pages := map[string][]string{}
	inner := http.NewServeMux()
	serveCI(t, inner, "big", runs, statuses)
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		pages[r.URL.Path] = append(pages[r.URL.Path], r.URL.Query().Get("page"))
		mu.Unlock()
		inner.ServeHTTP(w, r)
	})
	c := tokenClient(t, mux)

	got, err := c.CI(context.Background(), testRepo, "big")
	if err != nil {
		t.Fatalf("CI: %v", err)
	}
	want := CIResult{State: CIRed, Summary: "last failure https://github.test/runs/last\nlaststatus error https://ci.test/laststatus"}
	if got != want {
		t.Errorf("CI = %+v\nwant %+v", got, want)
	}
	if p := pages["/repos/octo/widget/commits/big/check-runs"]; !slices.Equal(p, []string{"1", "2", "3"}) {
		t.Errorf("check run pages = %v, want 1 2 3", p)
	}
	if p := pages["/repos/octo/widget/commits/big/status"]; !slices.Equal(p, []string{"1", "2"}) {
		t.Errorf("status pages = %v, want 1 2", p)
	}
}

func TestPaginateStops(t *testing.T) {
	// A total that never is reached must not loop forever.
	calls := 0
	_, err := paginate(func(page int) ([]int, int, error) {
		calls++
		return []int{page}, 1 << 30, nil
	})
	if err == nil || calls != maxPages {
		t.Errorf("paginate: error = %v after %d calls, want an error after %d", err, calls, maxPages)
	}
	// An empty page ends the list even when the total claims more.
	items, err := paginate(func(page int) ([]int, int, error) {
		if page == 1 {
			return []int{1, 2}, 10, nil
		}
		return nil, 10, nil
	})
	if err != nil || len(items) != 2 {
		t.Errorf("paginate with a short list = %v, %v", items, err)
	}
}

func TestRerunFailed(t *testing.T) {
	var mu sync.Mutex
	var rerun []string
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/octo/widget/actions/runs", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		type wr = map[string]any
		var runs []wr
		switch q.Get("head_sha") {
		case "mixed":
			runs = []wr{
				{"id": 1, "status": "completed", "conclusion": "success"},
				{"id": 2, "status": "completed", "conclusion": "failure"},
				{"id": 3, "status": "completed", "conclusion": "cancelled"},
				{"id": 4, "status": "completed", "conclusion": "timed_out"},
				{"id": 5, "status": "completed", "conclusion": "startup_failure"},
				{"id": 6, "status": "in_progress", "conclusion": nil},
				{"id": 7, "status": "completed", "conclusion": "skipped"},
				{"id": 8, "status": "completed", "conclusion": "action_required"},
			}
		case "green":
			runs = []wr{{"id": 20, "status": "completed", "conclusion": "success"}}
		case "broken":
			runs = []wr{
				{"id": 30, "status": "completed", "conclusion": "failure"},
				{"id": 31, "status": "completed", "conclusion": "failure"},
			}
		case "many":
			// 101 runs, the failed one on the second page.
			for i := range 100 {
				runs = append(runs, wr{"id": 1000 + i, "status": "completed", "conclusion": "success"})
			}
			runs = append(runs, wr{"id": 40, "status": "completed", "conclusion": "failure"})
		}
		page, _ := strconv.Atoi(q.Get("page"))
		from, to := min((page-1)*100, len(runs)), min(page*100, len(runs))
		writeJSON(t, w, 200, map[string]any{"total_count": len(runs), "workflow_runs": runs[from:to]})
	})
	mux.HandleFunc("POST /repos/octo/widget/actions/runs/{id}/rerun-failed-jobs", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		mu.Lock()
		rerun = append(rerun, id)
		mu.Unlock()
		if id == "30" {
			writeJSON(t, w, 403, map[string]any{"message": "This workflow run cannot be retried"})
			return
		}
		writeJSON(t, w, 201, map[string]any{})
	})
	c := tokenClient(t, mux)
	ctx := context.Background()
	took := func() []string {
		mu.Lock()
		defer mu.Unlock()
		out := rerun
		rerun = nil
		return out
	}

	if err := c.RerunFailed(ctx, testRepo, "mixed"); err != nil {
		t.Errorf("RerunFailed: %v", err)
	}
	if got := took(); !slices.Equal(got, []string{"2", "3", "4", "5"}) {
		t.Errorf("rerun = %v, want 2 3 4 5", got)
	}

	for _, sha := range []string{"green", "none"} {
		if err := c.RerunFailed(ctx, testRepo, sha); !errors.Is(err, ErrNoFailedRun) {
			t.Errorf("RerunFailed(%s) = %v, want ErrNoFailedRun", sha, err)
		}
	}
	if got := took(); len(got) != 0 {
		t.Errorf("rerun without a failed run = %v", got)
	}

	// One refused rerun is reported, the other run still starts.
	err := c.RerunFailed(ctx, testRepo, "broken")
	if err == nil || !strings.Contains(err.Error(), "cannot be retried") || !strings.Contains(err.Error(), "run 30") {
		t.Errorf("RerunFailed with a refused run = %v", err)
	}
	if got := took(); !slices.Equal(got, []string{"30", "31"}) {
		t.Errorf("rerun = %v, want 30 31", got)
	}

	if err := c.RerunFailed(ctx, testRepo, "many"); err != nil {
		t.Errorf("RerunFailed over two pages: %v", err)
	}
	if got := took(); !slices.Equal(got, []string{"40"}) {
		t.Errorf("rerun = %v, want 40", got)
	}
}
