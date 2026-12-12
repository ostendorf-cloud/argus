package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/ghoauth"
	"github.com/ostendorf-cloud/argus/internal/sshkey"
	"github.com/ostendorf-cloud/argus/internal/store"
)

// maxProfileLabel is the longest label of an identity profile, in characters.
const maxProfileLabel = 64

// maxProfiles bounds the identity profiles of one user.
const maxProfiles = 50

// identityOf is the identity of the commits of a repository: the name and email of its profile.
func (s *wsCtx) identityOf(ctx context.Context, repositoryID string) (api.GitIdentity, error) {
	p, err := s.store.RepositoryProfile(ctx, repositoryID)
	if err != nil {
		return api.GitIdentity{}, err
	}
	return api.GitIdentity{Name: p.GitName, Email: p.GitEmail}, nil
}

// profileLabel trims a label and reports whether it is valid.
func profileLabel(label string) (string, bool) {
	label = strings.TrimSpace(label)
	if n := utf8.RuneCountInString(label); n < 1 || n > maxProfileLabel || !utf8.ValidString(label) {
		return "", false
	}
	if strings.ContainsFunc(label, unicode.IsControl) {
		return "", false
	}
	return label, true
}

// profileFields checks the input of a profile. It answers the request and returns false when a
// field is refused. A user who signed in with GitHub must pick a verified address of the
// account, which is checked at GitHub now.
func (s *wsCtx) profileFields(w http.ResponseWriter, r *http.Request, in api.IdentityProfileInput) (store.ProfileFields, bool) {
	label, ok := profileLabel(in.Label)
	if !ok {
		writeErrorMsg(w, http.StatusBadRequest, "the label needs 1 to 64 characters and no control character", core.NewMsg("err.labelInvalid"))
		return store.ProfileFields{}, false
	}
	id := api.GitIdentity{Name: strings.TrimSpace(in.GitName), Email: strings.TrimSpace(in.GitEmail)}
	if err := ValidGitIdentity(id); err != nil {
		writeErrorMsg(w, http.StatusBadRequest, err.Error(), core.NewMsg("err.identityInvalid", "reason", err.Error()))
		return store.ProfileFields{}, false
	}
	key := ""
	if text := strings.TrimSpace(in.SigningKey); text != "" {
		if key, ok = sshkey.Normalize(text); !ok {
			writeErrorMsg(w, http.StatusBadRequest, "the signing key is not a public key line such as ssh-ed25519 AAAA...", core.NewMsg("err.keyInvalid"))
			return store.ProfileFields{}, false
		}
	}
	if isGitHubUser(r) {
		list, ok := s.verifiedEmails(w, r)
		if !ok {
			return store.ProfileFields{}, false
		}
		match := slices.IndexFunc(list, func(e ghoauth.Email) bool { return strings.EqualFold(e.Email, id.Email) })
		if match < 0 {
			writeErrorMsg(w, http.StatusBadRequest, "that address is not a verified address of the GitHub account", core.NewMsg("err.emailNotVerified"))
			return store.ProfileFields{}, false
		}
		id.Email = list[match].Email
	}
	return store.ProfileFields{Label: label, GitName: id.Name, GitEmail: id.Email, SigningKey: key}, true
}

func (s *wsCtx) profileStoreError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, store.ErrExists):
		writeErrorMsg(w, http.StatusConflict, "a profile with that label exists", core.NewMsg("err.labelTaken"))
	case errors.Is(err, store.ErrProfileDefault):
		writeErrorMsg(w, http.StatusConflict, "the default profile cannot be deleted, make another profile the default first", core.NewMsg("err.profileDefault"))
	default:
		s.fail(w, r, err)
	}
}

func (s *wsCtx) createIdentity(w http.ResponseWriter, r *http.Request) {
	var req api.IdentityProfileInput
	if !decode(w, r, &req) {
		return
	}
	list, err := s.store.ListProfiles(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if len(list) >= maxProfiles {
		writeErrorMsg(w, http.StatusConflict, "too many profiles", core.NewMsg("err.tooManyProfiles"))
		return
	}
	f, ok := s.profileFields(w, r, req)
	if !ok {
		return
	}
	if _, err := s.store.CreateProfile(r.Context(), f); err != nil {
		s.profileStoreError(w, r, err)
		return
	}
	s.writeProfile(w, r)
}

func (s *wsCtx) putIdentity(w http.ResponseWriter, r *http.Request) {
	var req api.IdentityProfileInput
	if !decode(w, r, &req) {
		return
	}
	id := r.PathValue("id")
	if _, err := s.store.GetProfile(r.Context(), id); err != nil {
		s.fail(w, r, err)
		return
	}
	f, ok := s.profileFields(w, r, req)
	if !ok {
		return
	}
	if err := s.store.UpdateProfile(r.Context(), id, f); err != nil {
		s.profileStoreError(w, r, err)
		return
	}
	s.writeProfile(w, r)
}

func (s *wsCtx) deleteIdentity(w http.ResponseWriter, r *http.Request) {
	if err := s.store.DeleteProfile(r.Context(), r.PathValue("id")); err != nil {
		s.profileStoreError(w, r, err)
		return
	}
	// The repositories of the profile use the default profile now, so the work waiting for the
	// key of the old profile may start.
	s.reachable.clear()
	s.writeProfile(w, r)
}

func (s *wsCtx) defaultIdentity(w http.ResponseWriter, r *http.Request) {
	if err := s.store.SetDefaultProfile(r.Context(), r.PathValue("id")); err != nil {
		s.profileStoreError(w, r, err)
		return
	}
	s.writeProfile(w, r)
}

// deviceKeys lists the signing keys a device offers: the keys it reported, or the one key of a
// runner of protocol 1. Every key is normalised, bounded and unique.
func deviceKeys(inv api.Inventory) []string {
	in := inv.SigningKeys
	if len(in) == 0 && inv.SigningKey != "" {
		in = []string{inv.SigningKey}
	}
	var out []string
	for _, k := range in {
		n, ok := sshkey.Normalize(k)
		if !ok || slices.Contains(out, n) {
			continue
		}
		if len(out) == api.MaxSigningKeys {
			break
		}
		out = append(out, n)
	}
	return out
}

// activeDeviceKeys maps the id of every active device to the keys it offers.
func (s *wsCtx) activeDeviceKeys(ctx context.Context) (map[string][]string, []store.DeviceInfo, error) {
	infos, err := s.store.ListDeviceInfos(ctx)
	if err != nil {
		return nil, nil, err
	}
	out := make(map[string][]string, len(infos))
	for _, d := range infos {
		if d.Revoked {
			continue
		}
		var inv api.Inventory
		_ = json.Unmarshal(d.Inventory, &inv)
		out[d.ID] = deviceKeys(inv)
	}
	return out, infos, nil
}

// waitMsgs says for each repository whose profile names a key that no active device offers why
// its work waits. A repository without such a wait is not in the map.
func (s *wsCtx) waitMsgs(ctx context.Context) (map[string]core.Msg, error) {
	profiles, err := s.store.RepositoryProfiles(ctx)
	if err != nil {
		return nil, err
	}
	need := false
	for _, p := range profiles {
		need = need || p.SigningKey != ""
	}
	if !need {
		return nil, nil
	}
	keys, _, err := s.activeDeviceKeys(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]core.Msg{}
	for repo, p := range profiles {
		if p.SigningKey == "" {
			continue
		}
		offered := false
		for _, ks := range keys {
			offered = offered || slices.ContainsFunc(ks, func(k string) bool { return sshkey.Same(k, p.SigningKey) })
		}
		if !offered {
			out[repo] = core.NewMsg("wait.noKeyDevice", "profile", p.Label, "fingerprint", sshkey.Fingerprint(p.SigningKey))
		}
	}
	return out, nil
}

// withWaits sets WaitMsg on the ready items that wait for a device with their key.
func (s *wsCtx) withWaits(ctx context.Context, items []api.WorkItem) error {
	waits, err := s.waitMsgs(ctx)
	if err != nil || len(waits) == 0 {
		return err
	}
	for i := range items {
		it := &items[i]
		// Only a step that pushes needs the key. A plan or a review starts on any device.
		if it.Phase != string(core.PhaseReady) || it.Paused || len(it.WaitsFor) > 0 || !core.StepType(it.NextStep).Signs() {
			continue
		}
		if m, ok := waits[it.RepositoryID]; ok {
			it.WaitMsg = &m
		}
	}
	return nil
}

// withDeviceProfiles names, for each key of each device, the profiles that use it.
func (s *wsCtx) withDeviceProfiles(ctx context.Context, devices []api.Device) error {
	profiles, err := s.store.ListProfiles(ctx)
	if err != nil {
		return err
	}
	for i := range devices {
		for j := range devices[i].Keys {
			k := &devices[i].Keys[j]
			for _, p := range profiles {
				if p.SigningKey != "" && sshkey.Same(p.SigningKey, k.Key) {
					k.Profiles = append(k.Profiles, p.Label)
				}
			}
		}
	}
	return nil
}

// ---- signing keys at GitHub ---------------------------------------------------------

// keyTitle is the name a key gets at GitHub: the label of the profile or the name of the device.
// It never names this tool. A name that does gets a neutral one.
func keyTitle(name string) string {
	name = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, name)), " ")
	lower := strings.ToLower(name)
	if name == "" || strings.Contains(lower, "argus") || strings.Contains(lower, "claude") || strings.Contains(lower, "anthropic") {
		return "Signing key"
	}
	if utf8.RuneCountInString(name) > 80 {
		name = string([]rune(name)[:80])
	}
	return name
}

// keyAccess says what Argus can do with the signing keys of the account of the user.
type keyAccess struct {
	// github is true for a user who signed in with GitHub and a server that has the calls.
	github bool
	// list and add are true when the scopes of the token allow the call.
	list, add bool
}

func (s *wsCtx) keyAccess(r *http.Request) (keyAccess, error) {
	if !isGitHubUser(r) || s.signingKeys == nil || s.addKey == nil {
		return keyAccess{}, nil
	}
	rec, err := s.store.TokenRecord(r.Context())
	if errors.Is(err, store.ErrNotFound) {
		return keyAccess{github: true}, nil
	}
	if err != nil {
		return keyAccess{}, err
	}
	return keyAccess{github: true, list: ghoauth.CanListSigningKeys(rec.Scopes), add: ghoauth.CanAddSigningKey(rec.Scopes)}, nil
}

// knownKeys returns every distinct key the user can see: those of the profiles and of the
// active devices, in that order.
func (s *wsCtx) knownKeys(ctx context.Context) ([]string, error) {
	profiles, err := s.store.ListProfiles(ctx)
	if err != nil {
		return nil, err
	}
	var out []string
	add := func(k string) {
		if k != "" && !slices.ContainsFunc(out, func(o string) bool { return sshkey.Same(o, k) }) {
			out = append(out, k)
		}
	}
	for _, p := range profiles {
		add(p.SigningKey)
	}
	keys, infos, err := s.activeDeviceKeys(ctx)
	if err != nil {
		return nil, err
	}
	for _, d := range infos {
		for _, k := range keys[d.ID] {
			add(k)
		}
	}
	return out, nil
}

// accountKeyList reads the signing keys of the account. state is the state every key gets when
// the list is not available: unavailable, or unknown when GitHub failed. ok is false when the
// request is answered already.
func (s *wsCtx) accountKeyList(w http.ResponseWriter, r *http.Request, access keyAccess) (list []ghoauth.SigningKey, state string, ok bool) {
	if !access.github || !access.list {
		return nil, api.KeyUnavailable, true
	}
	token, ok := s.accountToken(w, r)
	if !ok {
		return nil, "", false
	}
	list, err := s.signingKeys(r.Context(), token)
	switch {
	case errors.Is(err, ghoauth.ErrNoSigningKeyScope):
		return nil, api.KeyUnavailable, true
	case errors.Is(err, ghoauth.ErrBadToken):
		writeErrorMsg(w, http.StatusConflict, "sign in with GitHub again", core.NewMsg("err.signInAgain"))
		return nil, "", false
	case err != nil:
		s.logger().Warn("list the signing keys of a GitHub account failed", "workspace", s.id, "error", err)
		return nil, api.KeyUnknown, true
	}
	return list, "", true
}

func keyStatus(key string, list []ghoauth.SigningKey, state string, access keyAccess) api.SigningKeyStatus {
	st := api.SigningKeyStatus{Key: key, Fingerprint: sshkey.Fingerprint(key), State: state}
	if state != "" {
		return st
	}
	st.State = api.KeyNotRegistered
	if slices.ContainsFunc(list, func(k ghoauth.SigningKey) bool { return sshkey.Same(k.Key, key) }) {
		st.State = api.KeyRegistered
	}
	st.CanRegister = st.State == api.KeyNotRegistered && access.add
	return st
}

// getSigningKeys answers the registration state of every key of the user.
func (s *wsCtx) getSigningKeys(w http.ResponseWriter, r *http.Request) {
	keys, err := s.knownKeys(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	access, err := s.keyAccess(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := api.SigningKeyStatuses{Keys: []api.SigningKeyStatus{}}
	if len(keys) > 0 {
		list, state, ok := s.accountKeyList(w, r, access)
		if !ok {
			return
		}
		for _, k := range keys {
			out.Keys = append(out.Keys, keyStatus(k, list, state, access))
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// postSigningKey registers a key of a profile or a device in the account. The user asked for it
// with a button. The account is looked at first: a key that is there is not added again.
func (s *wsCtx) postSigningKey(w http.ResponseWriter, r *http.Request) {
	var req api.SigningKeyRegistration
	if !decode(w, r, &req) {
		return
	}
	ctx := r.Context()
	key, ok := sshkey.Normalize(req.Key)
	if !ok {
		writeErrorMsg(w, http.StatusBadRequest, "the key is not a public key line", core.NewMsg("err.keyInvalid"))
		return
	}
	access, err := s.keyAccess(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !access.github {
		writeErrorMsg(w, http.StatusConflict, "only a user who signed in with GitHub can register a key here", core.NewMsg("err.notGitHubUser"))
		return
	}
	// Only a key of a profile or of an active device of the user goes to the account.
	title := ""
	switch {
	case req.ProfileID != "":
		p, err := s.store.GetProfile(ctx, req.ProfileID)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if sshkey.Same(p.SigningKey, key) {
			title = keyTitle(p.Label)
		}
	case req.DeviceID != "":
		d, err := s.store.GetDeviceInfo(ctx, req.DeviceID)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		var inv api.Inventory
		_ = json.Unmarshal(d.Inventory, &inv)
		if !d.Revoked && slices.ContainsFunc(deviceKeys(inv), func(k string) bool { return sshkey.Same(k, key) }) {
			title = keyTitle(d.Name)
		}
	}
	if title == "" {
		writeErrorMsg(w, http.StatusBadRequest, "the profile or the device does not have this key", core.NewMsg("err.keyUnknown"))
		return
	}
	if !access.list {
		writeErrorMsg(w, http.StatusConflict, "the sign-in did not grant the scope for signing keys", core.NewMsg("err.keyScope"))
		return
	}
	list, state, ok := s.accountKeyList(w, r, access)
	if !ok {
		return
	}
	if state == api.KeyUnavailable {
		writeErrorMsg(w, http.StatusConflict, "the sign-in did not grant the scope for signing keys", core.NewMsg("err.keyScope"))
		return
	}
	if state == api.KeyUnknown {
		writeErrorMsg(w, http.StatusBadGateway, "GitHub did not answer, try again", core.NewMsg("err.githubUnreachable"))
		return
	}
	if st := keyStatus(key, list, "", access); st.State == api.KeyRegistered {
		writeJSON(w, http.StatusOK, st)
		return
	}
	if !access.add {
		writeErrorMsg(w, http.StatusConflict, "the sign-in did not grant the scope to add signing keys", core.NewMsg("err.keyScope"))
		return
	}
	token, ok := s.accountToken(w, r)
	if !ok {
		return
	}
	err = s.addKey(ctx, token, title, key)
	var refused *ghoauth.RefusedError
	switch {
	case errors.As(err, &refused):
		writeErrorMsg(w, http.StatusUnprocessableEntity, "GitHub refuses the key: "+refused.Reason,
			core.NewMsg("err.keyRefused", "reason", refused.Reason))
		return
	case errors.Is(err, ghoauth.ErrNoSigningKeyScope):
		writeErrorMsg(w, http.StatusConflict, "the sign-in did not grant the scope to add signing keys", core.NewMsg("err.keyScope"))
		return
	case errors.Is(err, ghoauth.ErrBadToken):
		writeErrorMsg(w, http.StatusConflict, "sign in with GitHub again", core.NewMsg("err.signInAgain"))
		return
	case err != nil:
		s.logger().Warn("add a signing key to a GitHub account failed", "workspace", s.id, "error", err)
		writeErrorMsg(w, http.StatusBadGateway, "GitHub did not answer, try again", core.NewMsg("err.githubUnreachable"))
		return
	}
	writeJSON(w, http.StatusOK, api.SigningKeyStatus{Key: key, Fingerprint: sshkey.Fingerprint(key), State: api.KeyRegistered})
}

// ---- decoration of cards and devices ------------------------------------------------

// msgHasKey reports whether the message or a message inside it has the key.
func msgHasKey(v any, key string) bool {
	switch m := v.(type) {
	case core.Msg:
		if m.Key == key {
			return true
		}
		for _, p := range m.Params {
			if msgHasKey(p, key) {
				return true
			}
		}
	case *core.Msg:
		return m != nil && msgHasKey(*m, key)
	case []any:
		return slices.ContainsFunc(m, func(e any) bool { return msgHasKey(e, key) })
	case map[string]any:
		// A message that was stored as JSON reads back as a map.
		if k, _ := m["key"].(string); k == key {
			return true
		}
		for _, p := range m {
			if msgHasKey(p, key) {
				return true
			}
		}
	}
	return false
}

// withCompareURL sets the link that compares the branch of the work item of an open
// branch_ready card with the default branch of the repository.
func withCompareURL(targets map[string]store.CompareTarget, c *api.Card) error {
	t, ok := targets[c.WorkItemID]
	if !ok {
		return fmt.Errorf("compare target of %s: %w", c.WorkItemID, store.ErrNotFound)
	}
	if t.Branch != "" {
		c.CompareURL = compareURL(t.Repository.Name, t.Repository.DefaultBranch, t.Repository.Policy.Fork, t.Branch)
	}
	return nil
}

// withCardKeys sets RegisterKey on the open signature cards whose reason is an unknown key and
// whose key belongs to an identity profile of a user who signed in with GitHub.
func (s *wsCtx) withCardKeys(r *http.Request, cards []api.Card) error {
	var access *keyAccess
	// The branches and repositories of all open branch cards come in one query.
	var branchItems []string
	for _, c := range cards {
		if c.Reason == string(core.CardBranchReady) && c.AnsweredAt == nil && c.WithdrawnAt == nil {
			branchItems = append(branchItems, c.WorkItemID)
		}
	}
	targets, err := s.store.CompareTargets(r.Context(), branchItems)
	if err != nil {
		return err
	}
	for i := range cards {
		c := &cards[i]
		if c.Reason == string(core.CardBranchReady) && c.AnsweredAt == nil && c.WithdrawnAt == nil {
			if err := withCompareURL(targets, c); err != nil {
				return err
			}
			continue
		}
		if c.Reason != string(core.CardSignature) || c.AnsweredAt != nil || c.WithdrawnAt != nil || c.Msg == nil ||
			!msgHasKey(*c.Msg, "sig.advice.unknown_key") {
			continue
		}
		if access == nil {
			a, err := s.keyAccess(r)
			if err != nil {
				return err
			}
			access = &a
		}
		if !access.github {
			continue
		}
		item, err := s.store.GetWorkItem(r.Context(), c.WorkItemID)
		if err != nil {
			return err
		}
		p, err := s.store.RepositoryProfile(r.Context(), item.RepositoryID)
		if err != nil {
			return err
		}
		if p.SigningKey == "" {
			continue
		}
		c.RegisterKey = &api.CardKey{Key: p.SigningKey, Fingerprint: sshkey.Fingerprint(p.SigningKey), ProfileID: p.ID,
			ProfileLabel: p.Label, CanRegister: access.add && access.list}
	}
	return nil
}
