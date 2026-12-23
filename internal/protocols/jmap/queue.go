package jmap

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"strings"

	"github.com/ehlo-pl/gomailtesttool/internal/common/email"
	"github.com/ehlo-pl/gomailtesttool/internal/common/logger"
	mimebuilder "github.com/ehlo-pl/gomailtesttool/internal/common/mime"
	"github.com/ehlo-pl/gomailtesttool/internal/common/send"
	"github.com/ehlo-pl/gomailtesttool/internal/jmap/protocol"
	"github.com/ehlo-pl/gomailtesttool/internal/queue"
)

var errQueueUsername = errors.New("the queue needs the JMAP user name (--username or JMAPUSERNAME)")

// ValidateConfig runs the same validation the CLI applies before an action.
// config.Action must be set by the caller.
func ValidateConfig(config *Config) error { return validateConfiguration(config) }

// Route names the server and the user that config sends as. Queued messages
// are delivered only by a worker with the same route.
func Route(config *Config) string {
	route := "jmap:" + config.Username + "@" + net.JoinHostPort(config.Host, strconv.Itoa(config.Port))
	if config.ConnectAddress != "" {
		route += "@" + config.ConnectAddress
	}
	return strings.ToLower(route)
}

// queuedEmail is the stored form of a message.
type queuedEmail struct {
	SaveToSent bool   `json:"saveToSent"`
	MIME       []byte `json:"mime"`
}

// BuildQueued renders the complete message of config. It is imported as is on
// delivery, like a message sent with --messageid, so that its Message-ID stays
// the same if it has to be sent again. Attachments are read now. No
// credentials are part of the result.
func BuildQueued(config *Config, slogLogger *slog.Logger) (*queue.Message, error) {
	if config.Username == "" {
		return nil, errQueueUsername
	}
	headers, err := email.ParseHeaders(config.Headers)
	if err != nil {
		return nil, err
	}
	regular, inline, err := loadAttachments(config, slogLogger)
	if err != nil {
		return nil, err
	}
	messageID, err := mimebuilder.ResolveMessageID(config.MessageID, config.MessageIDSuffix, mimebuilder.GenerateMessageID(config.Host, "jmaptool"))
	if err != nil {
		return nil, err
	}
	from := senderAddress(config)
	raw, err := composeMessage(config, from, messageID, headers, regular, inline)
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(queuedEmail{SaveToSent: config.SaveToSent, MIME: raw})
	if err != nil {
		return nil, err
	}
	m := &queue.Message{Backend: queue.BackendJMAP, Route: Route(config), From: from, Subject: config.Subject, MessageID: messageID, Raw: payload}
	for _, list := range [][]string{config.To, config.Cc, config.Bcc} {
		m.To = append(m.To, list...)
	}
	return m, nil
}

// enqueueMail stores the message in the queue instead of sending it.
func enqueueMail(ctx context.Context, config *Config, csvLogger logger.Logger, slogLogger *slog.Logger) error {
	m, err := BuildQueued(config, slogLogger)
	if err == nil {
		err = queue.Submit(ctx, config.Queue, m)
	}
	status, errText := queue.StatusQueued, ""
	if err != nil {
		status, errText = "FAILURE", err.Error()
	}
	writeSendMailRow(config, csvLogger, slogLogger, status, errText)
	return err
}

// queueSender submits the messages made by BuildQueued. It keeps the JMAP
// session, mailboxes and identities between messages. Use one per goroutine.
type queueSender struct {
	config     *Config
	client     *JMAPClient
	mailboxes  []protocol.Mailbox
	identities []protocol.Identity
}

// NewQueueSender returns a sender for queued messages of the configured user.
func NewQueueSender(config *Config) (send.Sender, error) {
	if err := jmapHostOK(config); err != nil {
		return nil, err
	}
	if config.Username == "" {
		return nil, errQueueUsername
	}
	return &queueSender{config: config}, nil
}

// connect discovers what a submission needs.
func (s *queueSender) connect(ctx context.Context) error {
	if s.client != nil {
		return nil
	}
	client := NewJMAPClient(s.config)
	client.httpClient.Timeout = 0 // ctx limits each request
	if _, err := client.Discover(ctx); err != nil {
		return fmt.Errorf("JMAP discovery failed: %w", err)
	}
	mailboxes, err := client.GetMailboxes(ctx)
	if err != nil {
		return fmt.Errorf("failed to retrieve mailboxes: %w", err)
	}
	if _, _, err := selectSendMailboxes(mailboxes, false); err != nil {
		return send.WithVerdict(err, send.Verdict{Disposition: send.Setup})
	}
	identities, err := client.GetIdentities(ctx)
	if err != nil {
		return fmt.Errorf("failed to retrieve identities: %w", err)
	}
	if len(identities) == 0 {
		return send.WithVerdict(errors.New("no JMAP sending identities found for this account; create one on the server"), send.Verdict{Disposition: send.Setup})
	}
	s.client, s.mailboxes, s.identities = client, mailboxes, identities
	return nil
}

// Send imports and submits the message. Errors carry a send.Verdict.
func (s *queueSender) Send(ctx context.Context, m send.Message) (send.Result, error) {
	var stored queuedEmail
	if err := json.Unmarshal(m.Raw, &stored); err != nil {
		return send.Result{}, send.WithVerdict(fmt.Errorf("stored message is damaged: %w", err), send.Verdict{Disposition: send.Permanent})
	}
	if err := s.connect(ctx); err != nil {
		return send.Result{}, send.WithVerdict(err, send.BeforeTransfer(err))
	}
	identity, err := selectIdentity(s.identities, m.From)
	if err != nil {
		return send.Result{}, send.WithVerdict(err, send.Verdict{Disposition: send.Permanent})
	}
	createIn, sentMailbox, err := selectSendMailboxes(s.mailboxes, stored.SaveToSent)
	if err != nil {
		return send.Result{}, err
	}
	if err := s.client.SendRawEmail(ctx, stored.MIME, createIn, identity.Id, m.From, toEmailAddresses(m.To), sentMailbox); err != nil {
		_ = s.Close() // the session or a mailbox may have changed
		return send.Result{}, err
	}
	return send.Result{ServerResponse: "EmailSubmission created", RemoteHost: s.config.Host}, nil
}

func (s *queueSender) Close() error {
	if s.client != nil {
		s.client.httpClient.CloseIdleConnections()
		s.client = nil
	}
	return nil
}

// temporaryErrorTypes are JMAP error types after which the same request can
// succeed later (RFC 8620 sections 3.6.1, 3.6.2 and 5.3).
var temporaryErrorTypes = map[string]bool{
	"serverFail": true, "serverPartialFail": true, "overQuota": true,
}

// jmapVerdict judges a refusal by its JMAP error type.
func jmapVerdict(errorType string) send.Verdict {
	if errorType == "rateLimit" || errorType == "serverUnavailable" {
		return send.Verdict{Disposition: send.Overloaded}
	}
	if temporaryErrorTypes[errorType] {
		return send.Verdict{Disposition: send.Temporary}
	}
	return send.Verdict{Disposition: send.Permanent}
}
