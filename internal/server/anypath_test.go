package server

import (
	"net/http"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/api"
)

// TestAReadySliceMayNameTheWholeRepositoryOnlyAlone refuses "." next to other planned paths, as
// a slice of a plan does, and takes it as the single path.
func TestAReadySliceMayNameTheWholeRepositoryOnlyAlone(t *testing.T) {
	e := newEnv(t)
	body := func(paths ...string) api.NewWorkItem {
		return api.NewWorkItem{RepositoryID: e.repo().ID, Title: "Change everything", Body: "b", ReadySlice: true,
			CommitType: "feat", PlannedPaths: paths}
	}
	e.must(http.StatusBadRequest, http.MethodPost, "/api/v1/work-items", body(".", "internal/foo"), nil)
	e.must(http.StatusBadRequest, http.MethodPost, "/api/v1/work-items", body("internal/foo", " . "), nil)
	var item api.WorkItem
	e.must(http.StatusOK, http.MethodPost, "/api/v1/work-items", body("."), &item)
}
