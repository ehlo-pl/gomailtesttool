package gmail

import (
	"context"
	"log/slog"

	gmailapi "google.golang.org/api/gmail/v1"
)

// ValidateConfig runs the same validation the CLI applies before an action.
// config.Action must be set by the caller. It is exported for
// `gomailtest serve`, which loads Gmail credentials once at startup.
func ValidateConfig(config *Config) error {
	return validateConfiguration(config)
}

// NewGmailService builds an authenticated Gmail API service using the auth
// method in config and the least-privilege scopes for config.Action (or the
// explicit --scope override). For service-account and bearer-token auth no
// network call is made until the first API request.
func NewGmailService(ctx context.Context, config *Config, logger *slog.Logger) (*gmailapi.Service, error) {
	return newGmailService(ctx, config, logger)
}
