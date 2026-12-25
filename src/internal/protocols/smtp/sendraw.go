package smtp

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"

	"github.com/ehlo-pl/gomailtesttool/internal/common/ratelimit"
	"github.com/ehlo-pl/gomailtesttool/internal/common/security"
	"github.com/ehlo-pl/gomailtesttool/internal/common/send"
	tlsutil "github.com/ehlo-pl/gomailtesttool/internal/common/tls"
	"github.com/ehlo-pl/gomailtesttool/internal/smtp/protocol"
)

// ehloName is the name announced in EHLO (same as the sendmail action).
const ehloName = "smtptool.local"

var errEnvelope = errors.New("smtp: envelope sender and at least one recipient are required")

// rawSender implements send.Sender over SMTP. Every Send opens a fresh
// connection, which is what a mail-flow probe wants to exercise.
type rawSender struct {
	config *Config
	log    *slog.Logger
}

// OpenSender returns a quiet SMTP sender for config. Unlike SendMail it prints
// nothing and writes no CSV rows. The connection is opened per Send.
// With UseMX the MX lookup domain is taken from the first recipient's domain
// when Host is empty.
func OpenSender(config *Config, log *slog.Logger) (send.Sender, error) {
	if config == nil {
		return nil, errors.New("smtp: nil config")
	}
	if config.Host == "" && !config.UseMX {
		return nil, errors.New("smtp: host is required (or use-mx)")
	}
	if config.SMTPS && config.StartTLS {
		return nil, errors.New("smtp: smtps and starttls are mutually exclusive")
	}
	if config.StartTLS && config.NoStartTLS {
		return nil, errors.New("smtp: starttls and no-starttls are mutually exclusive")
	}
	cfg := *config
	cfg.VerboseMode = false // the SMTP client prints the dialogue to stdout in verbose mode
	if cfg.SMTPS && !cfg.PortExplicit && cfg.Port == 587 {
		cfg.Port = 465
	}
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &rawSender{config: &cfg, log: log}, nil
}

// wantsStartTLS is the upgrade rule shared by testauth, sendmail and the raw
// sender: upgrade when forced, or opportunistically on the usual
// submission/relay ports.
func wantsStartTLS(c *Config) bool {
	if c.SMTPS || c.NoStartTLS {
		return false
	}
	if c.StartTLS {
		return true
	}
	switch c.Port {
	case 25, 587, 2525, 2526, 1025:
		return true
	}
	return false
}

// needsStartTLS extends wantsStartTLS for sessions that authenticate: on any
// port, upgrade when AUTH is missing from the plaintext EHLO but STARTTLS is
// offered, since many servers advertise AUTH only on an encrypted connection.
func needsStartTLS(c *Config, caps protocol.Capabilities, authenticating bool) bool {
	if wantsStartTLS(c) {
		return true
	}
	return authenticating && !c.SMTPS && !c.NoStartTLS &&
		caps.SupportsSTARTTLS() && len(caps.GetAuthMechanisms()) == 0
}

// hasCredentials reports whether sendmail and the raw sender will authenticate.
func hasCredentials(c *Config) bool {
	return c.Username != "" && (c.Password != "" || c.AccessToken != "")
}

// insecureAuthNote is the troubleshooting explanation for --no-starttls.
const insecureAuthNote = "--no-starttls authenticates without TLS; this is for troubleshooting only"

// refusePlaintextCredentials blocks a password or token on a connection that
// never reached TLS. --no-starttls is the explicit opt-in: warn is then true
// and err is nil, and the caller still authenticates.
func refusePlaintextCredentials(c *Config, tlsUp bool) (warn bool, err error) {
	if !hasCredentials(c) || tlsUp {
		return false, nil
	}
	if c.NoStartTLS {
		return true, nil
	}
	return false, errors.New("refusing to authenticate without TLS; pass --no-starttls to allow plaintext authentication for troubleshooting")
}

// SetupError is a failure before the message was offered to the server:
// connection, TLS or authentication. It says nothing about the message.
type SetupError struct{ Err error }

func (e *SetupError) Error() string { return e.Err.Error() }
func (e *SetupError) Unwrap() error { return e.Err }

// dial opens a session that is ready for MAIL FROM: it connects, upgrades to
// TLS when available and authenticates when credentials are configured. host is
// the server, or the domain with UseMX. A nil limiter means one of its own.
// Every error is a *SetupError.
func dial(ctx context.Context, cfg *Config, host string, limiter *ratelimit.Limiter, log *slog.Logger) (*SMTPClient, error) {
	client := NewSMTPClient(host, cfg.Port, cfg)
	if limiter != nil {
		client.limiter = limiter
	}
	if err := client.Connect(ctx); err != nil {
		return nil, &SetupError{fmt.Errorf("smtp connect %s:%d: %w", host, cfg.Port, err)}
	}
	stop := client.abortOnDone(ctx)
	defer stop()
	if err := prepareSession(client, cfg, log); err != nil {
		_ = client.Close()
		return nil, &SetupError{contextError(ctx, err)}
	}
	return client, nil
}

// contextError names the reason when err only says that abortOnDone closed
// the connection.
func contextError(ctx context.Context, err error) error {
	if cause := ctx.Err(); cause != nil && !errors.Is(err, cause) {
		return fmt.Errorf("%w: %w", cause, err)
	}
	return err
}

func prepareSession(client *SMTPClient, cfg *Config, log *slog.Logger) error {
	helo := cfg.EHLOName
	if helo == "" {
		helo = ehloName
	}
	caps, err := client.EHLO(helo)
	if err != nil {
		return err
	}

	if needsStartTLS(cfg, caps, hasCredentials(cfg)) {
		switch {
		case caps.SupportsSTARTTLS():
			v := tlsutil.ParseTLSVersion(cfg.TLSVersion)
			if _, err := client.StartTLS(&tls.Config{
				ServerName:         client.GetHost(),
				InsecureSkipVerify: cfg.SkipVerify, //nolint:gosec // explicit operator opt-in (skipverify)
				MinVersion:         v,
				MaxVersion:         v,
			}); err != nil {
				return fmt.Errorf("STARTTLS failed: %w", err)
			}
			if caps, err = client.EHLO(helo); err != nil {
				return fmt.Errorf("EHLO on encrypted connection failed: %w", err)
			}
		case cfg.StartTLS:
			return errors.New("STARTTLS required but not offered by the server")
		}
	}

	if warn, err := refusePlaintextCredentials(cfg, client.GetTLSState() != nil); err != nil {
		return err
	} else if warn {
		log.Warn(insecureAuthNote)
	}

	if hasCredentials(cfg) {
		method := selectAuthMechanism([]string{cfg.AuthMethod}, caps.GetAuthMechanisms(), cfg.AccessToken != "")
		if method == "" {
			return errors.New("no compatible authentication mechanism found")
		}
		if err := client.Auth(cfg.Username, cfg.Password, cfg.AccessToken, []string{method}); err != nil {
			return fmt.Errorf("smtp authentication (%s) failed for %s: %w", method, security.MaskUsername(cfg.Username), err)
		}
	}
	return nil
}

// sessionResult describes the session for a send.Result.
func sessionResult(client *SMTPClient) send.Result {
	res := send.Result{RemoteHost: client.GetHost()}
	if st := client.GetTLSState(); st != nil {
		res.TLSVersion = tlsutil.TLSVersionString(st.Version)
	}
	return res
}

// Send opens a session, submits m.Raw and closes the session.
func (s *rawSender) Send(ctx context.Context, m send.Message) (send.Result, error) {
	if m.From == "" || len(m.To) == 0 {
		return send.Result{}, errEnvelope
	}
	cfg := *s.config
	host := cfg.Host
	if host == "" && cfg.UseMX {
		_, domain, ok := cutAddress(m.To[0])
		if !ok {
			return send.Result{}, fmt.Errorf("smtp: cannot derive MX domain from recipient %q", m.To[0])
		}
		host = domain
	}

	client, err := dial(ctx, &cfg, host, nil, s.log)
	if err != nil {
		return send.Result{}, err
	}
	defer func() { _ = client.Close() }()
	stop := client.abortOnDone(ctx)
	defer stop()

	res := sessionResult(client)
	resp, err := client.SendMail(m.From, m.To, m.Raw)
	if err != nil {
		return res, contextError(ctx, err)
	}
	res.ServerResponse = resp
	s.log.Debug("smtp message accepted", "host", res.RemoteHost, "port", cfg.Port, "tls", res.TLSVersion, "response", resp)
	return res, nil
}

func (s *rawSender) Close() error { return nil }

// cutAddress splits local@domain.
func cutAddress(addr string) (local, domain string, ok bool) {
	for i := len(addr) - 1; i >= 0; i-- {
		if addr[i] == '@' {
			return addr[:i], addr[i+1:], i > 0 && i < len(addr)-1
		}
	}
	return "", "", false
}
