package server

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/scheduler"
	"github.com/ostendorf-cloud/argus/internal/store"
)

// pollWaitSeconds is how long a runner without a job waits before it polls again.
const pollWaitSeconds = 10

// signedHandler handles a request of a device whose signature is proven.
type signedHandler func(w http.ResponseWriter, r *http.Request, dev store.DeviceInfo, body []byte)

// signed verifies the device signature over the body before it calls next.
// A bad signature answers 401, a revoked device 403.
func (s *Server) signed(next signedHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			bodyError(w, err)
			return
		}
		dev, err := s.store.GetDeviceInfo(r.Context(), api.DeviceID(r))
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusUnauthorized, "unknown device")
			return
		}
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if err := api.Verify(r, ed25519.PublicKey(dev.PublicKey), body, s.now()); err != nil {
			writeError(w, http.StatusUnauthorized, err.Error())
			return
		}
		if dev.Revoked {
			writeError(w, http.StatusForbidden, "device is revoked")
			return
		}
		next(w, r, dev, body)
	}
}

// parse reads the signed body into v. An empty body leaves v at its zero value.
func parse(w http.ResponseWriter, body []byte, v any) bool {
	if len(body) == 0 {
		return true
	}
	if err := json.Unmarshal(body, v); err != nil {
		bodyError(w, err)
		return false
	}
	return true
}

func (s *Server) enrol(w http.ResponseWriter, r *http.Request) {
	var req api.EnrolRequest
	if !decode(w, r, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	switch {
	case req.Token == "":
		writeError(w, http.StatusBadRequest, "token must not be empty")
		return
	case req.Name == "" || len(req.Name) > 100:
		writeError(w, http.StatusBadRequest, "name must have 1 to 100 characters")
		return
	case len(req.PublicKey) != ed25519.PublicKeySize:
		writeError(w, http.StatusBadRequest, "public_key must be an ed25519 public key")
		return
	case req.Slots < 0 || req.Slots > maxSlots:
		writeError(w, http.StatusBadRequest, "slots are out of range")
		return
	}
	inventory, err := json.Marshal(req.Inventory)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	id, err := s.store.Enrol(r.Context(), hashToken(req.Token),
		store.NewDevice{Name: req.Name, PublicKey: req.PublicKey, Slots: req.Slots}, inventory, s.now())
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusForbidden, "enrolment token is unknown, used or expired")
	case errors.Is(err, store.ErrExists):
		writeError(w, http.StatusConflict, "a device with this name or key exists")
	case err != nil:
		s.fail(w, r, err)
	default:
		s.log.Info("device enrolled", "device", id, "name", req.Name)
		writeJSON(w, http.StatusOK, api.EnrolResponse{DeviceID: id})
	}
}

func (s *Server) poll(w http.ResponseWriter, r *http.Request, dev store.DeviceInfo, body []byte) {
	var req api.PollRequest
	if !parse(w, body, &req) {
		return
	}
	ctx := r.Context()
	inventory, err := json.Marshal(req.Inventory)
	if err == nil {
		err = s.store.SeenDevice(ctx, dev.ID, inventory)
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	job, err := s.nextJob(ctx, dev.ID)
	if err != nil {
		// The runner polls again. A step that could not start is back in the queue.
		s.log.Warn("no job handed out", "device", dev.ID, "error", err)
	}
	resp := api.PollResponse{Job: job}
	if job == nil {
		resp.WaitSeconds = pollWaitSeconds
	}
	writeJSON(w, http.StatusOK, resp)
}

// nextJob starts the first step the scheduler gives to the device and builds its job.
// It returns nil when there is nothing to do.
func (s *Server) nextJob(ctx context.Context, deviceID string) (*api.Job, error) {
	run, err := s.assign(ctx, deviceID)
	if err != nil || run == nil {
		return nil, err
	}
	job, err := s.buildJob(ctx, *run)
	if err != nil {
		// The item is running already. It must not stay there without a run.
		reason := "job could not be built: " + err.Error()
		if ferr := s.store.FinishRunWith(ctx, run.ID, store.RunFailed, store.RunOutcome{Error: reason}); ferr != nil {
			s.log.Error("finish run", "run", run.ID, "error", ferr)
		}
		if _, aerr := s.apply(ctx, run.WorkItemID, scheduler.Event{Kind: scheduler.EventStepFailed, Reason: reason}); aerr != nil {
			s.log.Error("apply step_failed", "work_item", run.WorkItemID, "error", aerr)
		}
		return nil, err
	}
	return job, nil
}

// assign asks the scheduler what starts now, creates the run for the first assignment of
// the device and marks the step started. One mutex makes the read of the queue and the
// start of the step one unit, as scheduler.Assign demands.
func (s *Server) assign(ctx context.Context, deviceID string) (*store.Run, error) {
	s.assignMu.Lock()
	defer s.assignMu.Unlock()

	items, err := s.store.ListOpenWorkItems(ctx)
	if err != nil {
		return nil, err
	}
	devices, err := s.store.ListDevices(ctx)
	if err != nil {
		return nil, err
	}
	pauses, err := s.store.Pauses(ctx)
	if err != nil {
		return nil, err
	}
	repos, err := s.store.ListRepositories(ctx)
	if err != nil {
		return nil, err
	}
	// Stage 1: every device can work on every repository.
	all := make(map[string]bool, len(repos))
	for _, r := range repos {
		all[r.ID] = true
	}
	for i := range devices {
		devices[i].Repositories = all
	}
	for _, a := range scheduler.Assign(items, devices, pauses) {
		if a.DeviceID != deviceID {
			continue
		}
		run, err := s.store.CreateRun(ctx, a.WorkItemID, a.Step, deviceID, "", s.cfg.Lease)
		if err != nil {
			return nil, err
		}
		if _, err := s.apply(ctx, a.WorkItemID, scheduler.Event{Kind: scheduler.EventStepStarted, Time: s.now()}); err != nil {
			reason := "step did not start: " + err.Error()
			if ferr := s.store.FinishRunWith(ctx, run.ID, store.RunCancelled, store.RunOutcome{Error: reason}); ferr != nil {
				s.log.Error("finish run", "run", run.ID, "error", ferr)
			}
			return nil, err
		}
		return &run, nil
	}
	return nil, nil
}

// buildJob collects everything the runner needs for the run.
func (s *Server) buildJob(ctx context.Context, run store.Run) (*api.Job, error) {
	item, err := s.store.GetWorkItemInfo(ctx, run.WorkItemID)
	if err != nil {
		return nil, err
	}
	repo, err := s.store.GetRepository(ctx, item.RepositoryID)
	if err != nil {
		return nil, err
	}
	if item.Branch == "" {
		item.Branch = "argus/" + item.ID[:min(8, len(item.ID))]
		if err := s.store.SetBranch(ctx, item.ID, item.Branch); err != nil {
			return nil, err
		}
	}
	cards, err := s.store.ListCardsOf(ctx, item.ID)
	if err != nil {
		return nil, err
	}
	model := s.cfg.ModelImplement
	if run.Step == core.StepReview {
		model = s.cfg.ModelReview
	}
	if err := s.store.SetRunModel(ctx, run.ID, model); err != nil {
		return nil, err
	}
	token, err := s.gh.RepoToken(ctx, repo.Name)
	if err != nil {
		return nil, errors.New("no git token: " + err.Error())
	}
	return &api.Job{
		RunID: run.ID, WorkItemID: item.ID, Title: item.Title, Step: string(run.Step),
		Repository: repo.Name, CloneURL: "https://github.com/" + repo.Name + ".git",
		BaseBranch: repo.DefaultBranch, Branch: item.Branch, HeadSHA: item.HeadSHA,
		Prompt:           buildBrief(briefFor(run.Step, item, repo.DefaultBranch, cards)),
		Model:            model,
		MaxContextTokens: int64(item.Limits.MaxContextTokens),
		MaxWallSeconds:   int(s.cfg.MaxWallTime.Seconds()),
		LeaseSeconds:     int(s.cfg.Lease.Seconds()),
		Git:              api.GitToken{Token: token.Value, ExpiresAt: token.ExpiresAt},
	}, nil
}

func (s *Server) heartbeat(w http.ResponseWriter, r *http.Request, dev store.DeviceInfo, body []byte) {
	var req api.HeartbeatRequest
	if !parse(w, body, &req) {
		return
	}
	ctx := r.Context()
	id := r.PathValue("id")
	err := s.store.Heartbeat(ctx, id, dev.ID, req.SessionID, s.cfg.Lease)
	var cancel bool
	if err == nil {
		cancel, err = s.store.RecordProgress(ctx, id, store.Usage(req.Usage), req.ContextTokens)
	}
	if errors.Is(err, store.ErrNotRunning) {
		writeError(w, http.StatusConflict, "run is not running")
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, api.HeartbeatResponse{Cancel: cancel})
}

// ownRun loads a running run of the device. It answers 404 or 409 and returns false otherwise.
func (s *Server) ownRun(w http.ResponseWriter, r *http.Request, dev store.DeviceInfo) (store.RunInfo, bool) {
	run, err := s.store.GetRunInfo(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return run, false
	}
	if run.DeviceID != dev.ID || run.Status != store.RunRunning {
		writeError(w, http.StatusConflict, "run is not running on this device")
		return run, false
	}
	return run, true
}

func (s *Server) token(w http.ResponseWriter, r *http.Request, dev store.DeviceInfo, _ []byte) {
	run, ok := s.ownRun(w, r, dev)
	if !ok {
		return
	}
	item, err := s.store.GetWorkItemInfo(r.Context(), run.WorkItemID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	token, err := s.gh.RepoToken(r.Context(), item.RepositoryName)
	if err != nil {
		s.log.Warn("no git token", "repository", item.RepositoryName, "error", err)
		writeError(w, http.StatusBadGateway, "GitHub gave no token")
		return
	}
	writeJSON(w, http.StatusOK, api.GitToken{Token: token.Value, ExpiresAt: token.ExpiresAt})
}

// outcome maps the result of a session to the final run status and the scheduler event.
// errText is what the run records as its error. ok is false for an unknown outcome.
func outcome(step core.StepType, req api.FinishRequest) (status store.RunStatus, e scheduler.Event, errText string, ok bool) {
	failed := func(reason string) (store.RunStatus, scheduler.Event, string, bool) {
		return store.RunFailed, scheduler.Event{Kind: scheduler.EventStepFailed, Reason: reason}, reason, true
	}
	switch req.Outcome {
	case api.OutcomeSucceeded:
		if step == core.StepReview {
			v := scheduler.Verdict(req.Result.Verdict)
			if v != scheduler.VerdictApprove && v != scheduler.VerdictRework {
				return failed("review gave no verdict")
			}
			reason := req.Result.Summary
			for _, f := range req.Result.Findings {
				reason += "\n- " + f
			}
			return store.RunSucceeded, scheduler.Event{Kind: scheduler.EventReview, Verdict: v,
				SHA: req.HeadSHA, Reason: strings.TrimSpace(reason)}, req.Error, true
		}
		if req.HeadSHA == "" {
			return failed("step succeeded without a head commit")
		}
		return store.RunSucceeded, scheduler.Event{Kind: scheduler.EventStepSucceeded, SHA: req.HeadSHA}, req.Error, true
	case api.OutcomeAsked:
		if strings.TrimSpace(req.Result.Question) == "" {
			return failed("agent asked without a question")
		}
		return store.RunSucceeded, scheduler.Event{Kind: scheduler.EventAsked, Reason: req.Result.Question}, req.Error, true
	case api.OutcomeOverBudget:
		return store.RunOverBudget, scheduler.Event{Kind: scheduler.EventOverBudget, Reason: req.Error}, req.Error, true
	case api.OutcomeFailed:
		return store.RunFailed, scheduler.Event{Kind: scheduler.EventStepFailed, Reason: req.Error}, req.Error, true
	case api.OutcomeCancelled:
		return store.RunCancelled, scheduler.Event{Kind: scheduler.EventStepFailed, Reason: "run cancelled"}, req.Error, true
	}
	return "", scheduler.Event{}, "", false
}

func (s *Server) finish(w http.ResponseWriter, r *http.Request, dev store.DeviceInfo, body []byte) {
	var req api.FinishRequest
	if !parse(w, body, &req) {
		return
	}
	run, ok := s.ownRun(w, r, dev)
	if !ok {
		return
	}
	status, e, errText, ok := outcome(run.Step, req)
	if !ok {
		writeError(w, http.StatusBadRequest, "unknown outcome")
		return
	}
	ctx := r.Context()
	result, err := json.Marshal(req.Result)
	if err == nil {
		err = s.store.FinishRunWith(ctx, run.ID, status, store.RunOutcome{Usage: store.Usage(req.Usage),
			SessionID: req.SessionID, ContextTokens: req.ContextTokens, Result: result, Error: errText})
	}
	if errors.Is(err, store.ErrNotRunning) {
		writeError(w, http.StatusConflict, "run is not running")
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.stepEnded(ctx, run.WorkItemID, e)
	w.WriteHeader(http.StatusNoContent)
}

// stepEnded applies the event of a finished run. When the scheduler rejects it, for
// example a review of a stale commit, the step counts as failed with that reason, so the
// item never stays in running without a run. An item that is done or cancelled is left alone.
func (s *Server) stepEnded(ctx context.Context, itemID string, e scheduler.Event) {
	_, err := s.apply(ctx, itemID, e)
	if err == nil {
		return
	}
	item, gerr := s.store.GetWorkItem(ctx, itemID)
	if gerr == nil && (item.Phase == core.PhaseDone || item.Phase == core.PhaseCancelled) {
		return
	}
	if e.Kind != scheduler.EventStepFailed && gerr == nil {
		s.log.Warn("event rejected, step counts as failed", "work_item", itemID, "event", e.Kind, "error", err)
		_, err = s.apply(ctx, itemID, scheduler.Event{Kind: scheduler.EventStepFailed, Reason: err.Error()})
	}
	if err != nil {
		s.log.Error("apply event of a finished run", "work_item", itemID, "event", e.Kind, "error", err)
	}
}
