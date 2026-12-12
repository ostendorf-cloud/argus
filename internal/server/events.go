package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"time"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/scheduler"
	"github.com/ostendorf-cloud/argus/internal/webpush"
)

// pushTimeout bounds the delivery of the web push messages of one card.
const pushTimeout = 30 * time.Second

// apply feeds one event to the scheduler and carries out what follows from the decision
// inside the server. It returns the actions the caller has to carry out on GitHub.
// An event the scheduler rejects changes nothing and comes back as the error.
func (s *wsCtx) apply(ctx context.Context, id string, e scheduler.Event) ([]scheduler.Action, error) {
	before, err := s.store.GetWorkItem(ctx, id)
	if err != nil {
		return nil, err
	}
	d, err := s.store.Decide(ctx, id, e)
	if err != nil {
		return nil, err
	}
	return s.after(ctx, before, e, d), nil
}

// after does the bookkeeping of a stored decision: a web push for each new card, the
// feedback for the next rework brief and the start of the CI wait. Its failures are
// logged, the decision is stored already. It returns the actions that are left.
func (s *wsCtx) after(ctx context.Context, before core.WorkItem, e scheduler.Event, d scheduler.Decision) []scheduler.Action {
	item := d.Item
	var rest []scheduler.Action
	for _, a := range d.Actions {
		if a.Kind != scheduler.ActionOpenCard {
			rest = append(rest, a)
			continue
		}
		// The push services are slow and far away. The request does not wait for them.
		s.background.Go(func() {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), pushTimeout)
			defer cancel()
			s.notify(ctx, item, a.Reason)
		})
	}
	// A work item that is done after the merge of its last slice gets one learnings step. A
	// slice is part of its parent and never asks on its own.
	if item.Phase == core.PhaseDone && before.Phase != core.PhaseDone && item.ParentID == "" {
		s.queueLearning(ctx, item)
	}
	// A gate sent the item back to an agent, or to the owner at the rework cap. Either way
	// the next rework brief needs the reason.
	capped := item.CardReason == core.CardReworkCap && before.CardReason != core.CardReworkCap
	if item.ReworkRounds > before.ReworkRounds || capped {
		if err := s.store.SetFeedback(ctx, item.ID, feedbackText(e)); err != nil {
			s.logger().Error("store feedback", "work_item", item.ID, "error", err)
		}
	}
	// A new head, a CI rerun or a CI result that is not there yet starts the wait again.
	waits := item.Phase == core.PhaseWaitingCI
	fresh := before.Phase != core.PhaseWaitingCI || before.HeadSHA != item.HeadSHA ||
		item.CIReruns > before.CIReruns || item.CIUnavailable > before.CIUnavailable
	if waits && fresh {
		if err := s.store.SetCIWaitSince(ctx, item.ID, s.now().UTC()); err != nil {
			s.logger().Error("store CI wait", "work_item", item.ID, "error", err)
		}
	}
	s.handoffAfter(before, item)
	return rest
}

// feedbackText is what the next rework brief says about the gate that failed.
func feedbackText(e scheduler.Event) string {
	label := map[scheduler.EventKind]string{
		scheduler.EventCI:           "CI failed on the head commit.",
		scheduler.EventPrecheck:     "The pre-checks of the diff failed.",
		scheduler.EventReview:       "The review asks for rework.",
		scheduler.EventMergeBlocked: "GitHub refused the merge.",
		// The reason below lists the findings with the number and the file.
		scheduler.EventMergeNumberTaken: "The merge was held back: a decision record takes a number that the default branch uses now.",
	}[e.Kind]
	if label == "" {
		return e.Reason
	}
	return label + "\n\n" + e.Reason
}

// notify sends a web push for a new card to every subscription of the owner. It runs in
// the background with its own deadline.
func (s *wsCtx) notify(ctx context.Context, item core.WorkItem, reason string) {
	subs, err := s.store.ListPushSubscriptions(ctx)
	if err != nil {
		s.logger().Error("list push subscriptions", "error", err)
		return
	}
	if len(subs) == 0 {
		return
	}
	payload, err := json.Marshal(api.PushMessage{Title: item.Title, Body: truncate(reason, 300), URL: "/inbox"})
	if err != nil {
		s.logger().Error("encode push message", "error", err)
		return
	}
	for _, sub := range subs {
		err := s.push.Send(ctx, webpush.Subscription{Endpoint: sub.Endpoint, P256dh: sub.P256dh, Auth: sub.Auth}, payload)
		// The endpoint path is a capability, only the host goes into the log.
		host := ""
		if u, perr := url.Parse(sub.Endpoint); perr == nil {
			host = u.Host
		}
		switch {
		case errors.Is(err, webpush.ErrGone):
			if err := s.store.DeletePushSubscription(ctx, sub.Endpoint); err != nil {
				s.logger().Error("delete push subscription", "host", host, "error", err)
			}
		case err != nil:
			// A transport error names the full endpoint, its cause does not.
			var ue *url.Error
			if errors.As(err, &ue) {
				err = ue.Err
			}
			s.logger().Warn("web push failed", "host", host, "error", err)
		}
	}
}

// truncate cuts s to at most n runes.
func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-3]) + "..."
}
