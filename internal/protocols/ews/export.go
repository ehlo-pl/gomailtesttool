package ews

import (
	"context"
	"log/slog"

	"github.com/ehlo-pl/gomailtesttool/internal/common/logger"
)

// ValidateConfig runs the same validation the CLI applies before an action,
// including resolving an "auto" auth method. config.Action must be set by the
// caller. It is exported for `gomailtest serve`, which loads EWS credentials
// once at startup and validates each request's message before sending.
func ValidateConfig(config *Config) error {
	return validateConfiguration(config)
}

// SendMail sends a message via EWS CreateItem using config, exactly as
// `gomailtest ews sendmail` does after flag parsing and template resolution.
// csvLogger may be nil, in which case no CSV result row is written.
func SendMail(ctx context.Context, config *Config, csvLogger logger.Logger, slogLogger *slog.Logger) error {
	return sendMail(ctx, config, csvLogger, slogLogger)
}
