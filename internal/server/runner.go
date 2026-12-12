package server

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/github"
	"github.com/ostendorf-cloud/argus/internal/knowledge"
	"github.com/ostendorf-cloud/argus/internal/scheduler"
	"github.com/ostendorf-cloud/argus/internal/store"
)

const (
	// pollWaitSeconds is how long a runner without a job waits before it polls again.
	pollWaitSeconds = 10
	// tokenTimeout bounds the mint of a git token inside a runner request.
	tokenTimeout = 15 * time.Second
	// finishTimeout bounds the work of a finish after the runner may be gone.
	finishTimeout = 30 * time.Second
)

// replayGuard remembers the signatures of accepted runner requests, so a recorded request
// cannot be sent again while its signature time is still inside the allowed clock skew.
// It lives in memory: after a restart a signature of the last minutes works once more.
type replayGuard struct {
	mu     sync.Mutex
	seen   map[string]time.Time // device id and signature -> when the entry may go
	pruned time.Time
}

// fresh records the signature and reports whether it is new.
func (g *replayGuard) fresh(deviceID, signature string, now time.Time) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.seen == nil {
		g.seen = map[string]time.Time{}
	}
	if now.Sub(g.pruned) >= time.Minute {
		for k, until := range g.seen {
			if !now.Before(until) {
				delete(g.seen, k)
			}
		}
		g.pruned = now
	}
	key := deviceID + "\n" + signature
	if until, ok := g.seen[key]; ok && now.Before(until) {
		return false
	}
	// A signature is valid from one skew before to one skew after its time.
	g.seen[key] = now.Add(2 * api.MaxClockSkew)
	return true
}

// signedHandler handles a request of a device whose signature is proven. It runs in the
// workspace of the device.
type signedHandler func(s *wsCtx, w http.ResponseWriter, r *http.Request, dev store.DeviceInfo, body []byte)

// signed verifies the device signature over the body before it calls next. The device names
// its workspace by existing in it, so every runner route runs in the workspace of the device.
// A bad or repeated signature answers 401, a revoked device 403.
func (s *Server) signed(next signedHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			bodyError(w, err)
			return
		}
		dev, workspaceID, err := s.db.DeviceByID(r.Context(), api.DeviceID(r))
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusUnauthorized, "unknown device")
			return
		}
		if err != nil {
			s.fail(w, r, err)
			return
		}
		now := s.now()
		if err := api.Verify(r, ed25519.PublicKey(dev.PublicKey), body, now); err != nil {
			writeError(w, http.StatusUnauthorized, err.Error())
			return
		}
		if !s.replays.fresh(dev.ID, r.Header.Get(api.HeaderSignature), now) {
			writeError(w, http.StatusUnauthorized, "signature was used before, sign the request again")
			return
		}
		if dev.Revoked {
			writeError(w, http.StatusForbidden, "device is revoked")
			return
		}
		// Only a proven device binds the workspace. Making the client can refresh a token, and a
		// request that proved nothing must not trigger that.
		ws, err := s.wsOf(r.Context(), workspaceID)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		next(ws, w, r, dev, body)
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
	name, nameOK := deviceName(req.Name)
	req.Name = name
	switch {
	case req.Token == "":
		writeError(w, http.StatusBadRequest, "token must not be empty")
		return
	case !nameOK:
		writeError(w, http.StatusBadRequest, "name must have 1 to 64 characters and no control characters")
		return
	case len(req.PublicKey) != ed25519.PublicKeySize:
		writeError(w, http.StatusBadRequest, "public_key must be an ed25519 public key")
		return
	case req.Slots < 0 || req.Slots > maxSlots:
		writeError(w, http.StatusBadRequest, "slots are out of range")
		return
	}
	inventory, err := json.Marshal(boundInventory(req.Inventory))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	id, err := s.db.Enrol(r.Context(), hashToken(req.Token),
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

func (s *wsCtx) poll(w http.ResponseWriter, r *http.Request, dev store.DeviceInfo, body []byte) {
	var req api.PollRequest
	if !parse(w, body, &req) {
		return
	}
	began := time.Now()
	ctx := r.Context()
	inventory, err := json.Marshal(boundInventory(req.Inventory))
	if err == nil {
		err = s.store.SeenDevice(ctx, dev.ID, inventory)
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// The inventory is stored, so the device shows up with its versions. It gets no job.
	if p := s.protocolOf(req.Inventory); p.State != api.ProtocolOK {
		s.refuseProtocol(w, p)
		return
	}
	var job *api.Job
	held := false
	if s.state == store.WorkspaceActive {
		if req.LongPoll {
			job, held, err = s.holdPoll(ctx, r, dev.ID)
		} else {
			// The concept read and the assignment end before the write timeout, with a margin.
			tryCtx, cancel := context.WithDeadline(ctx, began.Add(longPollHardLimit))
			job, err = s.nextJob(tryCtx, dev.ID)
			cancel()
		}
	}
	if err != nil {
		// The runner polls again. A step that could not start is still in the queue.
		s.logger().Warn("no job handed out", "device", dev.ID, "error", err)
	}
	resp := api.PollResponse{Job: job}
	if job == nil && held {
		// The poll waited its time. The runner asks again after a short pause.
		resp.Waited = true
	} else if job == nil {
		// Short while a decision made work due, the normal wait otherwise, see handoff.go.
		resp.WaitSeconds = s.pollWait(dev.ID)
	} else {
		s.gotJob(dev.ID)
	}
	if job != nil && (ctx.Err() != nil || time.Since(began) > longPollHardLimit || !s.deliver(w, resp)) {
		// The answer cannot reach the runner in time. The run is released at once, so another
		// poll takes the step and no attempt is counted.
		s.releaseHandout(job)
		return
	}
	if job == nil {
		writeJSON(w, http.StatusOK, resp)
	}
}

// deliver writes the answer with the job and flushes it, so a write that fails shows here.
func (s *wsCtx) deliver(w http.ResponseWriter, resp api.PollResponse) bool {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	if err := json.NewEncoder(w).Encode(resp); err != nil {
		return false
	}
	err := http.NewResponseController(w).Flush()
	return err == nil || errors.Is(err, http.ErrNotSupported)
}

// maxReleasesInARow is the number of releases of one step after which the release counts as a
// failed attempt. Releases further apart than releaseWindow are no row.
const (
	maxReleasesInARow = 3
	releaseWindow     = 10 * time.Minute
)

// countRelease counts a release of the step with the key and returns the count of the row. The
// counter starts again after a release that is older than releaseWindow and after it reached
// the limit.
func (s *wsCtx) countRelease(key string) int {
	now := s.now()
	s.releaseMu.Lock()
	defer s.releaseMu.Unlock()
	if s.releases == nil {
		s.releases = map[string]releaseNote{}
	}
	for k, n := range s.releases {
		if now.Sub(n.at) > releaseWindow {
			delete(s.releases, k)
		}
	}
	n := s.releases[key]
	n.n++
	n.at = now
	if n.n >= maxReleasesInARow {
		delete(s.releases, key)
		return n.n
	}
	s.releases[key] = n
	return n.n
}

// releaseHandout takes a job back that the answer could not carry. The run ends as cancelled
// and the work item goes back to ready without a counted attempt. A learnings step has no work
// item state, so the step itself goes back to pending and the next poll starts it again.
func (s *wsCtx) releaseHandout(job *api.Job) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	reason := "the answer with the job could not be delivered"
	if err := s.store.FinishRunWith(ctx, job.RunID, store.RunCancelled, store.RunOutcome{Error: reason}); err != nil {
		s.logger().Error("release a job that was not delivered", "run", job.RunID, "error", err)
		return
	}
	// A device whose answers never arrive would take the same step again and again. The third
	// release in a row counts as a failed attempt.
	failed := s.countRelease(job.WorkItemID+"/"+job.Step) >= maxReleasesInARow
	failure := fmt.Sprintf("the answer with the job could not be delivered %d times in a row", maxReleasesInARow)
	if job.Step == string(core.StepLearnings) {
		if failed {
			if _, err := s.store.FinishLearning(ctx, job.WorkItemID, job.RunID, store.LearningOutcome{Error: failure}); err != nil && !errors.Is(err, store.ErrLearningStale) {
				s.logger().Error("fail the learnings of a job that was not delivered", "work_item", job.WorkItemID, "error", err)
			}
			return
		}
		if err := s.store.ReleaseLearning(ctx, job.WorkItemID, job.RunID); err != nil && !errors.Is(err, store.ErrLearningStale) {
			s.logger().Error("release the learnings of a job that was not delivered", "work_item", job.WorkItemID, "error", err)
		}
		return
	}
	if failed {
		s.stepLost(ctx, job.WorkItemID, scheduler.Event{Kind: scheduler.EventStepFailed, Reason: failure})
		return
	}
	s.stepLost(ctx, job.WorkItemID, scheduler.Event{Kind: scheduler.EventStepReleased, Reason: reason})
}

// holdPoll is the poll of a runner that asked for a long poll. It looks for a job and, when
// there is none, waits until the server says work may be due or the bound passes, and looks
// again. The poll is listed before the first look, so a hint that comes during the look is not
// lost. held is true when the poll waited its time and found nothing: the answer is then the
// empty answer of a long poll. It is false when a job was found, when the poll ended early
// (a newer poll of the device, the shutdown, a cap, an error) and when the client left. An
// early end gets the normal short answer.
func (s *wsCtx) holdPoll(ctx context.Context, r *http.Request, deviceID string) (job *api.Job, held bool, err error) {
	stop := s.pollStopChan()
	select {
	case <-stop:
		job, err = s.nextJob(ctx, deviceID)
		return job, false, err
	default:
	}
	if s.waitingPolls.Add(1) > maxWaitingPolls {
		s.waitingPolls.Add(-1)
		job, err = s.nextJob(ctx, deviceID)
		return job, false, err
	}
	defer s.waitingPolls.Add(-1)
	w, ok := s.enlist(deviceID, maxWaitingPerWorkspace)
	if !ok {
		job, err = s.nextJob(ctx, deviceID)
		return job, false, err
	}
	defer s.delist(deviceID, w)
	s.metrics.pollWaiting(1)
	defer s.metrics.pollWaiting(-1)
	start := time.Now()
	timer := time.NewTimer(longPollBound)
	defer timer.Stop()
	for {
		// A try that a late hint started has no share in the bound of the wait. Its own deadline
		// keeps the whole request below the write timeout of the HTTP server.
		tryCtx, cancel := context.WithDeadline(ctx, start.Add(longPollHardLimit))
		job, err = s.nextJob(tryCtx, deviceID)
		late := tryCtx.Err() != nil && ctx.Err() == nil
		cancel()
		if late && job == nil {
			return nil, true, nil
		}
		if job != nil || err != nil {
			return job, false, err
		}
		// From here the request is a long one: it has its own route label, and it does not count
		// as work in flight.
		s.markLongPoll(r)
		select {
		case <-w.wake:
			s.metrics.pollWoken()
		case <-w.replaced:
			return nil, false, nil
		case <-stop:
			return nil, false, nil
		case <-ctx.Done():
			return nil, false, nil
		case <-timer.C:
			return nil, true, nil
		}
	}
}

// protocolOf relates the protocol an inventory reports to the range of this server.
func (s *Server) protocolOf(inv api.Inventory) api.DeviceProtocol {
	runner := max(inv.Protocol, 0)
	return api.DeviceProtocol{
		State:             api.ProtocolFit(runner, api.MinRunnerProtocol, api.ProtocolVersion),
		Runner:            runner,
		MinRunnerProtocol: api.MinRunnerProtocol,
		Server:            api.ProtocolVersion,
		ServerVersion:     s.cfg.Version,
	}
}

// refuseProtocol answers 426 with the range of the server and what to update.
func (s *Server) refuseProtocol(w http.ResponseWriter, p api.DeviceProtocol) {
	text := fmt.Sprintf("the runner speaks protocol %d, the server serves %d to %d: update the runner",
		p.Runner, p.MinRunnerProtocol, p.Server)
	if p.State == api.ProtocolServerTooOld {
		text = fmt.Sprintf("the runner speaks protocol %d, the server serves %d to %d: update the server",
			p.Runner, p.MinRunnerProtocol, p.Server)
	}
	writeJSON(w, http.StatusUpgradeRequired, api.ProtocolRefusal{Error: text, Reason: p.State,
		RunnerProtocol: p.Runner, MinRunnerProtocol: p.MinRunnerProtocol, ServerProtocol: p.Server, ServerVersion: p.ServerVersion})
}

// serverVersion tells a runner what the server speaks. It is unsigned and holds version
// numbers only, so `argus-runner doctor` can ask without a job and without a signature.
func (s *Server) serverVersion(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, api.ServerVersion{Version: s.cfg.Version, Protocol: api.ProtocolVersion, MinRunnerProtocol: api.MinRunnerProtocol})
}

// nextJob starts the first step the scheduler gives to the device and builds its job.
// It returns nil when there is nothing to do. One mutex makes the read of the queue and
// the start of the step one unit, as scheduler.Assign demands.
func (s *wsCtx) nextJob(ctx context.Context, deviceID string) (*api.Job, error) {
	// GitHub is read before the lock is taken, so a slow answer holds up this poll only.
	s.readPendingConcepts(ctx)
	s.assignMu.Lock()
	defer s.assignMu.Unlock()
	// An item that got a stale concept card is out of the queue now. The poll goes on to the
	// next ready item and loses no job for it.
	// An item that is held back for this poll stays in the queue, but the poll looks past it to
	// the items behind it and does not count it against the budget of skipped items.
	held := map[string]bool{}
	for skipped := 0; skipped < maxSkippedItems && len(held) <= maxHeldItems; {
		job, err := s.assignOne(ctx, deviceID, held)
		var hold *itemHeldError
		if errors.As(err, &hold) {
			held[hold.id] = true
			continue
		}
		if errors.Is(err, errItemSkipped) {
			skipped++
			continue
		}
		if job != nil || err != nil {
			return job, err
		}
		// Nothing is due for a work item. A learnings step of a finished one may use the slot.
		return s.assignLearning(ctx, deviceID)
	}
	return nil, nil
}

// maxSkippedItems bounds how many items one poll may skip.
const maxSkippedItems = 8

// maxHeldItems bounds how many items one poll may look past.
const maxHeldItems = 32

// errItemSkipped says that the item of the assignment got a card instead of a run.
var errItemSkipped = errors.New("the work item was skipped")

// itemHeldError says that the item cannot be checked in this poll and waits for the next one.
// It got no card and no run, and the poll goes on to the items behind it.
type itemHeldError struct{ id string }

func (e *itemHeldError) Error() string {
	return "the work item " + e.id + " is held back for this poll"
}

// assignOne starts the first step the scheduler gives to the device, leaving out the items in
// held. The caller holds the lock of the assignment.
func (s *wsCtx) assignOne(ctx context.Context, deviceID string, held map[string]bool) (*api.Job, error) {
	a, err := s.assignment(ctx, deviceID, held)
	if err != nil || a == nil {
		return nil, err
	}
	item, err := s.store.GetWorkItemInfo(ctx, a.WorkItemID)
	if err != nil {
		return nil, err
	}
	repo, err := s.store.GetRepository(ctx, item.RepositoryID)
	if err != nil {
		return nil, err
	}
	// An item whose pipeline breaks a rule gets the card and no run. The poll goes on.
	if scheduler.StageProblem(item.WorkItem) != "" {
		if _, err := s.apply(ctx, item.ID, scheduler.Event{Kind: scheduler.EventStepStarted, Time: s.now()}); err != nil {
			return nil, err
		}
		return nil, errItemSkipped
	}
	if s.afterAssign != nil {
		s.afterAssign()
	}
	// The profile is read once. The job is built from this copy, and the device was checked for
	// the key the scheduler saw. A profile that changed in between hands out nothing: the item
	// stays in the queue and the next poll decides again.
	profile, err := s.store.RepositoryProfile(ctx, repo.ID)
	if err != nil {
		return nil, err
	}
	if a.Step.Signs() && profile.SigningKey != a.SigningKey {
		s.logger().Info("the profile of a repository changed during the assignment, nothing is handed out",
			"work_item", item.ID, "device", deviceID)
		return nil, nil
	}
	if a.Step.Signs() {
		if err := s.deviceOffers(ctx, deviceID, profile.SigningKey); err != nil {
			s.logger().Warn("the device does not offer the key of the job, nothing is handed out", "device", deviceID, "error", err)
			return nil, nil
		}
	}
	// A concept file that was decided against another version of docs/concept.md would undo the
	// other edit without a git conflict. The owner decides, and no run exists yet.
	if a.Step.Pushes() && !item.BranchCreated {
		stale, err := s.conceptStale(ctx, item, repo)
		if err != nil {
			return nil, err
		}
		if stale {
			return nil, errItemSkipped
		}
	}
	// The token comes before the run: while GitHub is down no step starts, and no item
	// burns an attempt. Only a session that pushes gets a token that can write.
	// The lock is free while GitHub answers, so a slow token holds up this poll only. The item
	// stays reserved for the device meanwhile, and the lock is held again when the token is back.
	release := s.reserve(item.ID, deviceID)
	defer release()
	token, err := s.repoTokenUnlocked(ctx, repo.Name, a.Step.Signs())
	release()
	// Whatever happened meanwhile decides before the token does: an item that is no longer due
	// for this step gets no run and no failure, and the next poll decides again.
	if ok, cerr := s.stillAssigned(ctx, item, repo, a.Step, deviceID, profile.SigningKey); cerr != nil || !ok {
		return nil, cerr
	}
	if a.Step.Signs() {
		if now, perr := s.store.RepositoryProfile(ctx, repo.ID); perr != nil || now.SigningKey != profile.SigningKey {
			return nil, perr
		}
	}
	if err != nil {
		// A check of a plan never holds the plan gate closed: without a token it counts as failed,
		// and the gate opens or the next check follows.
		if _, ok := item.PlanStage(); ok {
			reason := "no git token for " + repo.Name + ": " + err.Error()
			if _, aerr := s.apply(ctx, item.ID, scheduler.Event{Kind: scheduler.EventStepFailed, Reason: reason}); aerr != nil {
				return nil, aerr
			}
			return nil, errItemSkipped
		}
		return nil, fmt.Errorf("no git token for %s: %w", repo.Name, err)
	}

	run, err := s.store.CreateRun(ctx, item.ID, a.Step, deviceID, "", s.cfg.Lease)
	if errors.Is(err, store.ErrNoFreeSlot) || errors.Is(err, store.ErrRunExists) {
		// Another step took the slot or the item while the token was fetched.
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if _, err := s.apply(ctx, item.ID, scheduler.Event{Kind: scheduler.EventStepStarted, Time: s.now()}); err != nil {
		reason := "step did not start: " + err.Error()
		if ferr := s.store.FinishRunWith(ctx, run.ID, store.RunCancelled, store.RunOutcome{Error: reason}); ferr != nil {
			s.logger().Error("finish run", "run", run.ID, "error", ferr)
		}
		return nil, err
	}
	job, err := s.buildJob(ctx, run, item, repo, profile, token)
	if err != nil {
		// The item is running already. It must not stay there without a run.
		reason := "job could not be built: " + err.Error()
		if ferr := s.store.FinishRunWith(ctx, run.ID, store.RunFailed, store.RunOutcome{Error: reason}); ferr != nil {
			s.logger().Error("finish run", "run", run.ID, "error", ferr)
		}
		if _, aerr := s.apply(ctx, item.ID, scheduler.Event{Kind: scheduler.EventStepFailed, Reason: reason}); aerr != nil {
			s.logger().Error("apply step_failed", "work_item", item.ID, "error", aerr)
		}
		return nil, err
	}
	return job, nil
}

// conceptReadTimeout bounds the read of one repository before an assignment.
const conceptReadTimeout = 20 * time.Second

// conceptPassTimeout bounds all reads of one pass, and maxConceptReads the repositories of it.
const (
	conceptPassTimeout = 30 * time.Second
	maxConceptReads    = 5
)

// readPendingConcepts reads again the repositories whose work items carry a concept file that
// is not written yet and have no branch, so the index is current when conceptStale compares. A
// failed or slow read is logged and leaves the index as it is. It runs without the assignment
// lock.
func (s *wsCtx) readPendingConcepts(ctx context.Context) {
	// One pass reads a few repositories for a short time at most, the concept files and the
	// pipeline files together. The start moves on in memory, so a repository whose read times out
	// does not keep the others waiting.
	ctx, stop := context.WithTimeout(ctx, conceptPassTimeout)
	defer stop()
	s.readConceptIndexes(ctx)
	s.readPipelineBlobs(ctx)
}

func (s *wsCtx) readConceptIndexes(ctx context.Context) {
	ids, err := s.store.RepositoriesWithPendingConcept(ctx)
	if err != nil {
		s.logger().Error("list the repositories with a pending concept file", "error", err)
		return
	}
	ids = s.nextConceptReads(ids, maxConceptReads)
	for _, id := range ids {
		if ctx.Err() != nil {
			return
		}
		repo, err := s.store.GetRepository(ctx, id)
		if err != nil {
			continue
		}
		rctx, cancel := context.WithTimeout(ctx, conceptReadTimeout)
		if err := s.refreshRecords(rctx, repo); err != nil {
			s.logger().Warn("read docs/concept.md before an assignment", "repository", repo.Name, "error", err)
		}
		cancel()
	}
}

// pipelineBlobMaxAge is how old a read of a pipeline file may be when the assignment compares
// against it. An older read counts as none.
const pipelineBlobMaxAge = 2 * time.Minute

// pipelineBlobMinAge is how long a read is kept before the file is read again.
const pipelineBlobMinAge = 30 * time.Second

// pipelineUnreadableAfter is how long an item may wait for a read of its pipeline file before
// the owner is told that the file could not be read.
const pipelineUnreadableAfter = 5 * time.Minute

func pipelineBlobKey(repositoryID, target string) string { return repositoryID + "\x00" + target }

// readPipelineBlobs reads the blob of every pending pipeline file at the head of the default
// branch, at most maxConceptReads files per pass. A failed or slow read is logged and keeps the
// older read, which pipelineStale then refuses when it is too old. It runs without the lock.
func (s *wsCtx) readPipelineBlobs(ctx context.Context) {
	refs, err := s.store.PendingPipelineFiles(ctx)
	if err != nil {
		s.logger().Error("list the pending pipeline files", "error", err)
		return
	}
	// A read is kept for a minimum age before the file is read again, and the reads of files that
	// no work item waits for are dropped.
	now := s.now()
	pending := make(map[string]bool, len(refs))
	due := refs[:0:0]
	s.pipelineMu.Lock()
	for _, ref := range refs {
		key := pipelineBlobKey(ref.RepositoryID, ref.Target)
		pending[key] = true
		if read, ok := s.pipelineBlobs[key]; !ok || now.Sub(read.at) >= pipelineBlobMinAge {
			due = append(due, ref)
		}
	}
	for key := range s.pipelineBlobs {
		if !pending[key] {
			delete(s.pipelineBlobs, key)
		}
	}
	// An item that was cancelled while it was held leaves its entry. It goes after a day.
	for id, since := range s.pipelineHeld {
		if now.Sub(since) > 24*time.Hour {
			delete(s.pipelineHeld, id)
		}
	}
	var pick []store.PendingPipelineFileRef
	pick, s.pipelineCursor = rotatePick(due, s.pipelineCursor, maxConceptReads)
	s.pipelineMu.Unlock()
	for _, ref := range pick {
		if ctx.Err() != nil {
			return
		}
		repo, err := s.store.GetRepository(ctx, ref.RepositoryID)
		if err != nil {
			continue
		}
		rctx, cancel := context.WithTimeout(ctx, conceptReadTimeout)
		blob, err := s.defaultBranchBlobSHA(rctx, repo, ref.Target)
		cancel()
		if err != nil {
			s.logger().Warn("read a pipeline file before an assignment", "repository", repo.Name, "file", ref.Target, "error", err)
			continue
		}
		s.pipelineMu.Lock()
		if s.pipelineBlobs == nil {
			s.pipelineBlobs = map[string]pipelineBlobRead{}
		}
		s.pipelineBlobs[pipelineBlobKey(ref.RepositoryID, ref.Target)] = pipelineBlobRead{blob: blob, at: s.now()}
		s.pipelineMu.Unlock()
	}
}

// conceptStale checks the pending concept file of a work item that has no branch yet against
// the blob of docs/concept.md in the index. readPendingConcepts read the repository just
// before. When the blob is not the one the owner decided against, the work item gets the card
// concept_stale and conceptStale reports true. It calls no GitHub, so it may run under the
// lock of the assignment.
func (s *wsCtx) conceptStale(ctx context.Context, item store.WorkItemInfo, repo store.Repository) (bool, error) {
	pending, err := s.store.PendingWorkItemFiles(ctx, item.ID)
	if err != nil {
		return false, err
	}
	var file, pipeline *store.WorkItemFile
	for i := range pending {
		switch pending[i].Kind {
		case store.FileKindConcept:
			file = &pending[i]
		case store.FileKindPipeline:
			pipeline = &pending[i]
		}
	}
	if pipeline != nil {
		if stale, err := s.pipelineStale(ctx, item, repo, *pipeline); stale || err != nil {
			return stale, err
		}
	}
	if file == nil {
		return false, nil
	}
	k, err := s.store.GetRepoKnowledge(ctx, repo.ID)
	if err != nil {
		return false, fmt.Errorf("read the index of %s: %w", repo.Name, err)
	}
	// The read turns the file to written when the same bytes reached the default branch.
	if k.ConceptBlob == file.BaseBlob || k.ConceptBlob == file.BlobSHA {
		return false, nil
	}
	reason := "docs/concept.md changed in the repository after the owner accepted the concept change"
	e := scheduler.Event{Kind: scheduler.EventConceptStale, Reason: reason, Msg: core.NewMsg("card.conceptStale")}
	if _, err := s.apply(ctx, item.ID, e); err != nil {
		return false, err
	}
	return true, nil
}

// pipelineStale compares the blob of the pipeline file at the head of the default branch with the
// blob the edit was based on. The attached file replaces the whole file, so another version
// there would be lost. The work item gets a card with two choices and pipelineStale reports
// true. It calls no GitHub: it compares with what readPipelineBlobs read before the lock. An
// item without a recent read is held back: the poll looks past it to the items behind it. After
// pipelineUnreadableAfter without a read the owner gets a card that says the file could not be
// read, with the choice to try again or to cancel.
func (s *wsCtx) pipelineStale(ctx context.Context, item store.WorkItemInfo, repo store.Repository, file store.WorkItemFile) (bool, error) {
	now := s.now()
	s.pipelineMu.Lock()
	read, ok := s.pipelineBlobs[pipelineBlobKey(repo.ID, file.Target)]
	if ok && now.Sub(read.at) <= pipelineBlobMaxAge {
		delete(s.pipelineHeld, item.ID)
		s.pipelineMu.Unlock()
	} else {
		if s.pipelineHeld == nil {
			s.pipelineHeld = map[string]time.Time{}
		}
		since, was := s.pipelineHeld[item.ID]
		if !was {
			since = now
			s.pipelineHeld[item.ID] = since
		}
		overdue := now.Sub(since) >= pipelineUnreadableAfter
		if overdue {
			delete(s.pipelineHeld, item.ID)
		}
		s.pipelineMu.Unlock()
		if !overdue {
			return false, &itemHeldError{id: item.ID}
		}
		reason := file.Target + " could not be read from the default branch"
		e := scheduler.Event{Kind: scheduler.EventFileUnreadable, Reason: reason,
			Msg: core.NewMsg("card.fileUnreadable", "file", file.Target)}
		if _, err := s.apply(ctx, item.ID, e); err != nil {
			return false, err
		}
		return true, nil
	}
	current := read.blob
	if current == file.BaseBlob || current == file.BlobSHA {
		return false, nil
	}
	reason := file.Target + " changed on the default branch after the edit was saved"
	e := scheduler.Event{Kind: scheduler.EventPipelineStale, Reason: reason,
		Msg: core.NewMsg("card.pipelineStale", "file", file.Target)}
	if _, err := s.apply(ctx, item.ID, e); err != nil {
		return false, err
	}
	return true, nil
}

// assignment asks the scheduler what starts now and returns the first step it gives to
// the device, or nil.
func (s *wsCtx) assignment(ctx context.Context, deviceID string, held map[string]bool) (*scheduler.Assignment, error) {
	items, err := s.store.ListOpenWorkItems(ctx)
	if err != nil {
		return nil, err
	}
	if len(held) > 0 {
		items = slices.DeleteFunc(items, func(w core.WorkItem) bool { return held[w.ID] })
	}
	// An item whose pipeline breaks a rule is no candidate. It gets its card here, so it never
	// uses up the skip budget of a poll and never hides the healthy items behind it.
	if items, err = s.dropBrokenItems(ctx, items); err != nil {
		return nil, err
	}
	devices, err := s.store.ListDevices(ctx)
	if err != nil {
		return nil, err
	}
	// An assignment that waits for its token is as good as started.
	s.overlayReserved(items, devices)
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
	infos, err := s.store.ListDeviceInfos(ctx)
	if err != nil {
		return nil, err
	}
	// A device of another protocol takes no work, or the scheduler would give it items
	// that no runner could fetch.
	incompatible := make(map[string]bool, len(infos))
	keys := make(map[string][]string, len(infos))
	for _, d := range infos {
		var inv api.Inventory
		_ = json.Unmarshal(d.Inventory, &inv)
		incompatible[d.ID] = s.protocolOf(inv).State != api.ProtocolOK
		keys[d.ID] = deviceKeys(inv)
	}
	for i := range devices {
		devices[i].Repositories = all
		devices[i].Incompatible = incompatible[devices[i].ID]
		devices[i].SigningKeys = keys[devices[i].ID]
	}
	// A step that pushes goes only to a device that offers the key of the profile of its
	// repository. A plan or a review signs nothing, so any device may take it.
	profiles, err := s.store.RepositoryProfiles(ctx)
	if err != nil {
		return nil, err
	}
	for i := range items {
		if items[i].Next.Signs() {
			items[i].SigningKey = profiles[items[i].RepositoryID].SigningKey
		}
	}
	for _, a := range scheduler.AssignTo(items, devices, pauses, deviceID) {
		if a.DeviceID == deviceID {
			return &a, nil
		}
	}
	return nil, nil
}

// dropBrokenItems removes the items with a pipeline problem from the candidates. A ready item
// among them gets the card of the problem. An item that waits already has its card.
func (s *wsCtx) dropBrokenItems(ctx context.Context, items []core.WorkItem) ([]core.WorkItem, error) {
	out := items[:0:0]
	for _, it := range items {
		if scheduler.StageProblem(it) == "" {
			out = append(out, it)
			continue
		}
		if it.Phase != core.PhaseReady {
			continue
		}
		if _, err := s.apply(ctx, it.ID, scheduler.Event{Kind: scheduler.EventStepStarted, Time: s.now()}); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// deviceOffers checks that a job may name the key on the device. An empty key means the first
// key of the device, which any device has. A key must be among the keys the device reported. A
// runner of protocol 1 ignores the key of a job and signs with its one key, so it may only get
// the job of a key that is its single key.
func (s *wsCtx) deviceOffers(ctx context.Context, deviceID, key string) error {
	if key == "" {
		return nil
	}
	dev, err := s.store.GetDeviceInfo(ctx, deviceID)
	if err != nil {
		return err
	}
	var inv api.Inventory
	_ = json.Unmarshal(dev.Inventory, &inv)
	keys := deviceKeys(inv)
	if !slices.Contains(keys, key) {
		return fmt.Errorf("device %s does not offer the key of the job", deviceID)
	}
	if inv.Protocol < 2 && len(keys) != 1 {
		return fmt.Errorf("device %s runs protocol %d and cannot choose between %d keys", deviceID, inv.Protocol, len(keys))
	}
	return nil
}

// buildJob collects everything the runner needs for the run. item is the state before the
// step started, which changes nothing a job reads.
func (s *wsCtx) buildJob(ctx context.Context, run store.Run, item store.WorkItemInfo, repo store.Repository, profile store.Profile, token github.Token) (*api.Job, error) {
	// A job never names a key its device was not checked for.
	if run.Step.Signs() {
		if err := s.deviceOffers(ctx, run.DeviceID, profile.SigningKey); err != nil {
			return nil, err
		}
	}
	// An own step of a refinement pipeline checks a plan. It has no branch and no fork, and it reads
	// the default branch at the commit the plan was made on, like a review job reads a commit.
	planStage := false
	if run.Step.IsOwn() {
		_, planStage = item.PlanStage()
	}
	// A fork that is gone, or no longer a fork of the repository, fails the step: nothing is
	// fetched from it and nothing is pushed to it.
	if run.Step != core.StepPlan && !planStage {
		if err := s.checkFork(ctx, repo); err != nil {
			return nil, err
		}
	}
	// A re-sign job has no session: no brief, no model, no knowledge and no references.
	if run.Step == core.StepResign {
		return s.resignJob(run, item, repo, profile, token)
	}
	// The settings of the repository are read with the repository, so a plan that was approved
	// before they changed is stopped here too.
	if run.Step.Pushes() {
		k, err := s.store.GetRepoKnowledge(ctx, repo.ID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
		existing := existingFiles{known: k.RefreshedAt != nil, agents: k.HasAgentsMD, claude: k.HasClaudeMD, link: k.HasSkillsLink}
		if why := policyRefusal(repo.Policy, item.PlannedPaths, existing); why != "" {
			return nil, errors.New(why)
		}
	}
	// A plan step changes nothing, so it has no branch.
	if item.Branch == "" && run.Step != core.StepPlan && !planStage {
		branch, err := s.pickBranch(ctx, item, repo)
		if err != nil {
			return nil, err
		}
		item.Branch = branch
	}
	cards, err := s.store.ListCardsOf(ctx, item.ID)
	if err != nil {
		return nil, err
	}
	settings, err := s.store.StepSettings(ctx)
	if err != nil {
		return nil, err
	}
	// The pipeline names the model, the effort and the extra instructions of the step. A plan
	// step runs by the refinement pipeline of the active state, every other step by the
	// pipeline stored with the slice.
	var step stepPlan
	if run.Step == core.StepPlan || planStage {
		// The refinement pipeline is stored with the work item when its first plan session
		// starts, so a state activated later changes nothing for a plan in flight.
		pl, err := s.planPipeline(ctx, item.ID, run.ID)
		if err != nil {
			return nil, err
		}
		step = resolveStep(pl, run.Step, item.StageID, settings)
	} else {
		pl, err := s.runPipeline(ctx, item.ID, run.ID)
		if err != nil {
			return nil, err
		}
		step = resolveStep(pl, run.Step, item.StageID, settings)
	}
	set := step.Setting
	if err := s.store.SetRunModel(ctx, run.ID, set.Model, set.Effort); err != nil {
		return nil, err
	}
	// The id of a step of the refinement pipeline carries a prefix: a development pipeline may use
	// the same id, and the usage and the views must not mix the two.
	stepID := step.ID
	if planStage {
		stepID = refineIDPrefix + stepID
	}
	if err := s.store.SetRunStepID(ctx, run.ID, stepID); err != nil {
		return nil, err
	}
	// The run records the configuration state that is active now, and the job names it. The
	// runner installs exactly that bundle, so the run ran with what it records.
	commit, hash, size, err := s.store.ActiveKnowledge(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.store.SetRunKnowledge(ctx, run.ID, commit, hash); err != nil {
		return nil, err
	}
	var ref *api.KnowledgeRef
	if hash != "" {
		ref = &api.KnowledgeRef{Commit: commit, Hash: hash, Size: size}
	}
	in := briefFor(briefStepOf(run.Step), item, repo.DefaultBranch, cards)
	in.Extra = step.Instructions
	if step.Own != nil {
		in.Own = &ownBrief{ID: step.Own.ID, Brief: step.Own.Brief, Write: step.Own.Access == knowledge.AccessWrite,
			Blocking: step.Own.Result == knowledge.ResultBlocking}
	}
	if in.OwnerLocale, err = s.ownerLocale(ctx); err != nil {
		return nil, err
	}
	// The records are read at job time, so a record that was replaced since the plan is not named.
	records, more, err := s.recordIndex(ctx, item.RepositoryID)
	if err != nil {
		return nil, err
	}
	var jobFiles []api.JobFile
	if run.Step == core.StepPlan {
		in.Records, in.RecordsMore = records, more
		if in.PendingRecords, err = s.store.ProposalTitles(ctx, item.RepositoryID, "accepted", store.BriefRejectedLimit); err != nil {
			return nil, err
		}
		if in.RejectedRecords, err = s.store.RejectedTitles(ctx, item.RepositoryID); err != nil {
			return nil, err
		}
	} else if !planStage {
		in.StepRecords = stepRecords(records, item.Decisions)
	}
	// The files of the plan belong to the implement and rework steps, not to an own step.
	if run.Step.Pushes() && !run.Step.IsOwn() {
		pending, err := s.store.PendingWorkItemFiles(ctx, item.ID)
		if err != nil {
			return nil, err
		}
		if in.Files, jobFiles, err = s.jobFilesOf(ctx, item, pending); err != nil {
			return nil, err
		}
	}
	// The index is read at job time, so a skill that was removed since the plan is not named.
	index, err := s.skillIndex(ctx, item.RepositoryID)
	if err != nil {
		return nil, err
	}
	if run.Step == core.StepPlan {
		in.SkillIndex = index
	} else if !planStage {
		in.Skills = skillsForStep(index, item.Skills, item.PlannedPaths)
	}
	// The plan under check, and the commit it was made on, which the job reads.
	headSHA := item.HeadSHA
	if planStage {
		row, err := s.store.LatestPlan(ctx, item.ID)
		if err != nil {
			return nil, fmt.Errorf("read the plan to check: %w", err)
		}
		if row.State != "proposed" || row.BaseSHA == "" {
			return nil, errors.New("the plan to check is not open or has no base commit")
		}
		in.PlanCheck = &planCheck{Round: row.Round, Max: item.Limits.MaxPlanRounds, Text: renderPlanForCheck(row.Plan)}
		headSHA = row.BaseSHA
	}
	if item.Attempts > 0 {
		runs, err := s.store.ListRuns(ctx, item.ID)
		if err != nil {
			return nil, err
		}
		// The newest earlier run of this step that failed tells the session what went wrong.
		for i := len(runs) - 1; i >= 0; i-- {
			r := runs[i]
			if r.ID != run.ID && r.Step == run.Step && r.Status == store.RunFailed && strings.TrimSpace(r.Error) != "" {
				in.PreviousError = r.Error
				break
			}
			if r.ID != run.ID && r.Step == run.Step {
				break
			}
		}
	}
	if run.Step == core.StepPlan {
		in.NoConceptChange, in.RecordsInConfig = !repo.Policy.WriteConcept, !repo.Policy.WriteDecisions
		// The rule about global proposals is only worth its tokens when they can be accepted.
		_, gerr := s.globalTarget(ctx)
		var noTarget *recordChoiceError
		if gerr != nil && !errors.As(gerr, &noTarget) {
			return nil, gerr
		}
		in.GlobalProposals = gerr == nil
		if err := s.planBriefInput(ctx, &in, item); err != nil {
			return nil, err
		}
		if err := s.planBriefPipelines(ctx, &in); err != nil {
			return nil, err
		}
	}
	// The plan step and the read steps of a refinement pipeline read the same repositories. A
	// failed read of the list never fails the step: it runs without references.
	var planRefs []api.JobReference
	if run.Step == core.StepPlan || planStage {
		in.PlanReferences, planRefs = s.planBriefReferences(ctx, item, repo.Name)
	}
	job := &api.Job{
		Identity: api.GitIdentity{Name: profile.GitName, Email: profile.GitEmail},
		RunID:    run.ID, WorkItemID: item.ID, Title: item.Title, Step: runnerStep(run.Step),
		Repository: repo.Name, CloneURL: "https://github.com/" + repo.Name + ".git",
		BaseBranch: repo.DefaultBranch, Branch: item.Branch, HeadSHA: headSHA,
		// The branch must not exist at the remote until a push of ours creates it.
		CreateBranch:     run.Step.Pushes() && !run.Step.IsOwn() && !item.BranchCreated,
		AllowNoChange:    run.Step == core.StepSessionWrite,
		MaxChangedLines:  item.Limits.MaxChangedLines,
		Prompt:           buildBrief(in),
		Model:            set.Model,
		Effort:           set.Effort,
		MaxContextTokens: int64(item.Limits.MaxContextTokens),
		MaxWallSeconds:   int(s.cfg.MaxWallTime.Seconds()),
		LeaseSeconds:     int(s.cfg.Lease.Seconds()),
		Git:              api.GitToken{Token: token.Value, ExpiresAt: token.ExpiresAt},
		Knowledge:        ref,
		Files:            jobFiles,
		References:       planRefs,
	}
	if run.Step != core.StepPlan && !planStage {
		job.CommitType = commitType(item.CommitType)
		// The runner fetches the branch from the fork and pushes it there. The base stays upstream.
		job.PushRepository = repo.Policy.Fork
	}
	// Only a step that pushes signs, so only its job names a key. The same steps read the
	// reference repositories of the slice. A repository removed since the plan is left out.
	if run.Step.Pushes() {
		job.SigningKey = profile.SigningKey
		if len(item.References) > 0 && !run.Step.IsOwn() {
			repos, err := s.store.ListRepositories(ctx)
			if err != nil {
				return nil, err
			}
			job.References = jobReferences(item.References, repos, repo.Name)
		}
	}
	return job, nil
}

// knowledgeBundle hands out the bundle of a state of the workspace of the device, by the
// hash that a job named. The answer is the stored bytes, unchanged, so that the runner can
// check their hash. A hash that is no valid state of this workspace is 404: the store reads
// only the rows of the workspace, so a device never gets the bundle of another one.
func (s *wsCtx) knowledgeBundle(w http.ResponseWriter, r *http.Request, _ store.DeviceInfo, body []byte) {
	var req api.KnowledgeRequest
	if !parse(w, body, &req) {
		return
	}
	if !bundleHashRE.MatchString(req.Hash) {
		writeError(w, http.StatusBadRequest, "hash must be 64 lower case hexadecimal characters")
		return
	}
	b, err := s.store.ConfigBundleByHash(r.Context(), req.Hash)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "no such bundle")
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// The builder caps the bundle. A larger row would be a defect, not an answer to send.
	if len(b) > knowledge.MaxBundle {
		s.fail(w, r, fmt.Errorf("the stored bundle %s is larger than %d bytes", req.Hash, knowledge.MaxBundle))
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Length", fmt.Sprint(len(b)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(b)
}

var bundleHashRE = regexp.MustCompile(`^[0-9a-f]{64}$`)

func (s *wsCtx) heartbeat(w http.ResponseWriter, r *http.Request, dev store.DeviceInfo, body []byte) {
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
	if err == nil {
		s.recordModelUsed(ctx, id, req.Model)
	}
	if errors.Is(err, store.ErrNotRunning) {
		writeError(w, http.StatusConflict, "run is not running")
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.recordRateLimits(ctx, dev.ID, req.RateLimits)
	writeJSON(w, http.StatusOK, api.HeartbeatResponse{Cancel: cancel})
}

// recordModelUsed stores the model id the runner saw in the stream. The id comes from a
// device, so a value that is not a plausible model id is dropped. A failure is logged only,
// because the id is a display.
func (s *wsCtx) recordModelUsed(ctx context.Context, runID, model string) {
	if model == "" || core.ValidModel(model) != nil {
		return
	}
	if err := s.store.SetRunModelUsed(ctx, runID, model); err != nil {
		s.logger().Error("record model used", "run", runID, "error", err)
	}
}

// recordRateLimits stores the limit windows of a request. A failure is logged and does not
// fail the request, because the limits are a display and the usage of the run is the work.
func (s *wsCtx) recordRateLimits(ctx context.Context, deviceID string, in []api.RateLimit) {
	if err := s.store.RecordRateLimitsAt(ctx, deviceID, storeRateLimits(in), s.now()); err != nil {
		s.logger().Error("record rate limits", "device", deviceID, "error", err)
	}
}

// storeRateLimits converts the limits of a request. It looks at no more than the number of
// windows a device keeps. The store drops names, statuses, numbers and times outside the
// allowed range, see store.CleanRateLimit.
func storeRateLimits(in []api.RateLimit) []store.RateLimit {
	var out []store.RateLimit
	for _, l := range in {
		if len(out) == store.MaxRateLimitWindows {
			break
		}
		out = append(out, store.RateLimit{Type: l.Type, Status: l.Status, Utilization: l.Utilization, ResetsAt: l.ResetsAt})
	}
	return out
}

// ownRun loads a running run of the device. It answers 404 or 409 and returns false otherwise.
func (s *wsCtx) ownRun(w http.ResponseWriter, r *http.Request, dev store.DeviceInfo) (store.RunInfo, bool) {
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

// token hands out the GitHub token of the user for the push at the end of a session. A plan
// and a review never push, so they get none from this route. The token is the personal access
// token of the user and cannot be narrowed, so it is served only while the workspace is active.
func (s *wsCtx) token(w http.ResponseWriter, r *http.Request, dev store.DeviceInfo, _ []byte) {
	switch s.state {
	case store.WorkspaceActive:
	case store.WorkspaceReauth:
		writeError(w, http.StatusConflict, "the workspace waits for a new GitHub token, no push token is given")
		return
	default:
		writeError(w, http.StatusForbidden, "the workspace is "+s.state+", no push token is given")
		return
	}
	run, ok := s.ownRun(w, r, dev)
	if !ok {
		return
	}
	if !run.Step.Signs() {
		writeError(w, http.StatusForbidden, "a "+string(run.Step)+" run gets no push token")
		return
	}
	item, err := s.store.GetWorkItemInfo(r.Context(), run.WorkItemID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// A cancelled item is cleaned up at GitHub. A push after that would bring its branch back.
	if run.CancelRequested || item.Phase == core.PhaseCancelled || item.Phase == core.PhaseDone {
		writeError(w, http.StatusConflict, "the work item is cancelled, the run gets no push token")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), tokenTimeout)
	defer cancel()
	// The fork may have changed during the session. The token for the push is not given to a
	// place that is not the fork of the repository any more.
	repo, err := s.store.GetRepository(ctx, item.RepositoryID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.checkFork(ctx, repo); err != nil {
		s.logger().Warn("no push token, the fork does not check out", "repository", repo.Name, "error", err)
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	token, err := s.gh.RepoToken(ctx, item.RepositoryName, true)
	if err != nil {
		s.logger().Warn("no git token", "repository", item.RepositoryName, "error", err)
		writeError(w, http.StatusBadGateway, "GitHub gave no token")
		return
	}
	writeJSON(w, http.StatusOK, api.GitToken{Token: token.Value, ExpiresAt: token.ExpiresAt})
}

// outcome maps the result of a session to the final run status and the scheduler event.
// errText is what the run records as its error. ok is false for an unknown outcome.
// maxChangedLines is the limit of the work item, which a plan is checked against.
func outcome(step core.StepType, req api.FinishRequest, maxChangedLines int) (status store.RunStatus, e scheduler.Event, errText string, ok bool) {
	failed := func(reason string) (store.RunStatus, scheduler.Event, string, bool) {
		return store.RunFailed, scheduler.Event{Kind: scheduler.EventStepFailed, Reason: reason}, reason, true
	}
	if step == core.StepResign {
		return resignOutcome(req)
	}
	switch req.Outcome {
	case api.OutcomeSucceeded:
		if step == core.StepPlan {
			p := req.Result.Plan
			if p == nil {
				return failed("plan step gave no plan")
			}
			if err := p.Validate(maxChangedLines); err != nil {
				return failed("plan report is invalid: " + err.Error())
			}
			return store.RunSucceeded, scheduler.Event{Kind: scheduler.EventPlanned, SHA: req.HeadSHA, Slices: len(p.Slices),
				Reason: orDefault(strings.TrimSpace(req.Result.Summary), "no summary")}, req.Error, true
		}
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
		if step.IsOwn() {
			// An own step reports the head it saw, or the new head of a push. Its verdict counts
			// when the step blocks. The scheduler reads the stage from the work item.
			reason := strings.TrimSpace(req.Result.Summary)
			for _, f := range req.Result.Findings {
				reason += "\n- " + f
			}
			return store.RunSucceeded, scheduler.Event{Kind: scheduler.EventStageDone, SHA: req.HeadSHA,
				Verdict: scheduler.Verdict(req.Result.Verdict), Reason: strings.TrimSpace(reason)}, req.Error, true
		}
		return store.RunSucceeded, scheduler.Event{Kind: scheduler.EventStepSucceeded, SHA: req.HeadSHA}, req.Error, true
	case api.OutcomeAsked:
		if strings.TrimSpace(req.Result.Question) == "" {
			return failed("agent asked without a question")
		}
		options, recommend, err := api.CleanOptions(req.Result.Options, req.Result.Recommend)
		if err != nil {
			return failed("agent asked with invalid options: " + err.Error())
		}
		return store.RunSucceeded, scheduler.Event{Kind: scheduler.EventAsked, Reason: req.Result.Question,
			Options: options, Recommend: recommend}, req.Error, true
	case api.OutcomeOverBudget:
		return store.RunOverBudget, scheduler.Event{Kind: scheduler.EventOverBudget, Reason: req.Error}, req.Error, true
	case api.OutcomeFailed:
		return store.RunFailed, scheduler.Event{Kind: scheduler.EventStepFailed, Reason: req.Error}, req.Error, true
	case api.OutcomeCancelled:
		return store.RunCancelled, scheduler.Event{Kind: scheduler.EventStepFailed, Reason: "run cancelled",
			Msg: core.NewMsg("reason.runCancelled")}, req.Error, true
	}
	return "", scheduler.Event{}, "", false
}

func (s *wsCtx) finish(w http.ResponseWriter, r *http.Request, dev store.DeviceInfo, body []byte) {
	var req api.FinishRequest
	if !parse(w, body, &req) {
		return
	}
	// A finish ends its work even when the runner hangs up in the middle: a stored run
	// without its event would leave the item running without a run.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), finishTimeout)
	defer cancel()
	run, ok := s.ownRun(w, r.WithContext(ctx), dev)
	if !ok {
		return
	}
	if run.Step == core.StepLearnings {
		s.finishLearning(ctx, w, r, dev, run, req)
		return
	}
	maxLines := core.DefaultLimits().MaxChangedLines
	if run.Step == core.StepPlan {
		item, err := s.store.GetWorkItem(ctx, run.WorkItemID)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		maxLines = item.Limits.MaxChangedLines
	}
	status, e, errText, ok := outcome(run.Step, req, maxLines)
	if !ok {
		writeError(w, http.StatusBadRequest, "unknown outcome")
		return
	}
	if e.Kind == scheduler.EventStageDone {
		e.StageID = strings.TrimPrefix(run.StepID, refineIDPrefix)
	}
	// The record comes before the end of the run. While the run is open the cleanup of a
	// cancel waits, so it never misses a branch this push created.
	if req.BranchCreated && req.Outcome == api.OutcomeSucceeded && run.Step.Pushes() {
		if err := s.store.MarkBranchCreated(ctx, run.WorkItemID); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	// The run keeps the options the server accepted and cleaned, never the raw ones.
	req.Result.Options, req.Result.Recommend = e.Options, e.Recommend
	result, err := json.Marshal(req.Result)
	if err == nil {
		s.recordModelUsed(ctx, run.ID, req.Model)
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
	s.recordRateLimits(ctx, dev.ID, req.RateLimits)
	if req.Outcome == api.OutcomeFailed && run.Step.Pushes() && strings.Contains(req.Error, api.BranchExistsMarker) {
		s.moveToNextBranch(ctx, run.WorkItemID)
	}
	if e.Kind == scheduler.EventPlanned {
		s.planEnded(ctx, run, e, *req.Result.Plan)
	} else {
		s.stepEnded(ctx, run.WorkItemID, e)
	}
	w.WriteHeader(http.StatusNoContent)
}

// stepEnded applies the event of a finished run. When the scheduler rejects it, for
// example a review of a stale commit, the step counts as failed with that reason, so the
// item never stays in running without a run. An item that is done or cancelled is left alone.
func (s *wsCtx) stepEnded(ctx context.Context, itemID string, e scheduler.Event) {
	_, err := s.apply(ctx, itemID, e)
	if err == nil {
		return
	}
	item, gerr := s.store.GetWorkItem(ctx, itemID)
	if gerr == nil && (item.Phase == core.PhaseDone || item.Phase == core.PhaseCancelled) {
		return
	}
	if e.Kind != scheduler.EventStepFailed && gerr == nil {
		s.logger().Warn("event rejected, step counts as failed", "work_item", itemID, "event", e.Kind, "error", err)
		_, err = s.apply(ctx, itemID, scheduler.Event{Kind: scheduler.EventStepFailed, Reason: err.Error()})
	}
	if err != nil {
		s.logger().Error("apply event of a finished run", "work_item", itemID, "event", e.Kind, "error", err)
	}
}
