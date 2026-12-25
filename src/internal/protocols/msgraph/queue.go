package msgraph

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"
	"github.com/ehlo-pl/gomailtesttool/internal/common/logger"
	"github.com/ehlo-pl/gomailtesttool/internal/common/send"
	tmpl "github.com/ehlo-pl/gomailtesttool/internal/common/template"
	"github.com/ehlo-pl/gomailtesttool/internal/queue"
	abstractions "github.com/microsoft/kiota-abstractions-go"
	nethttplibrary "github.com/microsoft/kiota-http-go"
	kiotajson "github.com/microsoft/kiota-serialization-json-go"
	msgraphsdk "github.com/microsoftgraph/msgraph-sdk-go"
	"github.com/microsoftgraph/msgraph-sdk-go/models/odataerrors"
)

// Route names the mailbox that config sends as. Queued messages are delivered
// only by a worker with the same route.
func Route(config *Config) string { return "msgraph:" + strings.ToLower(config.Mailbox) }

// BuildQueued renders the message of config as the body of a sendMail request:
// JSON, or base64 MIME with --mimebase64. Attachments are read now. No
// credentials are part of the result.
func BuildQueued(config *Config) (*queue.Message, error) {
	m := &queue.Message{Backend: queue.BackendGraph, Route: Route(config), From: config.Mailbox}
	if config.MIMEBase64 != "" {
		data, err := os.ReadFile(config.MIMEBase64)
		if err != nil {
			return nil, fmt.Errorf("failed to read MIME message file: %w", err)
		}
		m.Raw = []byte(base64.StdEncoding.EncodeToString(data))
		m.Subject = "MIME message"
		// For display only; Graph itself reads the recipients from the message.
		if parsed, err := tmpl.ParseEML(string(data)); err == nil {
			m.To = joinRecipients(parsed.To, parsed.Cc, parsed.Bcc)
			m.Subject, m.MessageID = parsed.Subject, parsed.MessageID
		}
		return m, nil
	}

	message, err := buildMessage(config.To, config.Cc, config.Bcc, config.Subject, config.Body, config.BodyHTML, config.AttachmentFiles, config)
	if err != nil {
		return nil, fmt.Errorf("invalid Message-ID: %w", err)
	}
	writer := kiotajson.NewJsonSerializationWriter()
	defer func() { _ = writer.Close() }()
	if err := writer.WriteObjectValue("", newSendMailBody(message, config.SaveToSent)); err != nil {
		return nil, fmt.Errorf("failed to build the Graph request: %w", err)
	}
	if m.Raw, err = writer.GetSerializedContent(); err != nil {
		return nil, fmt.Errorf("failed to build the Graph request: %w", err)
	}
	m.To = joinRecipients(config.To, config.Cc, config.Bcc)
	m.Subject = config.Subject
	return m, nil
}

func joinRecipients(lists ...[]string) []string {
	var all []string
	for _, l := range lists {
		all = append(all, l...)
	}
	return all
}

// enqueueMail stores the message in the queue instead of sending it.
func enqueueMail(ctx context.Context, config *Config, csvLogger logger.Logger) (retErr error) {
	rlog := newResultLog(csvLogger, ActionSendMail)
	defer func() { rlog.Fail(retErr, config.Mailbox) }()
	m, err := BuildQueued(config)
	if err != nil {
		return err
	}
	if err := queue.Submit(ctx, config.Queue, m); err != nil {
		return err
	}
	bodyType := "Text"
	switch {
	case config.MIMEBase64 != "":
		bodyType = "MIME"
	case config.BodyHTML != "":
		bodyType = "HTML"
	}
	rlog.Write(ActionSendMail, queue.StatusQueued, config.Mailbox, strings.Join(config.To, "; "), strings.Join(config.Cc, "; "),
		strings.Join(config.Bcc, "; "), m.Subject, bodyType, fmt.Sprint(len(config.AttachmentFiles)+len(config.InlineAttachmentFiles)))
	return nil
}

// queueSender submits the request bodies made by BuildQueued.
type queueSender struct {
	// Not the GraphServiceClient: held by a type that is used through an
	// interface, it makes the linker keep every method of the Graph SDK, about
	// 80 MB.
	adapter abstractions.RequestAdapter
	mailbox string
}

// NewQueueSender returns a sender for queued messages of config.Mailbox. It is
// safe for concurrent use.
func NewQueueSender(client *msgraphsdk.GraphServiceClient, config *Config) (send.Sender, error) {
	if client == nil || config.Mailbox == "" {
		return nil, errors.New("msgraph: client and mailbox are required")
	}
	return &queueSender{adapter: client.GetAdapter(), mailbox: config.Mailbox}, nil
}

// Send posts m.Raw. Errors carry a send.Verdict.
func (s *queueSender) Send(ctx context.Context, m send.Message) (send.Result, error) {
	adapter := s.adapter
	request, err := newStoredRequest(adapter, s.mailbox, m.Raw)
	if err != nil {
		return send.Result{}, err
	}
	request.AddRequestOptions([]abstractions.RequestOption{leaveThrottlingToQueue})
	if err := adapter.SendNoContent(ctx, request, sendMailErrors); err != nil {
		return send.Result{}, send.WithVerdict(enrichGraphAPIError(err, nil, "queued sendMail"), graphVerdict(err))
	}
	return send.Result{ServerResponse: "202 Accepted", RemoteHost: "graph.microsoft.com"}, nil
}

func (s *queueSender) Close() error { return nil }

// newStoredRequest returns the sendMail request for a body made by BuildQueued.
func newStoredRequest(adapter abstractions.RequestAdapter, mailbox string, body []byte) (*abstractions.RequestInformation, error) {
	request, err := newSendMailRequest(adapter, mailbox)
	if err != nil {
		return nil, err
	}
	contentType := "text/plain" // base64 MIME
	if bytes.HasPrefix(body, []byte("{")) {
		contentType = "application/json"
	}
	request.Headers.Add("Content-Type", contentType)
	request.Content = body
	return request, nil
}

// leaveThrottlingToQueue stops the SDK from waiting up to 3 minutes when Graph
// is throttling (429) or not available (503): the queue does that better.
var leaveThrottlingToQueue = &nethttplibrary.RetryHandlerOptions{
	ShouldRetry: func(_ time.Duration, _ int, _ *http.Request, response *http.Response) bool {
		return response.StatusCode == http.StatusGatewayTimeout
	},
}

// graphVerdict decides what a failed sendMail request means for the message.
func graphVerdict(err error) send.Verdict {
	var (
		api   *abstractions.ApiError
		odata *odataerrors.ODataError
		login *azidentity.AuthenticationFailedError
	)
	switch {
	case errors.As(err, &login):
		if login.RawResponse != nil {
			return send.HTTPVerdict(login.RawResponse.StatusCode, login.RawResponse.Header).ForLogin()
		}
		if v := send.VerdictOf(err); v.Disposition == send.Unreachable {
			return v
		}
		return send.Verdict{Disposition: send.Setup}
	case errors.As(err, &odata):
		if info := odata.GetErrorEscaped(); info != nil && info.GetCode() != nil && *info.GetCode() == "ErrorSendAsDenied" {
			return send.Verdict{Disposition: send.Permanent} // the From of this message, not the login
		}
		v := send.HTTPVerdict(odata.ResponseStatusCode, nil)
		v.RetryAfter = graphRetryAfter(odata)
		return v
	case errors.As(err, &api):
		v := send.HTTPVerdict(api.ResponseStatusCode, nil)
		if api.ResponseHeaders != nil {
			if values := api.ResponseHeaders.Get("Retry-After"); len(values) > 0 {
				v.RetryAfter = send.ParseRetryAfter(values[0])
			}
		}
		return v
	}
	return send.VerdictOf(err)
}
