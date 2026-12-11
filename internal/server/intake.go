package server

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/intake"
	"github.com/ostendorf-cloud/argus/internal/store"
)

// intakeListBody is how many characters of a body the list of items shows.
const intakeListBody = 600

// intakeRoutes registers the owner routes of the intake.
func (s *Server) intakeRoutes(mux *http.ServeMux) {
	route(mux, "GET /api/v1/intake/sources", (*wsCtx).listIntakeSources)
	route(mux, "POST /api/v1/intake/sources", (*wsCtx).createIntakeSource)
	route(mux, "PATCH /api/v1/intake/sources/{id}", (*wsCtx).patchIntakeSource)
	route(mux, "DELETE /api/v1/intake/sources/{id}", (*wsCtx).deleteIntakeSource)
	route(mux, "POST /api/v1/intake/sources/{id}/key", (*wsCtx).rotateIntakeKey)
	route(mux, "DELETE /api/v1/intake/sources/{id}/key", (*wsCtx).revokeIntakeKey)
	route(mux, "GET /api/v1/intake/items", (*wsCtx).listIntakeItems)
	route(mux, "GET /api/v1/intake/items/{id}", (*wsCtx).getIntakeItem)
	route(mux, "POST /api/v1/intake/items/{id}/accept", (*wsCtx).acceptIntakeItem)
	route(mux, "POST /api/v1/intake/items/{id}/reject", (*wsCtx).rejectIntakeItem)
	route(mux, "GET /api/v1/intake/summary", (*wsCtx).intakeSummary)
}

// ---- conversions --------------------------------------------------------------------

// githubSettings reads the settings of a github_issues source. A row that does not parse has
// no label, so it takes nothing.
func githubSettings(raw json.RawMessage) intake.GitHubSettings {
	var g intake.GitHubSettings
	_ = json.Unmarshal(raw, &g)
	return g
}

// intakeViews holds what the conversion of a source needs.
type intakeViews struct {
	repoNames map[string]string
	// noIssues holds the names of the repositories whose webhook lacks the event issues.
	noIssues map[string]string
}

func (s *wsCtx) intakeViews(ctx context.Context) (intakeViews, error) {
	repos, err := s.store.ListRepositories(ctx)
	if err != nil {
		return intakeViews{}, err
	}
	v := intakeViews{repoNames: map[string]string{}, noIssues: map[string]string{}}
	for _, r := range repos {
		v.repoNames[r.ID] = r.Name
	}
	hooks, err := s.store.ListWebhooks(ctx)
	if err != nil {
		return intakeViews{}, err
	}
	for _, h := range hooks {
		if h.GitHubHookID != nil && !h.IssuesEvent {
			if name, ok := v.repoNames[h.RepositoryID]; ok {
				v.noIssues[h.RepositoryID] = name
			}
		}
	}
	return v, nil
}

func (v intakeViews) source(x store.IntakeSource) api.IntakeSource {
	out := api.IntakeSource{ID: x.ID, Kind: x.Kind, Name: x.Name, RepositoryID: x.RepositoryID,
		RepositoryName: v.repoNames[x.RepositoryID], Mode: x.Mode, State: x.State, HasKey: x.HasKey,
		KeyHint: x.KeyHint, KeyCreatedAt: x.KeyCreatedAt, NewItems: x.NewItems, CreatedAt: x.CreatedAt,
		HooksWithoutIssues: []string{},
		Skipped:            api.IntakeSkipped{Count: x.Skipped.Count, Reason: x.Skipped.Reason, At: x.Skipped.At, Link: x.Skipped.Link}}
	if x.Kind == intake.KindGitHubIssues {
		g := githubSettings(x.Settings)
		if g.Repositories == nil {
			g.Repositories = []string{}
		}
		out.GitHub = &api.IntakeGitHubSettings{Label: g.Label, Repositories: g.Repositories, OtherAuthors: g.OtherAuthors}
		for id, name := range v.noIssues {
			if g.Applies(id) {
				out.HooksWithoutIssues = append(out.HooksWithoutIssues, name)
			}
		}
		slices.Sort(out.HooksWithoutIssues)
	}
	return out
}

// toIntakeItem converts an item. A list cuts the body, the detail does not.
func toIntakeItem(i store.IntakeItem, cut bool) api.IntakeItem {
	out := api.IntakeItem{ID: i.ID, SourceID: i.SourceID, SourceName: i.SourceName, SourceKind: i.SourceKind,
		RepositoryID: i.RepositoryID, RepositoryName: i.RepositoryName, ExternalID: i.ExternalID, Title: i.Title,
		Body: i.Body, Link: i.Link, State: i.State, WorkItemID: i.WorkItemID, ReceivedAt: i.ReceivedAt,
		DecidedAt: i.DecidedAt, IgnoredUpdates: i.IgnoredCount, Version: i.Version}
	if cut && utf8.RuneCountInString(i.Body) > intakeListBody {
		out.Body = string([]rune(i.Body)[:intakeListBody])
		out.BodyTruncated = true
	}
	return out
}

// decodeStrict reads the JSON body into v and refuses unknown fields and data after the object.
// It answers the request and returns false on an error.
func decodeStrict(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		bodyError(w, err)
		return false
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "invalid JSON body: data after the object")
		return false
	}
	return true
}

// autoWithStrangers reports whether a request asks for the mode auto together with issues of
// other authors.
func autoWithStrangers(mode string, g *api.IntakeGitHubSettings) bool {
	return mode == intake.ModeAuto && g != nil && g.OtherAuthors
}

// autoOtherAuthors refuses the mode auto together with issues of other authors: the text of a
// stranger would start a session without any look of the owner.
func autoOtherAuthors(w http.ResponseWriter) {
	writeErrorMsg(w, http.StatusBadRequest,
		"the mode auto cannot take issues of other authors: the text of a stranger would start a plan without your look. Use the mode inbox or take only your own issues",
		core.NewMsg("err.intakeAutoOtherAuthors"))
}

// ---- the sources --------------------------------------------------------------------

func (s *wsCtx) listIntakeSources(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.ListIntakeSources(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	v, err := s.intakeViews(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, mapSlice(list, v.source))
}

// checkName trims and checks the name of a source.
func checkName(name string) (string, string) {
	name = strings.TrimSpace(name)
	switch {
	case name == "":
		return "", "name must not be empty"
	case utf8.RuneCountInString(name) > intake.MaxName:
		return "", "name must be at most 80 characters"
	case strings.ContainsAny(name, "\r\n"):
		return "", "name must be one line"
	}
	return name, ""
}

// githubSettingsFrom checks the settings of a request against the registered repositories.
func (s *wsCtx) githubSettingsFrom(ctx context.Context, in *api.IntakeGitHubSettings) (intake.GitHubSettings, string, error) {
	if in == nil {
		return intake.GitHubSettings{}, "github settings are required for the kind github_issues", nil
	}
	g := intake.GitHubSettings{Label: in.Label, Repositories: in.Repositories, OtherAuthors: in.OtherAuthors}
	if err := g.Clean(); err != nil {
		return g, err.Error(), nil
	}
	for _, id := range g.Repositories {
		if _, err := s.store.GetRepository(ctx, id); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return g, "repositories names a repository that is not registered: " + id, nil
			}
			return g, "", err
		}
	}
	return g, "", nil
}

func (s *wsCtx) createIntakeSource(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var req api.NewIntakeSource
	if !decodeStrict(w, r, &req) {
		return
	}
	name, bad := checkName(req.Name)
	if bad == "" && !intake.ValidKind(req.Kind) {
		bad = "kind must be api or github_issues"
	}
	if req.Mode == "" {
		req.Mode = intake.ModeInbox
	}
	if bad == "" && !intake.ValidMode(req.Mode) {
		bad = "mode must be inbox or auto"
	}
	if bad != "" {
		writeError(w, http.StatusBadRequest, bad)
		return
	}
	if autoWithStrangers(req.Mode, req.GitHub) {
		autoOtherAuthors(w)
		return
	}
	x := store.IntakeSource{Kind: req.Kind, Name: name, Mode: req.Mode, State: intake.SourceActive}
	var keyHash []byte
	var key string
	switch req.Kind {
	case intake.KindAPI:
		if _, err := s.store.GetRepository(ctx, req.RepositoryID); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				writeError(w, http.StatusBadRequest, "repository_id names no repository: an api source targets one registered repository")
				return
			}
			s.fail(w, r, err)
			return
		}
		x.RepositoryID = req.RepositoryID
		key, keyHash = intake.NewKey()
	case intake.KindGitHubIssues:
		g, msg, err := s.githubSettingsFrom(ctx, req.GitHub)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if msg != "" {
			writeError(w, http.StatusBadRequest, msg)
			return
		}
		x.Settings, _ = json.Marshal(g)
	}
	created, err := s.store.CreateIntakeSource(ctx, x, keyHash, intake.KeyHint(key))
	if errors.Is(err, store.ErrIntakeAutoOtherAuthors) {
		autoOtherAuthors(w)
		return
	}
	if errors.Is(err, store.ErrExists) {
		writeError(w, http.StatusConflict, "a source with this name exists")
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	v, err := s.intakeViews(ctx)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, api.IntakeSourceCreated{IntakeSource: v.source(created), Key: key})
}

func (s *wsCtx) patchIntakeSource(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := r.PathValue("id")
	var req api.IntakeSourcePatch
	if !decodeStrict(w, r, &req) {
		return
	}
	cur, err := s.store.GetIntakeSource(ctx, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// The mode and the switch for other authors that would stand after the change.
	mode, authors := cur.Mode, githubSettings(cur.Settings).OtherAuthors
	if req.Mode != nil {
		mode = *req.Mode
	}
	if req.GitHub != nil {
		authors = req.GitHub.OtherAuthors
	}
	if cur.Kind == intake.KindGitHubIssues && mode == intake.ModeAuto && authors {
		autoOtherAuthors(w)
		return
	}
	var p store.IntakeSourcePatch
	if req.Name != nil {
		name, bad := checkName(*req.Name)
		if bad != "" {
			writeError(w, http.StatusBadRequest, bad)
			return
		}
		p.Name = &name
	}
	if req.Mode != nil {
		if !intake.ValidMode(*req.Mode) {
			writeError(w, http.StatusBadRequest, "mode must be inbox or auto")
			return
		}
		p.Mode = req.Mode
	}
	if req.State != nil {
		if !intake.ValidSourceState(*req.State) {
			writeError(w, http.StatusBadRequest, "state must be active or paused")
			return
		}
		p.State = req.State
	}
	if req.RepositoryID != nil {
		if cur.Kind != intake.KindAPI {
			writeError(w, http.StatusBadRequest, "only an api source has a fixed repository")
			return
		}
		if _, err := s.store.GetRepository(ctx, *req.RepositoryID); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				writeError(w, http.StatusBadRequest, "repository_id names no repository")
				return
			}
			s.fail(w, r, err)
			return
		}
		p.RepositoryID = req.RepositoryID
	}
	if req.GitHub != nil {
		if cur.Kind != intake.KindGitHubIssues {
			writeError(w, http.StatusBadRequest, "only a github_issues source has github settings")
			return
		}
		g, msg, err := s.githubSettingsFrom(ctx, req.GitHub)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if msg != "" {
			writeError(w, http.StatusBadRequest, msg)
			return
		}
		p.Settings, _ = json.Marshal(g)
	}
	updated, err := s.store.UpdateIntakeSource(ctx, id, p)
	if errors.Is(err, store.ErrIntakeAutoOtherAuthors) {
		autoOtherAuthors(w)
		return
	}
	if errors.Is(err, store.ErrExists) {
		writeError(w, http.StatusConflict, "a source with this name exists")
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeIntakeSource(w, r, updated, http.StatusOK)
}

func (s *wsCtx) writeIntakeSource(w http.ResponseWriter, r *http.Request, x store.IntakeSource, status int) {
	v, err := s.intakeViews(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, status, v.source(x))
}

func (s *wsCtx) deleteIntakeSource(w http.ResponseWriter, r *http.Request) {
	if err := s.store.DeleteIntakeSource(r.Context(), r.PathValue("id")); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *wsCtx) rotateIntakeKey(w http.ResponseWriter, r *http.Request) {
	key, hash := intake.NewKey()
	x, err := s.store.SetIntakeKey(r.Context(), r.PathValue("id"), hash, intake.KeyHint(key))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	v, err := s.intakeViews(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, api.IntakeKey{Source: v.source(x), Key: key})
}

func (s *wsCtx) revokeIntakeKey(w http.ResponseWriter, r *http.Request) {
	x, err := s.store.SetIntakeKey(r.Context(), r.PathValue("id"), nil, "")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeIntakeSource(w, r, x, http.StatusOK)
}

// ---- the items ----------------------------------------------------------------------

func (s *wsCtx) listIntakeItems(w http.ResponseWriter, r *http.Request) {
	var all bool
	switch r.URL.Query().Get("state") {
	case "", "new":
	case "all":
		all = true
	default:
		writeError(w, http.StatusBadRequest, "state must be new or all")
		return
	}
	list, err := s.store.ListIntakeItems(r.Context(), all)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, mapSlice(list, func(i store.IntakeItem) api.IntakeItem { return toIntakeItem(i, true) }))
}

func (s *wsCtx) getIntakeItem(w http.ResponseWriter, r *http.Request) {
	item, err := s.store.GetIntakeItem(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toIntakeItem(item, false))
}

func (s *wsCtx) intakeSummary(w http.ResponseWriter, r *http.Request) {
	n, err := s.store.CountNewIntakeItems(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, api.IntakeSummary{New: n})
}

// intakeDecided answers an item that is not new.
func intakeDecided(w http.ResponseWriter) {
	writeError(w, http.StatusConflict, "the item is not new: it was decided or the outside item stopped qualifying")
}

func (s *wsCtx) acceptIntakeItem(w http.ResponseWriter, r *http.Request) {
	if !s.requireSetup(w, r) {
		return
	}
	var req api.IntakeAccept
	if !decodeStrict(w, r, &req) {
		return
	}
	if req.Version < 1 {
		writeError(w, http.StatusBadRequest, "version is required: send the version of the item you saw")
		return
	}
	priority := int(core.PriorityNormal)
	if req.Priority != nil {
		priority = *req.Priority
	}
	if priority < int(core.PriorityLow) || priority > int(core.PriorityHigh) {
		writeError(w, http.StatusBadRequest, "priority must be 0, 1 or 2")
		return
	}
	work, item, err := s.store.AcceptIntakeItem(r.Context(), r.PathValue("id"), core.Priority(priority), req.Version)
	switch {
	case errors.Is(err, store.ErrIntakeDecided):
		intakeDecided(w)
		return
	case errors.Is(err, store.ErrIntakeChanged):
		writeErrorMsg(w, http.StatusConflict, "the item changed after you saw it: look at the new text and accept again",
			core.NewMsg("err.intakeChanged"))
		return
	case errors.Is(err, store.ErrIntakeRepository):
		writeError(w, http.StatusConflict, "the repository of the item is not registered any more")
		return
	case err != nil:
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, api.IntakeAccepted{Item: toIntakeItem(item, false), WorkItem: toWorkItem(work)})
}

func (s *wsCtx) rejectIntakeItem(w http.ResponseWriter, r *http.Request) {
	item, err := s.store.RejectIntakeItem(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrIntakeDecided) {
		intakeDecided(w)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toIntakeItem(item, false))
}

// intakeDetail adds where a work item came from, when it came from an intake item.
func (s *wsCtx) intakeDetail(ctx context.Context, workItemID string, d *api.WorkItemDetail) error {
	item, err := s.store.IntakeItemOfWorkItem(ctx, workItemID)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	d.Intake = &api.IntakeOrigin{SourceName: item.SourceName, SourceKind: item.SourceKind, ExternalID: item.ExternalID, Link: item.Link}
	return nil
}

// ---- the route of an api source -----------------------------------------------------

// intakeFailsPerMinute is how many failed key checks one remote address may make per minute.
const intakeFailsPerMinute = 20

// remoteHost is the address the connection comes from, without the port. Behind a proxy it is
// the proxy, so the limit then counts all clients of that proxy together.
func remoteHost(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// bearerKey reads the key of the header "Authorization: Bearer <key>".
func bearerKey(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if len(h) > 7 && strings.EqualFold(h[:7], "bearer ") {
		return strings.TrimSpace(h[7:])
	}
	return ""
}

// receiveIntake takes one item from an api source. The key of the source authenticates the
// call. The source is found by its id, its key is checked, and only then is anything of the
// workspace read. An unknown source is 404, a wrong or missing key 401. The requests per
// source are counted like the deliveries of a hook, so a leaked key cannot flood the inbox.
func (s *Server) receiveIntake(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := r.PathValue("source")
	route, err := s.db.IntakeRouteByID(ctx, id)
	known := err == nil && route.Kind == intake.KindAPI
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		s.log.Error("intake: find the source", "error", err)
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	// The key is checked first, and an unknown source answers like a wrong key, so the route
	// does not tell which ids exist. The compare runs against a dummy hash for an unknown id.
	want := route.KeyHash
	if !known || want == nil {
		want = make([]byte, len(intake.HashKey("")))
	}
	key := bearerKey(r)
	if key == "" || subtle.ConstantTimeCompare(intake.HashKey(key), want) != 1 || !known || route.KeyHash == nil {
		// A failed check counts against the remote address, not against the source, so
		// someone who guesses cannot use up the budget of the real caller.
		if !s.intakeFails.allow(remoteHost(r), s.now()) {
			w.Header().Set("Retry-After", "60")
			writeError(w, http.StatusTooManyRequests, "too many failed attempts: wait a minute")
			return
		}
		w.Header().Set("WWW-Authenticate", "Bearer")
		writeError(w, http.StatusUnauthorized, "the key is missing or wrong, or the source does not exist: send the key as \"Authorization: Bearer <key>\"")
		return
	}
	if !s.intakeRate.allow(id, s.now()) {
		w.Header().Set("Retry-After", "60")
		writeError(w, http.StatusTooManyRequests, "too many requests")
		return
	}
	var in intake.Incoming
	if !decodeStrict(w, r, &in) {
		return
	}
	if err := in.Clean(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	ws, err := s.db.GetWorkspace(ctx, route.WorkspaceID)
	if err != nil || ws.State != store.WorkspaceActive {
		writeError(w, http.StatusConflict, "the workspace does not take work now")
		return
	}
	st := s.db.Workspace(route.WorkspaceID)
	src, err := st.GetIntakeSource(ctx, id)
	if err != nil {
		s.log.Error("intake: read the source", "workspace", route.WorkspaceID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	if src.State != intake.SourceActive {
		writeError(w, http.StatusConflict, "the source is paused")
		return
	}
	if _, err := st.GetRepository(ctx, src.RepositoryID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusConflict, "the repository of the source is not registered any more")
			return
		}
		s.log.Error("intake: read the repository", "workspace", route.WorkspaceID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	outcome, item, err := st.ReceiveIntake(ctx, src.ID, src.RepositoryID, in, false)
	if err != nil {
		s.log.Error("intake: store the item", "workspace", route.WorkspaceID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	if outcome == intake.Refused {
		w.Header().Set("Retry-After", "3600")
		writeError(w, http.StatusTooManyRequests, "the source holds the maximum of 200 new items: accept or reject some, then send again")
		return
	}
	item = s.intakeAuto(ctx, st, src, item)
	status := http.StatusOK
	if outcome == intake.Created {
		status = http.StatusCreated
	}
	writeJSON(w, status, api.IntakeReceipt{ID: item.ID, Status: string(outcome), State: item.State, WorkItemID: item.WorkItemID})
}

// intakeAuto accepts a new item of a source in the mode auto. It leaves the item new, in the
// inbox, when the setup is incomplete or the repository is gone. It returns the item as it is
// afterwards. An error is logged: the item stays safe in the inbox.
func (s *Server) intakeAuto(ctx context.Context, st *store.Store, src store.IntakeSource, item store.IntakeItem) store.IntakeItem {
	if src.Mode != intake.ModeAuto || item.State != intake.ItemNew {
		return item
	}
	ok, err := st.SetupComplete(ctx)
	if err != nil {
		s.log.Error("intake: read the setup", "workspace", st.WorkspaceID(), "error", err)
		return item
	}
	if !ok {
		return item
	}
	// Never for a source that takes the issues of strangers, whatever its stored mode says.
	if src.Kind == intake.KindGitHubIssues && githubSettings(src.Settings).OtherAuthors {
		return item
	}
	_, accepted, err := st.AcceptIntakeItem(ctx, item.ID, core.PriorityNormal, 0)
	switch {
	case err == nil:
		return accepted
	case errors.Is(err, store.ErrIntakeDecided), errors.Is(err, store.ErrIntakeRepository):
		if cur, gerr := st.GetIntakeItem(ctx, item.ID); gerr == nil {
			return cur
		}
	default:
		s.log.Error("intake: accept an item of a source in the mode auto", "workspace", st.WorkspaceID(), "error", err)
	}
	return item
}
