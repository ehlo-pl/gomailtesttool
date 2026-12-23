package smtp

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/textproto"
	"strconv"
	"strings"
	"time"

	"github.com/ehlo-pl/gomailtesttool/internal/common/ratelimit"
	"github.com/ehlo-pl/gomailtesttool/internal/common/send"
)

const (
	// sessionSetupTimeout limits connecting, TLS and authentication.
	sessionSetupTimeout = time.Minute
	// maxSessionMessages is the number of messages sent over one connection.
	// Many servers limit it; reconnecting early avoids running into the limit.
	maxSessionMessages = 100
)

// sessionSender implements send.Sender and keeps its connection open between
// messages. Use one per goroutine.
type sessionSender struct {
	config  *Config
	limiter *ratelimit.Limiter
	log     *slog.Logger

	client *SMTPClient
	sent   int // messages offered over client
}

// NewSessionSenders checks config and returns a function that creates senders
// which reuse their connection. All of them share the configured rate limit.
// config.Host is required; with UseMX it is the domain.
func NewSessionSenders(config *Config, log *slog.Logger) (func() (send.Sender, error), error) {
	if config != nil && config.Host == "" {
		return nil, errors.New("smtp: host is required")
	}
	checked, err := OpenSender(config, log)
	if err != nil {
		return nil, err
	}
	raw := checked.(*rawSender)
	limiter := ratelimit.New(raw.config.RateLimit)
	return func() (send.Sender, error) {
		return &sessionSender{config: raw.config, limiter: limiter, log: raw.log}, nil
	}, nil
}

// connect makes sure there is a session ready for MAIL FROM.
func (s *sessionSender) connect(ctx context.Context) error {
	if s.client != nil && s.sent < maxSessionMessages {
		stop := s.client.abortOnDone(ctx)
		err := s.client.smtpClient.Reset()
		stop()
		if err == nil {
			return nil
		}
		s.log.Debug("smtp session is gone, reconnecting", "error", err)
	}
	_ = s.Close()

	setupCtx, cancel := context.WithTimeout(ctx, sessionSetupTimeout)
	defer cancel()
	client, err := dial(setupCtx, s.config, s.config.Host, s.limiter, s.log)
	if err != nil {
		return err
	}
	s.client, s.sent = client, 0
	return nil
}

// Send submits m.Raw over the open session, or opens one.
func (s *sessionSender) Send(ctx context.Context, m send.Message) (send.Result, error) {
	if m.From == "" || len(m.To) == 0 {
		return send.Result{}, errEnvelope
	}
	if err := s.connect(ctx); err != nil {
		return send.Result{}, err
	}
	s.client.ctx = ctx // the rate limiter waits on it
	stop := s.client.abortOnDone(ctx)
	defer stop()

	res := sessionResult(s.client)
	s.sent++
	resp, err := s.client.SendMail(m.From, m.To, m.Raw)
	if err != nil {
		err = contextError(ctx, err)
		// After a refusal the session is still usable. 421 announces that the
		// server closes it, and any other error leaves it in an unknown state.
		var reply *textproto.Error
		if !errors.As(err, &reply) || reply.Code == 421 {
			_ = s.Close()
		}
		return res, err
	}
	res.ServerResponse = resp
	return res, nil
}

// Close ends the session. A later Send opens a new one.
func (s *sessionSender) Close() error {
	if s.client == nil {
		return nil
	}
	err := s.client.Close()
	s.client = nil
	return err
}

// ClassifySendError tells what a failed Send means for the message.
func ClassifySendError(err error) send.Disposition {
	var (
		setup *SetupError
		reply *textproto.Error
	)
	switch {
	case errors.As(err, &setup):
		return send.Setup
	case errors.Is(err, errEnvelope):
		return send.Permanent
	case errors.As(err, &reply) && reply.Code >= 500 && reply.Code < 600:
		return send.Permanent
	}
	return send.Temporary
}

// Route names the server that config sends through: "host:port", with the
// address of an --address override appended, or "mx:domain:port". Queued
// messages are delivered only by a worker with the same route.
func Route(config *Config) string {
	port := config.Port
	if config.SMTPS && !config.PortExplicit && port == 587 {
		port = 465
	}
	route := net.JoinHostPort(strings.ToLower(config.Host), strconv.Itoa(port))
	if config.UseMX {
		return "mx:" + route
	}
	if config.ConnectAddress != "" {
		route += "@" + strings.ToLower(config.ConnectAddress)
	}
	return route
}
