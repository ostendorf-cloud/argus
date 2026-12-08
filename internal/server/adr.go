package server

import (
	"errors"
	"net/http"
	"strings"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/store"
)

// decisionKinds maps the kind parameter of the list to the kinds it returns. The default
// is decision, which includes the decisions promoted to an ADR. Routine approvals are asked
// for by name. A nil list means every kind.
func decisionKinds(param string) ([]string, bool) {
	switch param {
	case "", api.DecisionDecision:
		return []string{api.DecisionDecision, api.DecisionADR}, true
	case api.DecisionRoutine:
		return []string{api.DecisionRoutine}, true
	case "all":
		return nil, true
	}
	return nil, false
}

func (s *Server) listDecisions(w http.ResponseWriter, r *http.Request) {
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
			WorkItemDeleted: d.WorkItemDeleted, Kind: d.Kind, Question: d.Question, Msg: d.Msg, Answer: d.Answer, CardReason: d.CardReason, ADRID: d.ADRID,
			DecidedAt: d.DecidedAt}
	}))
}

func (s *Server) listADRs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := store.ADRFilter{Scope: q.Get("scope"), RepositoryID: q.Get("repo"), Status: q.Get("status"),
		Query: strings.TrimSpace(q.Get("q"))}
	switch f.Scope {
	case "", api.ADRScopeRepository, api.ADRScopeGlobal:
	default:
		writeError(w, http.StatusBadRequest, "scope must be repository or global")
		return
	}
	switch f.Status {
	case "", api.ADRProposed, api.ADRAccepted, api.ADRSuperseded, api.ADRRejected:
	default:
		writeError(w, http.StatusBadRequest, "status must be proposed, accepted, superseded or rejected")
		return
	}
	adrs, err := s.store.ListADRs(r.Context(), f)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, adrs)
}

func (s *Server) getADR(w http.ResponseWriter, r *http.Request) {
	a, err := s.store.GetADR(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, a)
}

func (s *Server) createADR(w http.ResponseWriter, r *http.Request) {
	var req api.NewADR
	if !decode(w, r, &req) {
		return
	}
	if err := req.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	a, err := s.store.CreateADR(r.Context(), store.NewADR{NewADR: req})
	if s.adrFailed(w, r, err) {
		return
	}
	writeJSON(w, http.StatusCreated, a)
}

func (s *Server) patchADR(w http.ResponseWriter, r *http.Request) {
	var req api.ADRPatch
	if !decode(w, r, &req) {
		return
	}
	a, err := s.store.PatchADR(r.Context(), r.PathValue("id"), req)
	if s.adrFailed(w, r, err) {
		return
	}
	writeJSON(w, http.StatusOK, a)
}

func (s *Server) acceptADR(w http.ResponseWriter, r *http.Request) {
	s.setADRStatus(w, r, api.ADRAccepted)
}

func (s *Server) rejectADR(w http.ResponseWriter, r *http.Request) {
	s.setADRStatus(w, r, api.ADRRejected)
}

func (s *Server) setADRStatus(w http.ResponseWriter, r *http.Request, status string) {
	a, err := s.store.SetADRStatus(r.Context(), r.PathValue("id"), status)
	if s.adrFailed(w, r, err) {
		return
	}
	writeJSON(w, http.StatusOK, a)
}

// adrFailed answers a store error of an ADR route and reports whether there was one.
func (s *Server) adrFailed(w http.ResponseWriter, r *http.Request, err error) bool {
	var invalid *store.ADRInvalid
	switch {
	case err == nil:
		return false
	case errors.As(err, &invalid):
		writeError(w, http.StatusBadRequest, invalid.Error())
	case errors.Is(err, store.ErrADRState):
		writeErrorMsg(w, http.StatusConflict, "the status of the ADR does not allow this change", core.NewMsg("err.adrState"))
	case errors.Is(err, store.ErrADRLocked):
		writeErrorMsg(w, http.StatusConflict, "only a proposed ADR can change its text, supersede it with a new one", core.NewMsg("err.adrLocked"))
	case errors.Is(err, store.ErrADRScope):
		writeErrorMsg(w, http.StatusConflict, "a record can only replace a record of its own scope", core.NewMsg("err.adrScope"))
	case errors.Is(err, store.ErrADRDecisionRepository):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, store.ErrADRPromoted):
		writeErrorMsg(w, http.StatusConflict, "the decision is already promoted to an ADR", core.NewMsg("err.adrPromoted"))
	default:
		s.fail(w, r, err)
	}
	return true
}
