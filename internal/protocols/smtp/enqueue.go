package smtp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/ehlo-pl/gomailtesttool/internal/common/logger"
	mimebuilder "github.com/ehlo-pl/gomailtesttool/internal/common/mime"
	"github.com/ehlo-pl/gomailtesttool/internal/common/quiet"
	"github.com/ehlo-pl/gomailtesttool/internal/queue"
)

// statusQueued is the result log status of a message put in the queue.
const statusQueued = "QUEUED"

// composeMessage returns the complete message for config and its Message-ID.
// An .eml --template already provides the message (config.RawMessage); its
// Message-ID is replaced only if --messageid or --messageidsuffix is set.
func composeMessage(config *Config, slogLogger *slog.Logger) (data []byte, messageID string, err error) {
	if config.RawMessage != nil && config.MessageID == "" && config.MessageIDSuffix == "" {
		return config.RawMessage, config.RawMessageID, nil
	}
	defaultID := config.RawMessageID
	if defaultID == "" {
		defaultID = generateMessageID(config.Host)
	}
	messageID, err = mimebuilder.ResolveMessageID(config.MessageID, config.MessageIDSuffix, defaultID)
	if err != nil {
		return nil, "", fmt.Errorf("invalid Message-ID: %w", err)
	}
	if config.RawMessage != nil {
		if data, err = replaceRawMessageID(config.RawMessage, messageID); err != nil {
			return nil, "", fmt.Errorf("failed to set template Message-ID: %w", err)
		}
		return data, messageID, nil
	}
	if data, err = buildMIMEMessageWithID(config, slogLogger, messageID); err != nil {
		return nil, "", fmt.Errorf("failed to build email message: %w", err)
	}
	return data, messageID, nil
}

// BuildQueued renders the message of config for the queue. Attachments are
// read now, and the Message-ID is final, so that a message delivered twice can
// be recognised. Credentials are not part of the result.
func BuildQueued(config *Config, slogLogger *slog.Logger) (*queue.Message, error) {
	data, messageID, err := composeMessage(config, slogLogger)
	if err != nil {
		return nil, err
	}
	if messageID == "" { // .eml template without a Message-ID
		messageID = generateMessageID(config.Host)
		if data, err = replaceRawMessageID(data, messageID); err != nil {
			return nil, fmt.Errorf("failed to set template Message-ID: %w", err)
		}
	}
	return &queue.Message{
		Backend:   queue.BackendSMTP,
		Route:     Route(config),
		From:      config.From,
		To:        collectEnvelopeRecipients(config),
		Subject:   config.Subject,
		MessageID: messageID,
		Raw:       data,
	}, nil
}

// validateQueue checks the options that --queue does not support.
func validateQueue(config *Config) error {
	if config.Queue && config.UseMX {
		return errors.New("cannot use both --queue and --use-mx: a queued message needs a fixed server (--host)")
	}
	return nil
}

// enqueueMail stores the message in the queue instead of sending it.
func enqueueMail(ctx context.Context, config *Config, csvLogger logger.Logger, slogLogger *slog.Logger) error {
	if err := writeSMTPCSVHeader(csvLogger, sendMailColumns); err != nil {
		logger.LogError(slogLogger, "Failed to write CSV header", "error", err)
	}
	id, message, err := storeMail(ctx, config, slogLogger)

	status, messageID, errText := statusQueued, "", ""
	if err != nil {
		status, errText = "FAILURE", err.Error()
	} else {
		messageID = message.MessageID
	}
	bodyType := "Text"
	if config.BodyHTML != "" {
		bodyType = "HTML"
	}
	if config.RawMessage != nil {
		bodyType = "EML"
	}
	if logErr := writeSMTPCSVRow(csvLogger, []string{
		config.Action, status, config.Host, fmt.Sprint(config.Port), config.ConnectAddress,
		config.From, strings.Join(config.To, ", "), strings.Join(config.Cc, ", "), strings.Join(config.Bcc, ", "),
		config.Subject, bodyType, fmt.Sprint(len(config.Attachments) + len(config.InlineAttachments)), "", messageID,
		"", "", "", "", "", "", "", "", "", // no TLS info, the server is not contacted
		errText,
	}); logErr != nil {
		logger.LogError(slogLogger, "Failed to write CSV row", "error", logErr)
	}
	if err != nil {
		return err
	}

	fmt.Printf("✓ Message queued for %s\n", message.Route)
	fmt.Printf("  Queue ID:   %s\n", id)
	fmt.Printf("  Message-ID: <%s>\n", messageID)
	fmt.Println("\nIt is delivered by 'gomailtest serve --queue' or 'gomailtest queue run' using the same server.")
	quiet.Row(id)
	return nil
}

func storeMail(ctx context.Context, config *Config, slogLogger *slog.Logger) (string, *queue.Message, error) {
	message, err := BuildQueued(config, slogLogger)
	if err != nil {
		return "", nil, err
	}
	store, err := queue.Open(ctx, config.QueueDB)
	if err != nil {
		return "", nil, err
	}
	defer func() { _ = store.Close() }()
	id, err := store.Enqueue(ctx, message, 0)
	return id, message, err
}
