package smtp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/ehlo-pl/gomailtesttool/internal/common/logger"
	mimebuilder "github.com/ehlo-pl/gomailtesttool/internal/common/mime"
	"github.com/ehlo-pl/gomailtesttool/internal/queue"
)

// composeMessage returns the complete message for config and its Message-ID.
// An .eml --template already provides the message (config.RawMessage); its
// Message-ID is replaced only if --messageid or --messageidsuffix is set.
func composeMessage(config *Config, slogLogger *slog.Logger) (data []byte, messageID string, err error) {
	if config.Prepared != nil {
		return config.Prepared.Raw, config.Prepared.MessageID, nil
	}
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
	if err := config.Queue.Validate(); err != nil {
		return err
	}
	if config.Queue.Mode == queue.ModeAlways && config.UseMX {
		return errors.New("cannot use both --queue=always and --use-mx: a queued message needs a fixed server (--host)")
	}
	return nil
}

// enqueueMail stores the message in the queue instead of sending it.
func enqueueMail(ctx context.Context, config *Config, csvLogger logger.Logger, slogLogger *slog.Logger) error {
	if err := writeSMTPCSVHeader(csvLogger, sendMailColumns); err != nil {
		logger.LogError(slogLogger, "Failed to write CSV header", "error", err)
	}
	message, err := BuildQueued(config, slogLogger)
	if err == nil {
		err = queue.Submit(ctx, config.Queue, message)
	}

	status, messageID, errText := queue.StatusQueued, "", ""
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
	return err
}

// sendOrQueue sends the message, and queues it if it was not accepted because
// of a temporary problem.
func sendOrQueue(ctx context.Context, config *Config, csvLogger logger.Logger, slogLogger *slog.Logger) error {
	if config.UseMX { // the queue needs a fixed server
		return SendMail(ctx, config, csvLogger, slogLogger)
	}
	return queue.SendOrQueue(ctx, config.Queue, func() (*queue.Message, error) { return BuildQueued(config, slogLogger) }, csvLogger, slogLogger,
		func(m *queue.Message, csv logger.Logger) error {
			return SendMail(ctx, directConfig(config, m), csv, slogLogger)
		})
}

// directConfig returns the settings for sending m, the copy of the message for
// the queue, directly.
func directConfig(config *Config, m *queue.Message) *Config {
	cfg := *config
	cfg.Prepared = m
	if config.RawMessage != nil && config.RawMessageID == "" && config.MessageID == "" && config.MessageIDSuffix == "" {
		// An .eml template without a Message-ID is sent as it is. Only the copy
		// for the queue gets one.
		cfg.Prepared = nil
	}
	return &cfg
}
