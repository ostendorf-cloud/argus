// Command argus-api is the Argus server: owner API, runner protocol and scheduler loop.
// The web app is its own image. It is configured by environment variables, see loadConfig.
package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/ostendorf-cloud/argus/internal/auth"
	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/ghoauth"
	"github.com/ostendorf-cloud/argus/internal/github"
	"github.com/ostendorf-cloud/argus/internal/logging"
	"github.com/ostendorf-cloud/argus/internal/secretbox"
	"github.com/ostendorf-cloud/argus/internal/server"
	"github.com/ostendorf-cloud/argus/internal/store"
	"github.com/ostendorf-cloud/argus/internal/webpush"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

// pushTTL is how long a push service keeps a message for a browser that is offline.
const pushTTL = 12 * time.Hour

// Defaults of the shutdown. The delay gives the load balancer time to see /readyz fail. The
// timeout bounds the wait for running requests and for the pass of the loop.
const (
	defaultShutdownDelay   = 3 * time.Second
	defaultShutdownTimeout = 20 * time.Second
	// maxHeaderBytes bounds the header of a request. The default of net/http is 1 MiB.
	maxHeaderBytes = 64 << 10
)

// config is the environment of the server.
type config struct {
	databaseURL string
	listen      string
	pushSubject string
	// metricsListen is the address of the metrics listener. Empty turns the metrics off.
	metricsListen string
	// shutdownDelay is how long the server stays ready-but-draining after SIGTERM before it
	// stops accepting. shutdownTimeout bounds the wait for requests and the running pass.
	shutdownDelay   time.Duration
	shutdownTimeout time.Duration
	auth            auth.Config
	// vault seals the GitHub tokens of the users in the database.
	vault  *secretbox.Box
	server server.Config
	// stepSeed holds the initial model of each step from ARGUS_MODEL_*. It only fills a step
	// that has no setting in the database yet.
	stepSeed map[core.StepType]core.StepSetting
}

// seedFromEnv builds the initial step settings. A variable that is set replaces the model
// of its step, the effort stays the default. Rework follows implement, because it has no
// variable of its own. An invalid model is an error that names the variable.
func seedFromEnv(getenv func(string) string) (map[core.StepType]core.StepSetting, []error) {
	seed := core.DefaultStepSettings()
	var errs []error
	set := func(name string, steps ...core.StepType) {
		v := getenv(name)
		if v == "" {
			return
		}
		if err := core.ValidModel(v); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
			return
		}
		for _, s := range steps {
			e := seed[s]
			e.Model = v
			seed[s] = e
		}
	}
	set("ARGUS_MODEL_PLAN", core.StepPlan)
	set("ARGUS_MODEL_IMPLEMENT", core.StepImplement, core.StepRework)
	set("ARGUS_MODEL_REVIEW", core.StepReview)
	return seed, errs
}

// removedVariables are settings of older versions. A variable that is set stops the start and
// says what replaces it: a stale setting must not look as if it still worked, least of all a
// token in the environment.
var removedVariables = map[string]string{
	"ARGUS_GITHUB_TOKEN":                "a personal access token is stored in the profile of each user, not in the environment",
	"ARGUS_GITHUB_APP_ID":               "the GitHub App mode is gone, each user stores a personal access token in the profile",
	"ARGUS_GITHUB_APP_PRIVATE_KEY":      "the GitHub App mode is gone, each user stores a personal access token in the profile",
	"ARGUS_GITHUB_APP_PRIVATE_KEY_FILE": "the GitHub App mode is gone, each user stores a personal access token in the profile",
	"ARGUS_GIT_AUTHOR_NAME":             "the author name is entered in the profile of each user",
	"ARGUS_GIT_AUTHOR_EMAIL":            "the author email is entered in the profile of each user",
	"ARGUS_OWNER_SUBJECT":               "the OIDC provider decides who may sign in, use ARGUS_OIDC_REQUIRED_GROUP to limit it",
	"ARGUS_OWNER_EMAIL":                 "the OIDC provider decides who may sign in, use ARGUS_OIDC_REQUIRED_GROUP to limit it",
}

// tokenKeyHelp tells how to make the key of the token vault.
const tokenKeyHelp = "create one with: openssl rand -base64 32"

// loadConfig reads the configuration. getenv is os.Getenv.
//
//	ARGUS_DATABASE_URL                 PostgreSQL URL, required
//	ARGUS_LISTEN                       listen address, default ":8080"
//	ARGUS_PUBLIC_URL                   external root of the server, required
//	ARGUS_TOKEN_KEY                    32 bytes in base64, required: seals the GitHub tokens of the users
//	ARGUS_TOKEN_KEY_OLD                the previous key while the key is rotated, optional
//	ARGUS_GITHUB_CLIENT_ID, ARGUS_GITHUB_CLIENT_SECRET   Sign in with GitHub, an OAuth app. Callback URL: <public URL>/auth/github/callback
//	ARGUS_GITHUB_ALLOWED_USERS         comma list of numeric GitHub user ids, each with an optional ":label"
//	ARGUS_GITHUB_ALLOWED_ORGS          comma list of numeric GitHub organisation ids. Both lists empty: nobody can sign in
//	ARGUS_OIDC_ISSUER, ARGUS_OIDC_CLIENT_ID, ARGUS_OIDC_CLIENT_SECRET   sign in with OIDC. Not together with GitHub
//	ARGUS_OIDC_REQUIRED_GROUP          only accounts in this group may sign in, optional
//	ARGUS_OIDC_GROUPS_CLAIM            claim that lists the groups, default "groups"
//	ARGUS_OWNER_TOKEN                  owner token login, active only while neither GitHub nor OIDC is configured
//	ARGUS_MODEL_IMPLEMENT, ARGUS_MODEL_REVIEW, ARGUS_MODEL_PLAN   initial model of the step, used once
//	                                   when the app has no setting yet. Default: see core.DefaultStepSettings.
//	                                   ARGUS_MODEL_IMPLEMENT also seeds rework. The app changes them later.
//	ARGUS_TICK 15s, ARGUS_LEASE 90s, ARGUS_MAX_WALL_TIME 45m, ARGUS_CI_GRACE 10m
//	ARGUS_WEBHOOK_URL                  base URL GitHub can reach, for example https://hooks.example.com. Empty turns the
//	                                   webhooks off. Only /webhooks/ must be reachable from GitHub. Not the public URL by default.
//	ARGUS_WEBHOOK_POLL                 poll pause of a waiting item of a repository with a working webhook, default 10m
//	ARGUS_PUSH_SUBJECT                 VAPID contact, default the public URL
//	ARGUS_DEFAULT_LOCALE               fallback locale of the web app, language and region, default "en-US"
//	ARGUS_LOG_FORMAT                   json (default) or text, read by main with ARGUS_LOG_LEVEL
//	ARGUS_LOG_LEVEL                    debug, info (default), warn or error
//	ARGUS_METRICS_LISTEN               address of the metrics listener, for example ":9090". Empty (default) turns the metrics off
//	ARGUS_HSTS                         true sends Strict-Transport-Security on every answer, default false
//	ARGUS_SHUTDOWN_DELAY               pause between the start of a shutdown and the stop of accepting, default 3s, 0s allowed
//	ARGUS_SHUTDOWN_TIMEOUT             bound for running requests and the running pass after that, default 20s
func loadConfig(getenv func(string) string) (config, error) {
	var errs []error
	for name, hint := range removedVariables {
		if getenv(name) != "" {
			errs = append(errs, fmt.Errorf("%s is not used any more: %s", name, hint))
		}
	}
	required := func(name string) string {
		v := getenv(name)
		if v == "" {
			errs = append(errs, fmt.Errorf("%s is not set", name))
		}
		return v
	}
	duration := func(name string, def time.Duration) time.Duration {
		v := getenv(name)
		if v == "" {
			return def
		}
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			errs = append(errs, fmt.Errorf("%s is not a positive duration", name))
			return def
		}
		return d
	}

	delay := func(name string, def time.Duration) time.Duration {
		v := getenv(name)
		if v == "" {
			return def
		}
		d, err := time.ParseDuration(v)
		if err != nil || d < 0 {
			errs = append(errs, fmt.Errorf("%s is not a duration of zero or more", name))
			return def
		}
		return d
	}
	hsts := false
	if v := getenv("ARGUS_HSTS"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			errs = append(errs, errors.New("ARGUS_HSTS is not true or false"))
		}
		hsts = b
	}

	publicURL := strings.TrimRight(required("ARGUS_PUBLIC_URL"), "/")
	c := config{
		databaseURL:     required("ARGUS_DATABASE_URL"),
		listen:          getenv("ARGUS_LISTEN"),
		pushSubject:     getenv("ARGUS_PUSH_SUBJECT"),
		metricsListen:   getenv("ARGUS_METRICS_LISTEN"),
		shutdownDelay:   delay("ARGUS_SHUTDOWN_DELAY", defaultShutdownDelay),
		shutdownTimeout: duration("ARGUS_SHUTDOWN_TIMEOUT", defaultShutdownTimeout),
		auth: auth.Config{
			PublicURL:        publicURL,
			OIDCIssuer:       getenv("ARGUS_OIDC_ISSUER"),
			OIDCClientID:     getenv("ARGUS_OIDC_CLIENT_ID"),
			OIDCClientSecret: getenv("ARGUS_OIDC_CLIENT_SECRET"),
			// The group settings only make sense with OIDC, auth.New refuses them otherwise.
			OIDCRequiredGroup: getenv("ARGUS_OIDC_REQUIRED_GROUP"),
			OIDCGroupsClaim:   getenv("ARGUS_OIDC_GROUPS_CLAIM"),
			OwnerToken:        getenv("ARGUS_OWNER_TOKEN"),
		},
		server: server.Config{
			Version:     version,
			PublicURL:   publicURL,
			Tick:        duration("ARGUS_TICK", 15*time.Second),
			Lease:       duration("ARGUS_LEASE", 90*time.Second),
			MaxWallTime: duration("ARGUS_MAX_WALL_TIME", 45*time.Minute),
			CIGrace:     duration("ARGUS_CI_GRACE", 10*time.Minute),
			HookedPoll:  duration("ARGUS_WEBHOOK_POLL", server.DefaultHookedPoll),
			WebhookURL:  strings.TrimRight(getenv("ARGUS_WEBHOOK_URL"), "/"),
			HSTS:        hsts,
		},
	}
	if u := c.server.WebhookURL; u != "" {
		if p, err := url.Parse(u); err != nil || (p.Scheme != "https" && p.Scheme != "http") || p.Hostname() == "" {
			errs = append(errs, errors.New("ARGUS_WEBHOOK_URL is not an http or https URL"))
		} else if p.Scheme == "http" && !isLocalHost(p.Hostname()) {
			errs = append(errs, errors.New("ARGUS_WEBHOOK_URL must use https, plain http is accepted only for localhost and loopback addresses"))
		}
	}
	c.vault = vaultFromEnv(getenv, &errs)
	c.auth.GitHub = githubLoginFromEnv(getenv, &errs)
	if c.auth.GitHub != nil && c.auth.OIDCIssuer != "" {
		errs = append(errs, errors.New("ARGUS_GITHUB_CLIENT_ID (Sign in with GitHub) and ARGUS_OIDC_ISSUER (OIDC) are both set: an installation has exactly one way to sign in, remove one of them"))
	}
	otherWay := c.auth.OIDCIssuer != "" || c.auth.GitHub != nil || getenv("ARGUS_GITHUB_CLIENT_ID") != ""
	if !otherWay && c.auth.OwnerToken == "" {
		errs = append(errs, errors.New("no way to sign in: set ARGUS_GITHUB_CLIENT_ID with ARGUS_GITHUB_CLIENT_SECRET, or ARGUS_OIDC_ISSUER with ARGUS_OIDC_CLIENT_ID, or ARGUS_OWNER_TOKEN"))
	}
	if c.auth.OIDCIssuer == "" && (c.auth.OIDCRequiredGroup != "" || c.auth.OIDCGroupsClaim != "") {
		errs = append(errs, errors.New("ARGUS_OIDC_REQUIRED_GROUP and ARGUS_OIDC_GROUPS_CLAIM need ARGUS_OIDC_ISSUER"))
	}
	if !otherWay && c.auth.OwnerToken != "" && len(c.auth.OwnerToken) < 32 {
		errs = append(errs, errors.New("ARGUS_OWNER_TOKEN needs at least 32 characters"))
	}
	if c.auth.OIDCIssuer != "" && c.auth.OIDCClientID == "" {
		errs = append(errs, errors.New("ARGUS_OIDC_CLIENT_ID is not set, OIDC needs it"))
	}
	var seedErrs []error
	c.stepSeed, seedErrs = seedFromEnv(getenv)
	errs = append(errs, seedErrs...)
	if c.server.DefaultLocale = getenv("ARGUS_DEFAULT_LOCALE"); c.server.DefaultLocale == "" {
		c.server.DefaultLocale = server.DefaultLocale
	}
	if err := server.ValidLocale(c.server.DefaultLocale); err != nil {
		errs = append(errs, fmt.Errorf("ARGUS_DEFAULT_LOCALE: %w", err))
	}
	if c.listen == "" {
		c.listen = ":8080"
	}
	if c.metricsListen != "" && c.metricsListen == c.listen {
		errs = append(errs, errors.New("ARGUS_METRICS_LISTEN must differ from ARGUS_LISTEN, the metrics never go on the public listener"))
	}
	if c.pushSubject == "" {
		c.pushSubject = publicURL
	}
	return c, errors.Join(errs...)
}

// githubLoginFromEnv reads Sign in with GitHub. It returns nil when none of the variables is
// set. A client id without a secret, a secret without an id, an allowlist without a client and a
// bad id in a list are errors that name the variable. An error never holds the secret.
func githubLoginFromEnv(getenv func(string) string, errs *[]error) *ghoauth.Client {
	cfg := ghoauth.Config{ClientID: getenv("ARGUS_GITHUB_CLIENT_ID"), ClientSecret: getenv("ARGUS_GITHUB_CLIENT_SECRET")}
	users, orgs := getenv("ARGUS_GITHUB_ALLOWED_USERS"), getenv("ARGUS_GITHUB_ALLOWED_ORGS")
	if cfg.ClientID == "" && cfg.ClientSecret == "" {
		if users != "" || orgs != "" {
			*errs = append(*errs, errors.New("ARGUS_GITHUB_ALLOWED_USERS and ARGUS_GITHUB_ALLOWED_ORGS need ARGUS_GITHUB_CLIENT_ID and ARGUS_GITHUB_CLIENT_SECRET"))
		}
		return nil
	}
	ok := true
	if cfg.ClientID == "" {
		*errs = append(*errs, errors.New("ARGUS_GITHUB_CLIENT_ID is not set, Sign in with GitHub needs it"))
		ok = false
	}
	if cfg.ClientSecret == "" {
		*errs = append(*errs, errors.New("ARGUS_GITHUB_CLIENT_SECRET is not set, Sign in with GitHub needs it"))
		ok = false
	}
	var err error
	if cfg.AllowedUsers, err = ghoauth.ParseIDList(users); err != nil {
		*errs = append(*errs, fmt.Errorf("ARGUS_GITHUB_ALLOWED_USERS: %w", err))
		ok = false
	}
	if cfg.AllowedOrgs, err = ghoauth.ParseIDList(orgs); err != nil {
		*errs = append(*errs, fmt.Errorf("ARGUS_GITHUB_ALLOWED_ORGS: %w", err))
		ok = false
	}
	if !ok {
		return nil
	}
	client, err := ghoauth.New(cfg, githubHTTPClient())
	if err != nil {
		*errs = append(*errs, err)
		return nil
	}
	return client
}

// isLocalHost reports whether host is localhost or a loopback address, the only hosts for
// which a webhook URL may use plain http.
func isLocalHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.IsLoopback()
}

// vaultFromEnv builds the box of the token vault from ARGUS_TOKEN_KEY and the optional
// ARGUS_TOKEN_KEY_OLD. An error names the variable and never holds a key.
func vaultFromEnv(getenv func(string) string, errs *[]error) *secretbox.Box {
	text := getenv("ARGUS_TOKEN_KEY")
	if text == "" {
		*errs = append(*errs, fmt.Errorf("ARGUS_TOKEN_KEY is not set, %s", tokenKeyHelp))
		return nil
	}
	current, err := secretbox.ParseKey(text)
	if err != nil {
		*errs = append(*errs, fmt.Errorf("ARGUS_TOKEN_KEY: %w, %s", err, tokenKeyHelp))
		return nil
	}
	var old [][]byte
	if oldText := getenv("ARGUS_TOKEN_KEY_OLD"); oldText != "" {
		k, err := secretbox.ParseKey(oldText)
		if err != nil {
			*errs = append(*errs, fmt.Errorf("ARGUS_TOKEN_KEY_OLD: %w", err))
			return nil
		}
		old = append(old, k)
	}
	box, err := secretbox.New(current, old...)
	if err != nil {
		*errs = append(*errs, fmt.Errorf("ARGUS_TOKEN_KEY and ARGUS_TOKEN_KEY_OLD: %w", err))
		return nil
	}
	return box
}

// githubHTTPClient bounds every call to GitHub. It follows a redirect only to the host and
// scheme the request started with, so the credential of a call never travels elsewhere.
func githubHTTPClient() *http.Client {
	return &http.Client{
		Timeout: 30 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			first := via[0].URL
			if len(via) >= 5 || req.URL.Host != first.Host || req.URL.Scheme != first.Scheme {
				return errors.New("redirect refused")
			}
			return nil
		},
	}
}

// pushHTTPClient bounds every call to a push service. The endpoint comes from a browser, so
// the client connects to public addresses only and follows no redirect (webpush.NewClient).
func pushHTTPClient() *http.Client { return webpush.NewClient() }

// pusher sends web push messages with the VAPID keys of the server.
type pusher struct {
	http    *http.Client
	keys    webpush.Keys
	subject string
}

func (p pusher) Send(ctx context.Context, sub webpush.Subscription, payload []byte) error {
	return webpush.Send(ctx, p.http, sub, p.keys, p.subject, payload, pushTTL)
}

// vapidKeys loads the key pair of the server and creates it on first start. The secret
// holds the 32 byte private scalar followed by the 65 byte public point.
func vapidKeys(ctx context.Context, st *store.DB) (webpush.Keys, error) {
	const privateSize, publicSize = 32, 65
	raw, err := st.SealedSecret(ctx, "vapid", privateSize+publicSize, func() ([]byte, error) {
		k, err := webpush.GenerateKeys()
		if err != nil {
			return nil, err
		}
		if len(k.Private) != privateSize || len(k.Public) != publicSize {
			return nil, errors.New("generated VAPID keys have the wrong size")
		}
		return append(append([]byte{}, k.Private...), k.Public...), nil
	})
	if err != nil {
		return webpush.Keys{}, err
	}
	if len(raw) != privateSize+publicSize {
		return webpush.Keys{}, errors.New("stored VAPID keys have the wrong size")
	}
	return webpush.Keys{Private: raw[:privateSize], Public: raw[privateSize:]}, nil
}

func run(ctx context.Context, log *slog.Logger) error {
	cfg, err := loadConfig(os.Getenv)
	if err != nil {
		return err
	}

	// The listener starts before the database is opened. The migrations run in store.Open, and
	// during that time /healthz answers 200 and /readyz answers 503.
	metrics := server.NewMetrics(version)
	gate := server.NewGate(metrics)
	ln, err := net.Listen("tcp", cfg.listen)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	httpServer := &http.Server{
		Addr:              cfg.listen,
		Handler:           gate,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		// A poll of a runner ends after 35 seconds at most, and the read of a knowledge bundle is
		// the slowest answer otherwise, so one minute covers both. The server package orders the
		// limits of a poll below this value.
		WriteTimeout:   server.HTTPWriteTimeout,
		IdleTimeout:    2 * time.Minute,
		MaxHeaderBytes: maxHeaderBytes,
	}
	serveErr := make(chan error, 2)
	go func() { serveErr <- httpServer.Serve(ln) }()
	defer func() { _ = httpServer.Close() }()
	var metricsServer *http.Server
	if cfg.metricsListen != "" {
		mln, err := net.Listen("tcp", cfg.metricsListen)
		if err != nil {
			return fmt.Errorf("listen for the metrics: %w", err)
		}
		metricsServer = &http.Server{
			Handler:           metrics.MetricsMux(),
			ReadHeaderTimeout: 5 * time.Second,
			ReadTimeout:       10 * time.Second,
			WriteTimeout:      15 * time.Second,
			IdleTimeout:       time.Minute,
			MaxHeaderBytes:    maxHeaderBytes,
		}
		go func() { serveErr <- metricsServer.Serve(mln) }()
		defer func() { _ = metricsServer.Close() }()
		log.Info("metrics listener started", "listen", cfg.metricsListen)
	}
	log.Info("listening", "listen", cfg.listen, "ready", false)

	st, err := store.Open(ctx, cfg.databaseURL)
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}
	defer st.Close()
	st.SetVault(cfg.vault)
	// The configured seed is for the workspace of every new user.
	st.StepSeed = cfg.stepSeed
	// Tokens sealed under the old key are sealed again under the current one. A token no key
	// opens stays as it is: its user stores a new one.
	rotated, unreadable, err := st.RotateTokens(ctx)
	if err != nil {
		return fmt.Errorf("rotate the stored tokens: %w", err)
	}
	if rotated > 0 || unreadable > 0 {
		log.Info("token vault checked", "sealed_again", rotated, "unreadable", unreadable)
	}

	cfg.auth.CookieKey, err = st.SealedSecret(ctx, "cookie_key", 32, func() ([]byte, error) {
		key := make([]byte, 32)
		_, err := rand.Read(key)
		return key, err
	})
	if err != nil {
		return err
	}
	keys, err := vapidKeys(ctx, st)
	if err != nil {
		return err
	}
	cfg.server.PushPublicKey = keys.PublicKeyBase64()

	login, err := auth.New(cfg.auth, st, nil)
	if err != nil {
		return err
	}
	log.Info("login way", "way", login.Way())
	if login.OwnerTokenIgnored() {
		log.Warn("ARGUS_OWNER_TOKEN is ignored because another way to sign in is configured, an installation has one way to sign in", "way", login.Way())
	}
	var freshen func(context.Context, string) error
	var checkAllowlist func(context.Context) error
	var accountEmails func(context.Context, string) ([]ghoauth.Email, error)
	var accountKeys func(context.Context, string) ([]ghoauth.SigningKey, error)
	var addKey func(context.Context, string, string, string) error
	if gh := cfg.auth.GitHub; gh != nil {
		lists := gh.Config()
		if len(lists.AllowedUsers) == 0 && len(lists.AllowedOrgs) == 0 {
			log.Warn("Sign in with GitHub has no allowlist, nobody can sign in: set ARGUS_GITHUB_ALLOWED_USERS or ARGUS_GITHUB_ALLOWED_ORGS")
		}
		log.Info("sign in with GitHub", "callback_url", cfg.server.PublicURL+auth.GitHubCallbackPath,
			"allowed_users", len(lists.AllowedUsers), "allowed_orgs", len(lists.AllowedOrgs))
		tokens := ghoauth.NewTokens(gh, st, log)
		// A user who left the allowlist while the server was down loses access now.
		removed, err := tokens.EnforceAllowlist(ctx)
		if err != nil {
			return fmt.Errorf("check the allowlist: %w", err)
		}
		if removed > 0 {
			log.Warn("users removed at start, they are not on the allowlist", "count", removed)
		}
		freshen = tokens.Fresh
		accountEmails = gh.Emails
		accountKeys, addKey = gh.SigningKeys, gh.AddSigningKey
		// The loop checks every user once in 24 hours, also those whose token never expires.
		checkAllowlist = func(ctx context.Context) error {
			_, err := tokens.CheckDue(ctx)
			return err
		}
	}
	srv := server.New(cfg.server, server.Deps{
		DB: st, Auth: login, Log: log,
		Freshen: freshen, CheckAllowlist: checkAllowlist, AccountEmails: accountEmails,
		AccountSigningKeys: accountKeys, AddSigningKey: addKey,
		// Every call to GitHub runs in the name of a user, with the token of that user.
		NewGitHub: func(token string) (server.GitHub, error) {
			c, err := github.New(github.Config{Token: token}, meteredGitHubClient(metrics))
			if err != nil {
				return nil, err
			}
			return c, nil
		},
		InspectToken: func(ctx context.Context, token string) (github.TokenInfo, error) {
			c, err := github.New(github.Config{Token: token}, meteredGitHubClient(metrics))
			if err != nil {
				return github.TokenInfo{}, err
			}
			return c.Inspect(ctx)
		},
		Push:    pusher{http: pushHTTPClient(), keys: keys, subject: cfg.pushSubject},
		Metrics: metrics,
	})

	stopLoop := make(chan struct{})
	loopDone := make(chan error, 1)
	go func() { loopDone <- srv.RunUntil(stopLoop, cfg.shutdownTimeout) }()
	gate.Serve(srv.Handler(), st.Ping)
	log.Info("server started", "listen", cfg.listen, "public_url", cfg.server.PublicURL, "ready", true)

	select {
	case err := <-serveErr:
		close(stopLoop)
		return errors.Join(fmt.Errorf("serve: %w", err), <-loopDone)
	case <-ctx.Done():
	}
	return shutdown(log, cfg, gate, httpServer, metricsServer, stopLoop, loopDone, srv.Wait)
}

// shutdown is the end of the process after SIGTERM or SIGINT. First /readyz fails and the
// server keeps serving for the shutdown delay, so the load balancer drops the pod. Then it
// stops accepting and waits for the running requests. The loop finishes its pass in the same
// time. Both are bound by the shutdown timeout. The server holds no lease: the lease of a run
// is a row that the runner renews, so there is nothing to release.
func shutdown(log *slog.Logger, cfg config, gate *server.Gate, httpServer, metricsServer *http.Server,
	stopLoop chan struct{}, loopDone <-chan error, wait func()) error {
	log.Info("shutting down", "delay", cfg.shutdownDelay, "timeout", cfg.shutdownTimeout)
	gate.Drain()
	time.Sleep(cfg.shutdownDelay)
	close(stopLoop)
	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.shutdownTimeout)
	defer cancel()
	err := httpServer.Shutdown(shutdownCtx)
	if metricsServer != nil {
		_ = metricsServer.Shutdown(shutdownCtx)
	}
	loopErr := <-loopDone
	// Web push deliveries end by their own deadline.
	wait()
	if err != nil {
		return fmt.Errorf("shutdown: %w", err)
	}
	if loopErr != nil {
		return fmt.Errorf("shutdown: %w", loopErr)
	}
	log.Info("shutdown complete")
	return nil
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		if err := healthcheck(os.Getenv); err != nil {
			_, _ = fmt.Fprintln(os.Stderr, "argus-api:", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "user" {
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		defer stop()
		cmd := newUserCommand(realUserDeps(os.Getenv, os.Stdin, os.Stdout))
		cmd.SetArgs(os.Args[2:])
		cmd.SetOut(os.Stdout)
		if err := cmd.ExecuteContext(ctx); err != nil {
			_, _ = fmt.Fprintln(os.Stderr, "argus-api:", err)
			stop()
			os.Exit(1)
		}
		return
	}
	log, err := logging.New(os.Stdout, os.Getenv, logging.JSON)
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "argus-api:", err)
		os.Exit(1)
	}
	slog.SetDefault(log)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, log); err != nil {
		if ctx.Err() != nil && errors.Is(err, context.Canceled) {
			// A signal arrived while the server started, for example during a migration.
			log.Info("stopped while starting")
			return
		}
		log.Error("server stopped", "error", err)
		os.Exit(1)
	}
}
