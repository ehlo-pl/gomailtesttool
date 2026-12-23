package ews

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ehlo-pl/gomailtesttool/internal/common/logger"
	"github.com/ehlo-pl/gomailtesttool/internal/common/send"
	"github.com/ehlo-pl/gomailtesttool/internal/queue"
)

// Route names the server and the user that config sends as, and the mailbox if
// that is another one. Queued messages are delivered only by a worker with the
// same route.
func Route(config *Config) string {
	route := "ews:" + config.Username + "@" + net.JoinHostPort(config.Host, strconv.Itoa(config.Port))
	if mailbox := config.impersonated(); mailbox != "" {
		route += "/" + mailbox
	}
	return strings.ToLower(route)
}

// BuildQueued renders the message of config as an EWS CreateItem request.
// Attachments are read now. No credentials are part of the result.
func BuildQueued(config *Config, slogLogger *slog.Logger) (*queue.Message, error) {
	body, err := composeCreateItem(config, slogLogger)
	if err != nil {
		return nil, err
	}
	from := config.Username
	if mailbox := config.impersonated(); mailbox != "" {
		from = mailbox
	}
	return &queue.Message{
		Backend: queue.BackendEWS,
		Route:   Route(config),
		From:    from,
		To:      append(append([]string{}, config.To...), config.Cc...),
		Subject: config.Subject,
		Raw:     []byte(body),
	}, nil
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
	writeSendMailRow(config, csvLogger, slogLogger, status, 0, errText)
	return err
}

// queueSender submits the requests made by BuildQueued.
type queueSender struct {
	client *EWSClient
	host   string
}

// NewQueueSender returns a sender for queued messages of the configured user.
// Unlike OpenSender it does not check the login first.
func NewQueueSender(config *Config) (send.Sender, error) {
	cfg := *config
	if err := PrepareConfig(&cfg); err != nil {
		return nil, err
	}
	cfg.VerboseMode = false // it prints to stdout
	cfg.Timeout = 0         // ctx limits each request
	client, err := NewEWSClient(&cfg)
	if err != nil {
		return nil, err
	}
	return &queueSender{client: client, host: cfg.Host}, nil
}

// Send posts m.Raw. Errors carry a send.Verdict.
func (s *queueSender) Send(ctx context.Context, m send.Message) (send.Result, error) {
	reply, err := s.client.SendSOAP(ctx, string(m.Raw))
	if err != nil {
		return send.Result{}, judgeRequestError(err)
	}
	if err := checkResponse("CreateItem", reply); err != nil {
		return send.Result{}, send.WithVerdict(err, replyVerdict(err, reply, send.Verdict{Disposition: send.Permanent}))
	}
	return send.Result{ServerResponse: "CreateItem Success", RemoteHost: s.host}, nil
}

func (s *queueSender) Close() error {
	s.client.httpClient.CloseIdleConnections()
	return nil
}

// judgeRequestError attaches a send.Verdict to a failed request. Exchange
// reports SOAP faults, throttling among them, with HTTP 500; their text is
// added to the error.
func judgeRequestError(err error) error {
	var status *send.StatusError
	if errors.As(err, &status) {
		if fault := checkResponse("CreateItem", status.Body); isResponseError(fault) {
			return send.WithVerdict(fmt.Errorf("%w: %w", err, fault), replyVerdict(fault, status.Body, send.VerdictOf(err)))
		}
	}
	return send.WithVerdict(err, send.VerdictOf(err))
}

func isResponseError(err error) bool {
	var reply *ResponseError
	return errors.As(err, &reply)
}

// impersonationCodes are the EWS response codes for a refused impersonation.
var impersonationCodes = []string{"ErrorImpersonateUserDenied", "ErrorImpersonationDenied", "ErrorImpersonationFailed"}

func impersonationRefused(body []byte) bool {
	for _, code := range impersonationCodes {
		if bytes.Contains(body, []byte(code)) {
			return true
		}
	}
	return false
}

var backOffPattern = regexp.MustCompile(`Name="BackOffMilliseconds"[^>]*>\s*(\d+)\s*<`)

// temporaryCodes are EWS response codes after which the same request can
// succeed later.
var temporaryCodes = []string{
	"ErrorTimeoutExpired", "ErrorInternalServerTransientError", "ErrorInternalServerError", "ErrorMailboxStoreUnavailable",
	"ErrorMailboxMoveInProgress", "ErrorConnectionFailed", "ErrorADUnavailable", "ErrorADOperation",
	"ErrorInsufficientResources", "ErrorQuotaExceeded", "ErrorSubmissionQuotaExceeded",
}

// replyVerdict judges an EWS error by its response code, which may be in the
// detail of a fault. Without a known code it returns fallback.
func replyVerdict(err error, body []byte, fallback send.Verdict) send.Verdict {
	has := func(code string) bool {
		return strings.Contains(err.Error(), code) || bytes.Contains(body, []byte(code))
	}
	if has("ErrorServerBusy") || has("ErrorExceededConnectionCount") {
		v := send.Verdict{Disposition: send.Overloaded}
		if match := backOffPattern.FindSubmatch(body); match != nil {
			ms, _ := strconv.Atoi(string(match[1]))
			v.RetryAfter = time.Duration(ms) * time.Millisecond
		}
		return v
	}
	if impersonationRefused(body) {
		return send.Verdict{Disposition: send.Refused}
	}
	for _, code := range temporaryCodes {
		if has(code) {
			return send.Verdict{Disposition: send.Temporary}
		}
	}
	if has("ErrorSchemaValidation") || has("ErrorInvalidRequest") {
		return send.Verdict{Disposition: send.Permanent}
	}
	return fallback
}
