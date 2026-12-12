package server

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/github"
	"github.com/ostendorf-cloud/argus/internal/store"
)

// unverifiedCommits lists the commits GitHub does not verify and could judge. A session cannot
// fix any of them: sessions commit without a signature and the runner signs with the key of
// its device. The cause lies in the key registration at GitHub, the account of the committer
// email or the signing of the runner, so the owner is called and no session starts.
func unverifiedCommits(commits []github.Commit) []github.Commit {
	var out []github.Commit
	for _, c := range commits {
		if !c.Verified && !c.VerificationPending() {
			out = append(out, c)
		}
	}
	return out
}

// signatureAdvice says what a GitHub verification reason means and what the owner does.
// The reasons are the ones of the GitHub REST documentation for commit verification.
func signatureAdvice(reason, email string) string {
	register := "Register the public signing key of the device below as a signing key on the GitHub account that owns the email " +
		email + " (Settings, SSH and GPG keys, New SSH key, key type signing)."
	switch reason {
	case "unknown_key":
		return "GitHub does not know the key that signed the commit. " + register
	case "no_user":
		return "No GitHub account uses the committer email " + email + ". Add this email to the account that should own the commits, then " + register
	case "unverified_email":
		return "The committer email " + email + " belongs to an account but is not verified there. Verify the email in the settings of the account."
	case "bad_email":
		return "The committer email " + email + " is not an identity of the signing key. Use a key that GitHub links to this email. " + register
	case "expired_key":
		return "The signing key has expired. Create a new key on the device with `argus-runner signing-key` and register it, or remove the expiry."
	case "not_signing_key":
		return "The key is registered at GitHub but not for signing. Register it again with the key type signing."
	case "unsigned":
		return "The commit has no signature. The runner did not sign it. Run `argus-runner doctor` on the device and fix its signing setup."
	case "unknown_signature_type":
		return "The signature has a type GitHub does not verify. Argus signs with an SSH key. Run `argus-runner doctor` on the device."
	case "malformed_signature", "invalid":
		return "GitHub cannot verify the signature. The runner may sign wrongly. Run `argus-runner doctor` on the device."
	case "":
		return "GitHub gave no reason. " + register
	}
	return "GitHub reports the reason " + reason + ". " + register
}

// signatureCardText is the text of the card for commits that fail verification. key is the
// public signing key of the device that made the run, empty when unknown.
func signatureCardText(bad []github.Commit, device, key string) string {
	var b strings.Builder
	b.WriteString("GitHub does not verify the signature of ")
	if len(bad) == 1 {
		b.WriteString("a commit")
	} else {
		fmt.Fprintf(&b, "%d commits", len(bad))
	}
	b.WriteString(" of the pull request. The merge needs verified commits. A session cannot fix this, so no session was started.\n")
	const listed = 5
	for i, c := range bad {
		if i == listed {
			fmt.Fprintf(&b, "\n... and %d more commits.", len(bad)-listed)
			break
		}
		reason := orDefault(c.Reason, "no reason given")
		fmt.Fprintf(&b, "\nCommit %s, reason %s. %s", shortSHA(c.SHA), reason, signatureAdvice(c.Reason, c.CommitterEmail))
	}
	if key != "" {
		fmt.Fprintf(&b, "\n\nPublic signing key of the device %q:\n%s", device, key)
	}
	b.WriteString("\n\nWhen you fixed it, choose the check again option. Argus then checks the pull request once more. It checks only when you ask, so it does not poll GitHub.")
	return b.String()
}

// signatureCard returns signatureCardText and the same card as a message for the web app.
func signatureCard(bad []github.Commit, device, key string) (string, core.Msg) {
	const listed = 5
	var commits []any
	for i, c := range bad {
		if i == listed {
			break
		}
		var reason any = c.Reason
		if c.Reason == "" {
			reason = core.NewMsg("sig.noReason")
		}
		commits = append(commits, core.NewMsg("sig.commit", "sha", shortSHA(c.SHA),
			"reason", reason, "advice", signatureAdviceMsg(c.Reason, c.CommitterEmail)))
	}
	var more, keyMsg any = "", ""
	if len(bad) > listed {
		more = core.NewMsg("sig.more", "n", len(bad)-listed)
	}
	if key != "" {
		keyMsg = core.NewMsg("sig.key", "device", device, "publicKey", key)
	}
	return signatureCardText(bad, device, key),
		core.NewMsg("card.signature", "count", len(bad), "commits", commits, "more", more, "signingKey", keyMsg)
}

// signatureAdviceMsg is signatureAdvice as a message. Reasons without a text of their own
// share sig.advice.other, which names the reason.
func signatureAdviceMsg(reason, email string) core.Msg {
	register := core.NewMsg("sig.register", "email", email)
	switch reason {
	case "unknown_key", "no_user", "bad_email", "":
		return core.NewMsg("sig.advice."+orDefault(reason, "none"), "email", email, "register", register)
	case "unverified_email":
		return core.NewMsg("sig.advice.unverified_email", "email", email)
	case "expired_key", "not_signing_key", "unsigned", "unknown_signature_type":
		return core.NewMsg("sig.advice." + reason)
	case "malformed_signature", "invalid":
		return core.NewMsg("sig.advice.invalid")
	}
	return core.NewMsg("sig.advice.other", "reason", reason, "register", register)
}

// deviceSigningKey returns the name and the public signing key of the device that made the
// latest pushing run of the work item. Both are empty when no such run or key is known.
func (s *wsCtx) deviceSigningKey(ctx context.Context, itemID string) (name, key string) {
	runs, err := s.store.ListRuns(ctx, itemID)
	if err != nil {
		s.logger().Warn("signature card: list runs", "work_item", itemID, "error", err)
		return "", ""
	}
	var run *store.RunInfo
	for i := len(runs) - 1; i >= 0; i-- {
		if runs[i].Step.Pushes() {
			run = &runs[i]
			break
		}
	}
	if run == nil {
		return "", ""
	}
	dev, err := s.store.GetDeviceInfo(ctx, run.DeviceID)
	if err != nil {
		s.logger().Warn("signature card: read device", "device", run.DeviceID, "error", err)
		return "", ""
	}
	// The key the job named signed the commits. Without one the first key of the device did.
	if item, err := s.store.GetWorkItem(ctx, itemID); err == nil {
		if p, err := s.store.RepositoryProfile(ctx, item.RepositoryID); err == nil && p.SigningKey != "" {
			return dev.Name, p.SigningKey
		}
	}
	var inv api.Inventory
	if json.Unmarshal(dev.Inventory, &inv) != nil {
		return dev.Name, ""
	}
	if keys := deviceKeys(inv); len(keys) > 0 {
		return dev.Name, keys[0]
	}
	return dev.Name, strings.TrimSpace(boundInventory(inv).SigningKey)
}
