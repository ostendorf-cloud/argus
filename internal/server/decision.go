package server

import (
	"net/http"
	"strings"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/store"
)

// decisionKinds maps the kind parameter of the list to the kinds it returns. The default
// is decision. Routine approvals are asked for by name. A nil list means every kind.
func decisionKinds(param string) ([]string, bool) {
	switch param {
	case "", api.DecisionDecision:
		return []string{api.DecisionDecision}, true
	case api.DecisionRoutine:
		return []string{api.DecisionRoutine}, true
	case "all":
		return nil, true
	}
	return nil, false
}

func (s *wsCtx) listDecisions(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	kinds, ok := decisionKinds(q.Get("kind"))
	if !ok {
		writeError(w, http.StatusBadRequest, "kind must be decision, routine or all")
		return
	}
	decisions, err := s.store.ListDecisions(r.Context(), store.DecisionFilter{
		Kinds: kinds, Query: strings.TrimSpace(q.Get("q")), RepositoryID: q.Get("repo"),
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, mapSlice(decisions, func(d store.DecisionInfo) api.Decision {
		return api.Decision{ID: d.ID, RepositoryName: d.RepositoryName, RepositoryID: d.RepositoryID, WorkItemID: d.WorkItemID,
			WorkItemDeleted: d.WorkItemDeleted, Kind: d.Kind, Question: d.Question, Msg: d.Msg, Answer: d.Answer, CardReason: d.CardReason,
			RecordWorkItemID: d.RecordWorkItemID, DecidedAt: d.DecidedAt}
	}))
}
