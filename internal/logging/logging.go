// Package logging builds the slog logger of both binaries from the environment.
//
//	ARGUS_LOG_FORMAT   json or text. Each binary has its own default.
//	ARGUS_LOG_LEVEL    debug, info, warn or error. Default info.
package logging

import (
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
)

// Names of the variables, shared so the service definition and the help text agree.
const (
	FormatEnv = "ARGUS_LOG_FORMAT"
	LevelEnv  = "ARGUS_LOG_LEVEL"
)

// Formats of a log line.
const (
	JSON = "json"
	Text = "text"
)

// New builds the logger for w. getenv reads the variables, defaultFormat applies when
// ARGUS_LOG_FORMAT is empty. An invalid value is an error that names the variable and the
// accepted values.
func New(w io.Writer, getenv func(string) string, defaultFormat string) (*slog.Logger, error) {
	format := strings.ToLower(strings.TrimSpace(getenv(FormatEnv)))
	if format == "" {
		format = defaultFormat
	}
	level, err := ParseLevel(getenv(LevelEnv))
	if err != nil {
		return nil, err
	}
	opts := &slog.HandlerOptions{Level: level}
	switch format {
	case JSON:
		return slog.New(contextHandler{slog.NewJSONHandler(w, opts)}), nil
	case Text:
		return slog.New(contextHandler{slog.NewTextHandler(w, opts)}), nil
	}
	return nil, fmt.Errorf("%s=%q is not valid, use json or text", FormatEnv, getenv(FormatEnv))
}

// ParseLevel reads a level name. Empty means info.
func ParseLevel(s string) (slog.Level, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "info":
		return slog.LevelInfo, nil
	case "debug":
		return slog.LevelDebug, nil
	case "warn":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	}
	return 0, fmt.Errorf("%s=%q is not valid, use debug, info, warn or error", LevelEnv, s)
}

// IsTerminal reports whether f is a character device, such as a terminal. A file, a pipe,
// the null device and a service log are not.
func IsTerminal(f *os.File) bool {
	info, err := f.Stat()
	if err != nil || info.Mode()&os.ModeCharDevice == 0 {
		return false
	}
	null, err := os.Stat(os.DevNull)
	return err != nil || !os.SameFile(info, null)
}

// RunnerDefault is the default format of the runner: text for a person at a terminal,
// JSON for a service whose output goes to a file or a collector.
func RunnerDefault(stderr *os.File) string {
	if IsTerminal(stderr) {
		return Text
	}
	return JSON
}
