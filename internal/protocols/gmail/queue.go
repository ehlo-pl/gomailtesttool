package gmail

import (
	"context"
	"encoding/base64"
	"errors"
	"strings"

	"github.com/ehlo-pl/gomailtesttool/internal/common/logger"
	"github.com/ehlo-pl/gomailtesttool/internal/common/send"
	tmpl "github.com/ehlo-pl/gomailtesttool/internal/common/template"
	"github.com/ehlo-pl/gomailtesttool/internal/queue"
	"golang.org/x/oauth2"
	gmailapi "google.golang.org/api/gmail/v1"
	"google.golang.org/api/googleapi"
)

var errQueueMailbox = errors.New("the queue needs the Gmail mailbox (--mailbox or GMAILMAILBOX)")

// Route names the mailbox that config sends as. Queued messages are delivered
// only by a worker with the same route.
func Route(config *Config) string { return "gmail:" + strings.ToLower(config.Mailbox) }

// BuildQueued renders the complete message of config. Attachments are read
// now. No credentials are part of the result.
func BuildQueued(config *Config) (*queue.Message, error) {
	if config.Mailbox == "" {
		return nil, errQueueMailbox
	}
	raw, err := composeMessage(config)
	if err != nil {
		return nil, err
	}
	m := &queue.Message{Backend: queue.BackendGmail, Route: Route(config), From: config.Mailbox, Subject: config.Subject, Raw: raw}
	for _, list := range [][]string{config.To, config.Cc, config.Bcc} {
		m.To = append(m.To, list...)
	}
	if parsed, err := tmpl.ParseEML(string(raw)); err == nil {
		m.MessageID = parsed.MessageID
	}
	return m, nil
}

// enqueueMail stores the message in the queue instead of sending it.
func enqueueMail(ctx context.Context, config *Config, csv logger.Logger) (retErr error) {
	rlog := newResultLog(csv, ActionSendMail)
	defer func() { rlog.Fail(retErr, config.Mailbox) }()
	m, err := BuildQueued(config)
	if err != nil {
		return err
	}
	if err := queue.Submit(ctx, config.Queue, m); err != nil {
		return err
	}
	rlog.Write(ActionSendMail, queue.StatusQueued, config.Mailbox, strings.Join(config.To, "; "), config.Subject)
	return nil
}

// queueSender submits the messages made by BuildQueued.
type queueSender struct{ svc *gmailapi.Service }

// NewQueueSender returns a sender for queued messages of config.Mailbox. It is
// safe for concurrent use.
func NewQueueSender(svc *gmailapi.Service, config *Config) (send.Sender, error) {
	if svc == nil {
		return nil, errors.New("gmail: service is required")
	}
	if config.Mailbox == "" {
		return nil, errQueueMailbox
	}
	return &queueSender{svc: svc}, nil
}

// Send submits m.Raw. Errors carry a send.Verdict.
func (s *queueSender) Send(ctx context.Context, m send.Message) (send.Result, error) {
	message := &gmailapi.Message{Raw: base64.URLEncoding.EncodeToString(m.Raw)}
	sent, err := s.svc.Users.Messages.Send("me", message).Context(ctx).Do()
	if err != nil {
		return send.Result{}, send.WithVerdict(enrichGmailAPIError(err, "queued sendmail"), gmailVerdict(err))
	}
	return send.Result{ServerResponse: "Gmail ID " + sent.Id, RemoteHost: "gmail.googleapis.com"}, nil
}

func (s *queueSender) Close() error { return nil }

// gmailVerdict decides what a failed send means for the message.
func gmailVerdict(err error) send.Verdict {
	var (
		api   *googleapi.Error
		token *oauth2.RetrieveError
	)
	switch {
	case errors.As(err, &token):
		if token.Response != nil {
			return send.HTTPVerdict(token.Response.StatusCode, token.Response.Header).ForLogin()
		}
		return send.Verdict{Disposition: send.Setup}
	case errors.As(err, &api):
		v := send.HTTPVerdict(api.Code, api.Header)
		for _, e := range api.Errors {
			if api.Code == 403 && strings.HasSuffix(strings.ToLower(e.Reason), "ratelimitexceeded") {
				v.Disposition = send.Overloaded // Gmail's other form of 429
			}
		}
		return v
	}
	return send.VerdictOf(err)
}
