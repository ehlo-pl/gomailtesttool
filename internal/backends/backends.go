// Package backends loads the sending backends of the long-running commands
// ("serve" and "queue run") from environment variables and the config file.
package backends

import (
	"context"
	"errors"
	"log/slog"
	"os"

	"github.com/ehlo-pl/gomailtesttool/internal/common/bootstrap"
	"github.com/ehlo-pl/gomailtesttool/internal/protocols/ews"
	"github.com/ehlo-pl/gomailtesttool/internal/protocols/gmail"
	"github.com/ehlo-pl/gomailtesttool/internal/protocols/jmap"
	"github.com/ehlo-pl/gomailtesttool/internal/protocols/msgraph"
	"github.com/ehlo-pl/gomailtesttool/internal/protocols/smtp"
	"github.com/ehlo-pl/gomailtesttool/internal/queue"
	msgraphsdk "github.com/microsoftgraph/msgraph-sdk-go"
	"github.com/spf13/viper"
	gmailapi "google.golang.org/api/gmail/v1"
)

// Set holds the configured backends; the others are nil.
type Set struct {
	SMTP         *smtp.Config
	Graph        *msgraph.Config
	GraphClient  *msgraphsdk.GraphServiceClient // set together with Graph
	EWS          *ews.Config
	Gmail        *gmail.Config
	GmailService *gmailapi.Service // set together with Gmail
	JMAP         *jmap.Config
}

// Problem tells why a backend is not available.
type Problem struct {
	Backend string // "smtp", "msgraph", "ews", "gmail" or "jmap"
	Reason  string
	Err     error // nil if settings are missing or cannot be used here
	Unset   bool  // the backend is simply not configured
}

// Load reads the settings of every backend: environment variables (SMTP*,
// MSGRAPH*, EWS*, GMAIL*, JMAP*) with defaults from the section of the same
// name in the config file. Backends that cannot be used are reported to
// problem and left out; only an unreadable config file is an error.
//
// Interactive sign-ins are refused, because these commands run unattended.
func Load(ctx context.Context, configPath string, log *slog.Logger, problem func(Problem)) (*Set, error) {
	s := &Set{}
	for _, load := range []func(context.Context, string, *slog.Logger, func(Problem)) error{
		s.loadSMTP, s.loadGraph, s.loadEWS, s.loadGmail, s.loadJMAP,
	} {
		if err := load(ctx, configPath, log, problem); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func section(configPath, name string, bind func(*viper.Viper)) (*viper.Viper, error) {
	v := viper.New()
	bind(v)
	return v, bootstrap.LoadConfigFileSection(v, configPath, name)
}

func setProxy(url string) {
	if url != "" {
		_ = os.Setenv("HTTP_PROXY", url)
		_ = os.Setenv("HTTPS_PROXY", url)
	}
}

func (s *Set) loadSMTP(_ context.Context, configPath string, _ *slog.Logger, problem func(Problem)) error {
	v, err := section(configPath, "smtp", smtp.BindEnvs)
	if err != nil {
		return err
	}
	config := smtp.ConfigFromViper(v)
	config.Action = smtp.ActionSendMail
	if config.Host == "" {
		problem(Problem{Backend: "smtp", Reason: "SMTPHOST not set", Unset: true})
		return nil
	}
	s.SMTP = config
	return nil
}

func (s *Set) loadGraph(ctx context.Context, configPath string, log *slog.Logger, problem func(Problem)) error {
	v, err := section(configPath, "msgraph", msgraph.BindEnvs)
	if err != nil {
		return err
	}
	config := msgraph.ConfigFromViper(v)
	config.Action = msgraph.ActionSendMail
	config.Queue = queue.SendOptions{}
	switch {
	case config.TenantID == "" || config.ClientID == "":
		problem(Problem{Backend: "msgraph", Reason: "MSGRAPHTENANTID or MSGRAPHCLIENTID not set", Unset: true})
		return nil
	case config.Delegated && config.BearerToken == "":
		// Device-code and browser flows would block on a console prompt.
		problem(Problem{Backend: "msgraph", Reason: "MSGRAPHDELEGATED requires an interactive sign-in the server cannot perform; set MSGRAPHBEARERTOKEN or unset MSGRAPHDELEGATED"})
		return nil
	}
	setProxy(config.ProxyURL)
	client, err := msgraph.NewGraphServiceClient(ctx, config, log)
	if err != nil {
		problem(Problem{Backend: "msgraph", Reason: "MS Graph client init failed", Err: err})
		return nil
	}
	s.Graph, s.GraphClient = config, client
	return nil
}

func (s *Set) loadEWS(_ context.Context, configPath string, _ *slog.Logger, problem func(Problem)) error {
	v, err := section(configPath, "ews", ews.BindEnvs)
	if err != nil {
		return err
	}
	config := ews.ConfigFromViper(v)
	config.Queue = queue.SendOptions{}
	if config.Host == "" {
		problem(Problem{Backend: "ews", Reason: "EWSHOST not set", Unset: true})
		return nil
	}
	// As for testauth: host and credentials. Content is validated per message.
	config.Action = ews.ActionTestAuth
	if err := ews.ValidateConfig(config); err != nil {
		problem(Problem{Backend: "ews", Reason: "EWS configuration invalid", Err: err})
		return nil
	}
	config.Action = ews.ActionSendMail
	s.EWS = config
	return nil
}

func (s *Set) loadGmail(ctx context.Context, configPath string, log *slog.Logger, problem func(Problem)) error {
	v, err := section(configPath, "gmail", gmail.BindEnvs)
	if err != nil {
		return err
	}
	config := gmail.ConfigFromViper(v)
	config.Action = gmail.ActionSendMail
	config.Queue = queue.SendOptions{}
	switch {
	case config.CredentialsFile == "" && config.BearerToken == "" && !config.OAuth:
		problem(Problem{Backend: "gmail", Reason: "GMAILCREDENTIALS or GMAILBEARERTOKEN not set", Unset: true})
		return nil
	case config.OAuth:
		// The loopback flow opens a browser.
		problem(Problem{Backend: "gmail", Reason: "GMAILOAUTH requires an interactive sign-in the server cannot perform; use GMAILCREDENTIALS (service account) or GMAILBEARERTOKEN"})
		return nil
	}
	if err := gmail.ValidateConfig(config); err != nil {
		problem(Problem{Backend: "gmail", Reason: "Gmail configuration invalid", Err: err})
		return nil
	}
	setProxy(config.ProxyURL)
	// Service-account and bearer-token auth make no network call until the
	// first request.
	service, err := gmail.NewGmailService(ctx, config, log)
	if err != nil {
		problem(Problem{Backend: "gmail", Reason: "Gmail client init failed", Err: err})
		return nil
	}
	s.Gmail, s.GmailService = config, service
	return nil
}

func (s *Set) loadJMAP(_ context.Context, configPath string, _ *slog.Logger, problem func(Problem)) error {
	v, err := section(configPath, "jmap", jmap.BindEnvs)
	if err != nil {
		return err
	}
	config := jmap.ConfigFromViper(v)
	config.Queue = queue.SendOptions{}
	if config.Host == "" {
		problem(Problem{Backend: "jmap", Reason: "JMAPHOST not set", Unset: true})
		return nil
	}
	config.Action = jmap.ActionTestAuth
	err = jmap.ValidateConfig(config)
	if err == nil && config.Username == "" {
		err = errors.New("JMAPUSERNAME is required")
	}
	if err != nil {
		problem(Problem{Backend: "jmap", Reason: "JMAP configuration invalid", Err: err})
		return nil
	}
	config.Action = jmap.ActionSendMail
	s.JMAP = config
	return nil
}
