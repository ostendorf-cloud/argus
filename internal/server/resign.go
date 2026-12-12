package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/auth"
	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/github"
	"github.com/ostendorf-cloud/argus/internal/scheduler"
	"github.com/ostendorf-cloud/argus/internal/sshkey"
	"github.com/ostendorf-cloud/argus/internal/store"
)

// maxResignCommits is the most commits the re-sign job replays. The runner holds the same limit.
const maxResignCommits = 500

// resignCheck says whether a signature card may offer to sign the commits again, and if not,
// what the card tells the owner.
type resignCheck struct {
	// ok is true when the card offers the option.
	ok bool
	// en and msg are the sentence for the card, as English text and as a message. Both are empty
	// when there is nothing to say.
	en  string
	msg core.Msg
}

func resignNo(en string, m core.Msg) resignCheck { return resignCheck{en: "\n\n" + en, msg: m} }

// resignOf judges the branch from what GitHub says about its commits. The option is offered when
// every commit was made by the identity of the profile, the branch has no merge commit, no
// earlier re-sign is the last thing that changed the branch, and a device offers the key.
// complete is false when GitHub did not list every commit.
func (s *wsCtx) resignOf(ctx context.Context, item store.WorkItemInfo, commits []github.Commit, complete bool, id api.GitIdentity, key string) (resignCheck, error) {
	switch {
	case item.Branch == "" || item.HeadSHA == "":
		return resignNo("The work item has no pushed branch, so there is nothing to sign again.", core.NewMsg("sig.resign.noBranch")), nil
	case !complete || len(commits) == 0 || len(commits) > maxResignCommits:
		return resignNo("Argus could not list all commits of the branch, so it does not offer to sign them again.", core.NewMsg("sig.resign.partial")), nil
	}
	again, err := s.resignedSinceLastPush(ctx, item.ID)
	if err != nil {
		return resignCheck{}, err
	}
	if again {
		return resignNo("The commits were signed again and GitHub still does not verify them. Signing them once more would not change that, so the option is gone. Fix the cause named above.",
			core.NewMsg("sig.resign.used")), nil
	}
	for _, c := range commits {
		if c.Parents > 1 {
			return resignNo("The branch has the merge commit "+shortSHA(c.SHA)+". Only a linear branch is signed again, so the option is not offered.",
				core.NewMsg("sig.resign.merge", "sha", shortSHA(c.SHA))), nil
		}
		if c.AuthorName != id.Name || !strings.EqualFold(c.AuthorEmail, id.Email) {
			return resignNo(fmt.Sprintf("The commit %s was made by %s <%s>, not by the identity of the profile. Only commits of the profile identity are signed again, so the option is not offered.",
				shortSHA(c.SHA), c.AuthorName, c.AuthorEmail),
				core.NewMsg("sig.resign.author", "sha", shortSHA(c.SHA), "name", c.AuthorName, "email", c.AuthorEmail)), nil
		}
	}
	offered, err := s.deviceOffersKey(ctx, key)
	if err != nil {
		return resignCheck{}, err
	}
	if !offered {
		fp := sshkey.Fingerprint(key)
		return resignNo("No device offers the signing key "+fp+" of the profile, so the commits cannot be signed again. Connect a device that holds the key, then check again.",
			core.NewMsg("sig.resign.noDevice", "fingerprint", fp)), nil
	}
	return resignCheck{ok: true,
		en: "\n\nArgus can sign the commits of the branch again with the key of the profile, without a session. A device replays the commits with the same files, authors, author dates and messages, adds a missing sign-off, and force pushes the branch under a lease on the head Argus knows. Choose \"" +
			core.ResignLabel + "\" only when nobody else works on the branch.",
		msg: core.NewMsg("sig.resign.offered")}, nil
}

// deviceOffersKey reports whether an active device of a compatible protocol offers the key. An
// empty key means the first key of a device, which every device has.
func (s *wsCtx) deviceOffersKey(ctx context.Context, key string) (bool, error) {
	infos, err := s.store.ListDeviceInfos(ctx)
	if err != nil {
		return false, err
	}
	for _, d := range infos {
		if d.Revoked {
			continue
		}
		var inv api.Inventory
		_ = json.Unmarshal(d.Inventory, &inv)
		if s.protocolOf(inv).State != api.ProtocolOK {
			continue
		}
		if key == "" {
			return true, nil
		}
		for _, k := range deviceKeys(inv) {
			if sshkey.Same(k, key) {
				return true, nil
			}
		}
	}
	return false, nil
}

// resignedSinceLastPush reports whether a re-sign was the last run that changed the branch.
func (s *wsCtx) resignedSinceLastPush(ctx context.Context, itemID string) (bool, error) {
	runs, err := s.store.ListRuns(ctx, itemID)
	if err != nil {
		return false, err
	}
	for i := len(runs) - 1; i >= 0; i-- {
		switch {
		case runs[i].Step == core.StepResign && runs[i].Status == store.RunSucceeded:
			return true, nil
		case runs[i].Step.Pushes():
			return false, nil
		}
	}
	return false, nil
}

// signatureEvent is the event of a signature card: the text, and the option to sign the commits
// again when the branch qualifies. complete says that commits holds every commit of the branch.
func (s *wsCtx) signatureEvent(ctx context.Context, item store.WorkItemInfo, repo store.Repository, commits, bad []github.Commit, complete bool) (scheduler.Event, error) {
	device, key := s.deviceSigningKey(ctx, item.ID)
	text, m := signatureCard(bad, device, key)
	profile, err := s.store.RepositoryProfile(ctx, repo.ID)
	if err != nil {
		return scheduler.Event{}, err
	}
	check, err := s.resignOf(ctx, item, commits, complete, api.GitIdentity{Name: profile.GitName, Email: profile.GitEmail}, profile.SigningKey)
	if err != nil {
		return scheduler.Event{}, err
	}
	var note any = ""
	if !check.msg.IsZero() {
		note = check.msg
	}
	m.Params["resign"] = note
	// The text goes before the closing line about the check, which stays the last thing.
	const closing = "\n\nWhen you fixed it, choose the check again option."
	if i := strings.LastIndex(text, closing); i >= 0 {
		text = text[:i] + check.en + text[i:]
	} else {
		text += check.en
	}
	return scheduler.Event{Kind: scheduler.EventSignatureFailed, SHA: item.HeadSHA, Reason: text, Msg: m, Resign: check.ok}, nil
}

// allowResign checks an answer that asks to sign the commits again, before the card is
// answered. The card must have offered the option, and the branch must still qualify. It writes
// the refusal and returns false when something is wrong.
func (s *wsCtx) allowResign(w http.ResponseWriter, r *http.Request, card store.CardInfo) bool {
	ctx := r.Context()
	offered := false
	for _, o := range card.Options {
		offered = offered || o.Key == core.OptionResign
	}
	if card.AnsweredAt != nil || card.WithdrawnAt != nil {
		writeErrorMsg(w, http.StatusConflict, "card is no longer open", core.NewMsg("err.cardClosed"))
		return false
	}
	if !offered {
		writeErrorMsg(w, http.StatusBadRequest, "this card does not offer to sign the commits again", core.NewMsg("err.resignNotOffered"))
		return false
	}
	item, err := s.store.GetWorkItemInfo(ctx, card.WorkItemID)
	if err != nil {
		s.fail(w, r, err)
		return false
	}
	repo, err := s.store.GetRepository(ctx, item.RepositoryID)
	if err != nil {
		s.fail(w, r, err)
		return false
	}
	// The commits are read again: the branch may have changed while the card was open.
	commits, err := s.changeCommits(ctx, item, repo)
	complete := err == nil
	if err != nil && !errors.Is(err, github.ErrTooManyCommits) {
		s.fail(w, r, err)
		return false
	}
	profile, err := s.store.RepositoryProfile(ctx, repo.ID)
	if err != nil {
		s.fail(w, r, err)
		return false
	}
	check, err := s.resignOf(ctx, item, commits, complete, api.GitIdentity{Name: profile.GitName, Email: profile.GitEmail}, profile.SigningKey)
	if err != nil {
		s.fail(w, r, err)
		return false
	}
	if !check.ok {
		writeErrorMsg(w, http.StatusConflict, strings.TrimSpace(check.en), check.msg)
		return false
	}
	return true
}

// auditResign records who asked to sign the commits again and for which head.
func (s *wsCtx) auditResign(ctx context.Context, r *http.Request, itemID, head string) {
	who := "the owner"
	if u, ok := auth.UserFrom(r.Context()); ok && u.Name != "" {
		who = u.Name
	}
	reason := who + " asked to sign the commits of the branch again, head " + head
	if err := s.store.AppendAudit(ctx, itemID, "resign_requested", head, reason,
		core.NewMsg("audit.resignRequested", "user", who, "sha", shortSHA(head))); err != nil {
		s.logger().Error("append audit", "work_item", itemID, "event", "resign_requested", "error", err)
	}
}

// resignJob builds the job of a re-sign run. It has no brief, no model and no knowledge: the
// runner starts no session.
func (s *wsCtx) resignJob(run store.Run, item store.WorkItemInfo, repo store.Repository, profile store.Profile, token github.Token) (*api.Job, error) {
	if item.Branch == "" || item.HeadSHA == "" {
		return nil, fmt.Errorf("work item %s has no branch to sign again", item.ID)
	}
	return &api.Job{
		Identity: api.GitIdentity{Name: profile.GitName, Email: profile.GitEmail}, SigningKey: profile.SigningKey,
		RunID: run.ID, WorkItemID: item.ID, Title: item.Title, Step: string(core.StepResign),
		Repository: repo.Name, CloneURL: "https://github.com/" + repo.Name + ".git", PushRepository: repo.Policy.Fork,
		BaseBranch: repo.DefaultBranch, Branch: item.Branch, HeadSHA: item.HeadSHA,
		Prompt:         "Sign the commits of the branch again. No session runs.",
		MaxWallSeconds: int(s.cfg.MaxWallTime.Seconds()),
		LeaseSeconds:   int(s.cfg.Lease.Seconds()),
		Git:            api.GitToken{Token: token.Value, ExpiresAt: token.ExpiresAt},
	}, nil
}

// resignOutcome maps the finish request of a re-sign run. A run that ends without a new head
// changed nothing, so the owner gets the signature card back, without the option.
func resignOutcome(req api.FinishRequest) (store.RunStatus, scheduler.Event, string, bool) {
	failed := func(status store.RunStatus, reason string) (store.RunStatus, scheduler.Event, string, bool) {
		text := "Signing the commits again did not work: " + reason +
			"\n\nThe branch is as it was. GitHub does not verify the signature of some of its commits. Fix the cause, for example by registering the signing key of the profile at GitHub, then choose the check again option. Or cancel the work item."
		return status, scheduler.Event{Kind: scheduler.EventResignFailed, Reason: text,
			Msg: core.NewMsg("card.resignFailed", "reason", reason)}, reason, true
	}
	switch req.Outcome {
	case api.OutcomeSucceeded:
		if req.HeadSHA == "" {
			return failed(store.RunFailed, "the job reported no new head")
		}
		return store.RunSucceeded, scheduler.Event{Kind: scheduler.EventStepSucceeded, SHA: req.HeadSHA}, req.Error, true
	case api.OutcomeCancelled:
		return store.RunCancelled, scheduler.Event{Kind: scheduler.EventStepFailed, Reason: "run cancelled",
			Msg: core.NewMsg("reason.runCancelled")}, req.Error, true
	case api.OutcomeFailed:
		return failed(store.RunFailed, orDefault(strings.TrimSpace(req.Error), "no reason given"))
	case api.OutcomeAsked, api.OutcomeOverBudget:
		return failed(store.RunFailed, "the job ended with the unexpected outcome "+req.Outcome)
	}
	return "", scheduler.Event{}, "", false
}
