// Command argus-api is the Argus server: owner API, runner protocol and scheduler loop.
// The web app is its own image. It is configured by environment variables, see loadConfig.
package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/auth"
	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/github"
	"github.com/ostendorf-cloud/argus/internal/logging"
	"github.com/ostendorf-cloud/argus/internal/server"
	"github.com/ostendorf-cloud/argus/internal/store"
	"github.com/ostendorf-cloud/argus/internal/webpush"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

// pushTTL is how long a push service keeps a message for a browser that is offline.
const pushTTL = 12 * time.Hour

// config is the environment of the server.
type config struct {
	databaseURL string
	listen      string
	pushSubject string
	auth        auth.Config
	github      github.Config
	server      server.Config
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

// loadConfig reads the configuration. getenv is os.Getenv, readFile is os.ReadFile.
//
//	ARGUS_DATABASE_URL                 PostgreSQL URL, required
//	ARGUS_LISTEN                       listen address, default ":8080"
//	ARGUS_PUBLIC_URL                   external root of the server, required
//	ARGUS_OIDC_ISSUER, ARGUS_OIDC_CLIENT_ID, ARGUS_OIDC_CLIENT_SECRET
//	ARGUS_OWNER_SUBJECT, ARGUS_OWNER_EMAIL, ARGUS_OWNER_TOKEN
//	ARGUS_GITHUB_TOKEN                 a token, or the GitHub App below
//	ARGUS_GITHUB_APP_ID                the id of the GitHub App
//	ARGUS_GITHUB_APP_PRIVATE_KEY       its private key as PEM text, or
//	ARGUS_GITHUB_APP_PRIVATE_KEY_FILE  the path of a file that holds it. Both set is an error.
//	ARGUS_MODEL_IMPLEMENT, ARGUS_MODEL_REVIEW, ARGUS_MODEL_PLAN   initial model of the step, used once
//	                                   when the app has no setting yet. Default: see core.DefaultStepSettings.
//	                                   ARGUS_MODEL_IMPLEMENT also seeds rework. The app changes them later.
//	ARGUS_TICK 15s, ARGUS_LEASE 90s, ARGUS_MAX_WALL_TIME 45m, ARGUS_CI_GRACE 10m
//	ARGUS_PUSH_SUBJECT                 VAPID contact, default the public URL
//	ARGUS_DEFAULT_LOCALE               fallback locale of the web app, language and region, default "en-US"
//	ARGUS_LOG_FORMAT                   json (default) or text, read by main with ARGUS_LOG_LEVEL
//	ARGUS_LOG_LEVEL                    debug, info (default), warn or error
//	ARGUS_GIT_AUTHOR_NAME           name of the author and committer of every commit, required
//	ARGUS_GIT_AUTHOR_EMAIL             their email, required. Both also sign the commits off.
func loadConfig(getenv func(string) string, readFile func(string) ([]byte, error)) (config, error) {
	var errs []error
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

	publicURL := strings.TrimRight(required("ARGUS_PUBLIC_URL"), "/")
	c := config{
		databaseURL: required("ARGUS_DATABASE_URL"),
		listen:      getenv("ARGUS_LISTEN"),
		pushSubject: getenv("ARGUS_PUSH_SUBJECT"),
		auth: auth.Config{
			PublicURL:        publicURL,
			OIDCIssuer:       getenv("ARGUS_OIDC_ISSUER"),
			OIDCClientID:     getenv("ARGUS_OIDC_CLIENT_ID"),
			OIDCClientSecret: getenv("ARGUS_OIDC_CLIENT_SECRET"),
			OwnerSubject:     getenv("ARGUS_OWNER_SUBJECT"),
			OwnerEmail:       getenv("ARGUS_OWNER_EMAIL"),
			OwnerToken:       getenv("ARGUS_OWNER_TOKEN"),
		},
		github: github.Config{AppID: getenv("ARGUS_GITHUB_APP_ID"), Token: getenv("ARGUS_GITHUB_TOKEN")},
		server: server.Config{
			Version:     version,
			PublicURL:   publicURL,
			Tick:        duration("ARGUS_TICK", 15*time.Second),
			Lease:       duration("ARGUS_LEASE", 90*time.Second),
			MaxWallTime: duration("ARGUS_MAX_WALL_TIME", 45*time.Minute),
			CIGrace:     duration("ARGUS_CI_GRACE", 10*time.Minute),
			// No default: nobody else's name may end up in the commits of a deployment.
			GitIdentity: api.GitIdentity{Name: required("ARGUS_GIT_AUTHOR_NAME"), Email: required("ARGUS_GIT_AUTHOR_EMAIL")},
		},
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
	if id := c.server.GitIdentity; id.Name != "" && id.Email != "" {
		if err := server.ValidGitIdentity(id); err != nil {
			errs = append(errs, fmt.Errorf("ARGUS_GIT_AUTHOR_NAME and ARGUS_GIT_AUTHOR_EMAIL: %w", err))
		}
	}
	if c.listen == "" {
		c.listen = ":8080"
	}
	if c.pushSubject == "" {
		c.pushSubject = publicURL
	}
	// The key comes as text or as a file. An error names the variable, never the key.
	text, file := getenv("ARGUS_GITHUB_APP_PRIVATE_KEY"), getenv("ARGUS_GITHUB_APP_PRIVATE_KEY_FILE")
	switch {
	case text != "" && file != "":
		errs = append(errs, errors.New("ARGUS_GITHUB_APP_PRIVATE_KEY and ARGUS_GITHUB_APP_PRIVATE_KEY_FILE are both set, set one"))
	case text != "":
		c.github.PrivateKeyPEM = []byte(text)
	case file != "":
		key, err := readFile(file)
		if err != nil {
			errs = append(errs, fmt.Errorf("ARGUS_GITHUB_APP_PRIVATE_KEY_FILE: %w", err))
		}
		c.github.PrivateKeyPEM = key
	}
	return c, errors.Join(errs...)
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

// pushHTTPClient bounds every call to a push service. The endpoint comes from a browser,
// so a redirect is never followed: it could point anywhere, also into the cluster.
func pushHTTPClient() *http.Client {
	return &http.Client{
		Timeout:       10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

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
	raw, err := st.Secret(ctx, "vapid", func() ([]byte, error) {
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
	cfg, err := loadConfig(os.Getenv, os.ReadFile)
	if err != nil {
		return err
	}
	st, err := store.Open(ctx, cfg.databaseURL)
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}
	defer st.Close()
	// The configured seed is for the default workspace, the only one that exists for now.
	if err := st.Workspace(store.DefaultWorkspaceID).SeedStepSettings(ctx, cfg.stepSeed); err != nil {
		return err
	}

	cfg.auth.CookieKey, err = st.Secret(ctx, "cookie_key", func() ([]byte, error) {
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

	login, err := auth.New(cfg.auth, nil)
	if err != nil {
		return err
	}
	gh, err := github.New(cfg.github, githubHTTPClient())
	if err != nil {
		return err
	}
	srv := server.New(cfg.server, server.Deps{
		DB: st, GitHub: gh, Auth: login, Log: log,
		Push: pusher{http: pushHTTPClient(), keys: keys, subject: cfg.pushSubject},
	})

	httpServer := &http.Server{
		Addr:              cfg.listen,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
	loopDone := make(chan struct{})
	go func() {
		defer close(loopDone)
		srv.Run(ctx)
	}()
	serveErr := make(chan error, 1)
	go func() { serveErr <- httpServer.ListenAndServe() }()
	log.Info("server started", "listen", cfg.listen, "public_url", cfg.server.PublicURL)

	select {
	case err := <-serveErr:
		return fmt.Errorf("serve: %w", err)
	case <-ctx.Done():
	}
	log.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	err = httpServer.Shutdown(shutdownCtx)
	<-loopDone
	// Web push deliveries end by their own deadline.
	srv.Wait()
	return err
}

func main() {
	log, err := logging.New(os.Stdout, os.Getenv, logging.JSON)
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "argus-api:", err)
		os.Exit(1)
	}
	slog.SetDefault(log)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, log); err != nil {
		log.Error("server stopped", "error", err)
		os.Exit(1)
	}
}
