package logger

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strings"

	"github.com/ehlo-pl/gomailtesttool/internal/common/errclass"
	"github.com/ehlo-pl/gomailtesttool/internal/common/quiet"
)

// SetupLogger configures a structured logger based on the provided configuration.
// Valid levels are: DEBUG, INFO, WARN, ERROR
// If verboseMode is true, it overrides logLevel to DEBUG.
// Returns a configured *slog.Logger that can be used throughout the application.
func SetupLogger(verboseMode bool, logLevel string) *slog.Logger {
	// Quiet mode: no diagnostic output at all.
	if quiet.Enabled() {
		return slog.New(slog.DiscardHandler)
	}

	// Determine log level
	level := ParseLogLevel(logLevel)

	// Verbose mode overrides log level to DEBUG
	if verboseMode {
		level = slog.LevelDebug
	}

	// Create handler options with the determined level
	opts := &slog.HandlerOptions{
		Level: level,
	}

	// Create a text handler that writes to stderr
	handler := slog.NewTextHandler(os.Stderr, opts)

	// Create and return the logger
	return slog.New(handler)
}

// ParseLogLevel converts a string log level to slog.Level.
// Defaults to INFO if an invalid level is provided.
func ParseLogLevel(levelStr string) slog.Level {
	switch strings.ToUpper(levelStr) {
	case "DEBUG":
		return slog.LevelDebug
	case "INFO":
		return slog.LevelInfo
	case "WARN", "WARNING":
		return slog.LevelWarn
	case "ERROR":
		return slog.LevelError
	default:
		// Default to INFO if invalid level provided
		return slog.LevelInfo
	}
}

// LogDebug logs a debug message if debug level is enabled
func LogDebug(logger *slog.Logger, msg string, args ...any) {
	if logger != nil {
		logger.Debug(msg, args...)
	}
}

// LogInfo logs an informational message
func LogInfo(logger *slog.Logger, msg string, args ...any) {
	if logger != nil {
		logger.Info(msg, args...)
	}
}

// LogWarn logs a warning message
func LogWarn(logger *slog.Logger, msg string, args ...any) {
	if logger != nil {
		logger.Warn(msg, args...)
	}
}

// LogError logs an error message.
//
// When the "error" attribute has a clear cause (authentication, DNS, network,
// TLS) the other attributes (host, port, username, ...) are left out, unless
// debug logging is on (--verbose or --loglevel DEBUG).
func LogError(logger *slog.Logger, msg string, args ...any) {
	if logger == nil {
		return
	}
	logger.Error(msg, CompactArgs(logger, args)...)
}

// CompactArgs applies the clear-cause rule described on LogError and returns
// the attributes that should actually be logged.
func CompactArgs(logger *slog.Logger, args []any) []any {
	if logger.Enabled(context.Background(), slog.LevelDebug) {
		return args
	}
	for i := 0; i+1 < len(args); i += 2 {
		if key, ok := args[i].(string); ok && key == "error" {
			if err, ok := args[i+1].(error); ok {
				if kind, _ := errclass.Classify(err); kind != errclass.Unknown {
					return []any{"error", err}
				}
			}
			break
		}
	}
	return args
}

// LogVerbose is a helper for verbose logging that writes directly to stderr.
// This is useful for diagnostic output that bypasses the structured logger.
func LogVerbose(verbose bool, format string, args ...interface{}) {
	if verbose {
		prefix := "[VERBOSE] "
		fmt.Fprintf(os.Stderr, prefix+format+"\n", args...)
	}
}
