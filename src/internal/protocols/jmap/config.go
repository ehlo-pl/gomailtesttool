package jmap

import (
	"fmt"
	"strings"

	mimebuilder "github.com/ehlo-pl/gomailtesttool/internal/common/mime"
	"github.com/ehlo-pl/gomailtesttool/internal/common/network"
	"github.com/ehlo-pl/gomailtesttool/internal/common/oneline"
	"github.com/ehlo-pl/gomailtesttool/internal/common/quiet"
	tmpl "github.com/ehlo-pl/gomailtesttool/internal/common/template"
	"github.com/ehlo-pl/gomailtesttool/internal/common/validation"
	"github.com/ehlo-pl/gomailtesttool/internal/common/wikicontent"
	"github.com/ehlo-pl/gomailtesttool/internal/queue"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

// Config holds all jmaptool configuration.
type Config struct {
	Queue    queue.SendOptions // sendmail: when to store the message in the persistent queue
	Prepared *queue.Message    // Runtime state: send this message, already built from the other fields

	// Core configuration
	Action string

	// JMAP server configuration
	Host           string
	Port           int
	ConnectAddress string // Override address for TCP connection (IP or hostname)
	IPv4Only       bool   // Force resolving --host/--address to an IPv4 (A record) address
	IPv6Only       bool   // Force resolving --host/--address to an IPv6 (AAAA record) address

	// Authentication
	Username    string
	Password    string
	AccessToken string // OAuth2 bearer token
	AuthMethod  string // auto, basic, bearer

	// TLS configuration
	SkipVerify bool
	AllowHTTP  bool // troubleshooting: allow an http:// base URL

	// Email composition (sendmail)
	To                    []string
	Cc                    []string
	Bcc                   []string
	Subject               string
	Body                  string
	BodySource            string   // Body used when none is given: "wikipedia" (random article), "rfc", "poetry" or "static"
	BodyCategories        []string // Wikipedia categories for the "wikipedia" body source; empty means the defaults
	BodyHTML              string
	Headers               []string // "Name: Value" headers added by the "static" body source (no flag)
	From                  string   // Sender override; filled from an .eml --template's From header (no flag)
	Template              string   // Path to a message template: .eml (fields mapped to Email/set) or HTML body file
	TemplateVars          []string // Template variables in "key=value" form, referenced as {{.key}}
	AttachmentFiles       []string // File paths to attach
	InlineAttachmentFiles []string // File paths to embed inline via cid:<filename>
	SaveToSent            bool     // Place created email in the Sent mailbox (JMAP mailboxIds)

	// Search / export (exportmessages)
	MessageID       string
	MessageIDSuffix string
	ExportDir       string
	Delete          bool // Delete messages after successfully exporting them

	// Pagination (listmail, exportmessages)
	Count int

	// Runtime configuration
	VerboseMode bool
	Quiet       bool // Suppress all terminal output; data actions print only data
	Oneline     bool // Print one summary line instead of the normal output
	LogLevel    string
	LogFormat   string
}

// Action constants
const (
	ActionTestConnect    = "testconnect"
	ActionTestAuth       = "testauth"
	ActionListFolders    = "listfolders"
	ActionListMail       = "listmail"
	ActionSendMail       = "sendmail"
	ActionExportMessages = "exportmessages"
	ActionDeleteMessages = "deletemessages"
)

// NewConfig creates a new Config with default values.
func NewConfig() *Config {
	return &Config{
		Port:       443,
		AuthMethod: "auto",
		LogLevel:   "info",
		LogFormat:  "csv",
		Count:      3,
		Subject:    "Automated Tool Notification",
		Body:       "It's a test message, please ignore",
	}
}

// RegisterPersistentFlags registers flags shared by all jmap subcommands
// on the given parent command (the "jmap" cobra.Command).
func RegisterPersistentFlags(cmd *cobra.Command) {
	f := cmd.PersistentFlags()

	// JMAP server
	f.String("host", "", "JMAP server hostname (required) — the service to connect to; also used for TLS SNI/certificate checks and authentication (env: JMAPHOST)")
	f.Int("port", 443, "JMAP server port (env: JMAPPORT)")
	f.String("address", "", "Optional: connect to this IP/hostname instead of --host (e.g. to test a specific server behind a load balancer); --host is still used for SNI, certificate checks, and authentication (env: JMAPADDRESS)")
	f.Bool("ipv4", false, "Force IPv4: resolve --host/--address to an A record and connect over IPv4 (env: JMAPIPV4)")
	f.Bool("ipv6", false, "Force IPv6: resolve --host/--address to an AAAA record and connect over IPv6 (env: JMAPIPV6)")

	// Authentication
	f.String("username", "", "Username for authentication (env: JMAPUSERNAME)")
	f.String("password", "", "Password for authentication (env: JMAPPASSWORD)")
	f.String("accesstoken", "", "Access token for Bearer authentication (env: JMAPACCESSTOKEN)")
	f.String("authmethod", "auto", "Authentication method: auto, basic, bearer (env: JMAPAUTHMETHOD)")

	// TLS
	f.Bool("skipverify", false, "Skip TLS certificate verification (insecure) (env: JMAPSKIPVERIFY)")
	f.Bool("allow-http", false, "Troubleshooting: allow an http:// --host and send credentials in cleartext (env: JMAPALLOWHTTP)")

	// Output
	f.Bool("verbose", false, "Enable verbose output (env: JMAPVERBOSE)")
	f.BoolP("quiet", "q", false, "Suppress all output; only the exit code reports the result (data actions print only essential data). Cannot be combined with --verbose (env: JMAPQUIET)")
	f.Bool("oneline", false, "Print only one line that summarises the action. Cannot be combined with --quiet or --verbose (env: JMAPONELINE)")
	f.String("loglevel", "info", "Log level: debug, info, warn, error (env: JMAPLOGLEVEL)")
	f.String("logformat", "csv", "Log file format: csv, json (env: JMAPLOGFORMAT)")
}

// BindEnvs registers Viper environment variable bindings for all jmap config keys.
// Must be called after RegisterPersistentFlags.
func BindEnvs(v *viper.Viper) {
	bindings := map[string]string{
		"quiet":              "JMAPQUIET",
		"oneline":            "JMAPONELINE",
		"host":               "JMAPHOST",
		"port":               "JMAPPORT",
		"address":            "JMAPADDRESS",
		"ipv4":               "JMAPIPV4",
		"ipv6":               "JMAPIPV6",
		"username":           "JMAPUSERNAME",
		"password":           "JMAPPASSWORD",
		"accesstoken":        "JMAPACCESSTOKEN",
		"authmethod":         "JMAPAUTHMETHOD",
		"skipverify":         "JMAPSKIPVERIFY",
		"allow-http":         "JMAPALLOWHTTP",
		"to":                 "JMAPTO",
		"cc":                 "JMAPCC",
		"bcc":                "JMAPBCC",
		"subject":            "JMAPSUBJECT",
		"body":               "JMAPBODY",
		"bodyhtml":           "JMAPBODYHTML",
		"body-source":        "JMAPBODYSOURCE",
		"body-categories":    "JMAPBODYCATEGORIES",
		"template":           "JMAPTEMPLATE",
		"template-vars":      "JMAPTEMPLATEVARS",
		"attachments":        "JMAPATTACHMENTS",
		"inline-attachments": "JMAPINLINEATTACHMENTS",
		"save-to-sent":       "JMAPSAVETOSENT",
		"queue":              "JMAPQUEUE",
		"queue-db":           "GOMAILTEST_QUEUE_DB",
		"queue-max-age":      "GOMAILTEST_QUEUE_MAX_AGE",
		"messageid":          "JMAPMESSAGEID",
		"messageidsuffix":    "JMAPMESSAGEIDSUFFIX",
		"exportdir":          "JMAPEXPORTDIR",
		"delete":             "JMAPDELETE",
		"count":              "JMAPCOUNT",
		"verbose":            "JMAPVERBOSE",
		"loglevel":           "JMAPLOGLEVEL",
		"logformat":          "JMAPLOGFORMAT",
	}
	for key, env := range bindings {
		_ = v.BindEnv(key, env)
	}
}

// ConfigFromViper reads all jmap config values from the given Viper instance.
// The action field must be set by the caller (it comes from which subcommand ran).
func ConfigFromViper(v *viper.Viper) *Config {
	defaults := NewConfig()

	port := v.GetInt("port")
	if port <= 0 {
		port = defaults.Port
	}

	authMethod := v.GetString("authmethod")
	if authMethod == "" {
		authMethod = defaults.AuthMethod
	}

	logLevel := strings.ToLower(v.GetString("loglevel"))
	if logLevel == "" {
		logLevel = defaults.LogLevel
	}

	logFormat := strings.ToLower(v.GetString("logformat"))
	if logFormat == "" {
		logFormat = defaults.LogFormat
	}

	subject := v.GetString("subject")
	if subject == "" {
		subject = defaults.Subject
	}

	body := v.GetString("body")
	if body == "" {
		body = defaults.Body
	}

	count := v.GetInt("count")
	if count <= 0 {
		count = defaults.Count
	}

	return &Config{
		Host:                  v.GetString("host"),
		Port:                  port,
		ConnectAddress:        v.GetString("address"),
		IPv4Only:              v.GetBool("ipv4"),
		IPv6Only:              v.GetBool("ipv6"),
		Username:              v.GetString("username"),
		Password:              v.GetString("password"),
		AccessToken:           v.GetString("accesstoken"),
		AuthMethod:            authMethod,
		SkipVerify:            v.GetBool("skipverify"),
		AllowHTTP:             v.GetBool("allow-http"),
		To:                    parseStringSlice(v.GetString("to")),
		Cc:                    parseStringSlice(v.GetString("cc")),
		Bcc:                   parseStringSlice(v.GetString("bcc")),
		Subject:               subject,
		Body:                  body,
		BodyHTML:              v.GetString("bodyhtml"),
		BodySource:            strings.ToLower(v.GetString("body-source")),
		BodyCategories:        wikicontent.ParseCategories(v.GetString("body-categories")),
		Template:              v.GetString("template"),
		TemplateVars:          v.GetStringSlice("template-vars"),
		AttachmentFiles:       parseStringSlice(v.GetString("attachments")),
		InlineAttachmentFiles: parseStringSlice(v.GetString("inline-attachments")),
		SaveToSent:            v.GetBool("save-to-sent"),
		Queue:                 queue.SendOptionsFrom(v),
		MessageID:             v.GetString("messageid"),
		MessageIDSuffix:       v.GetString("messageidsuffix"),
		ExportDir:             v.GetString("exportdir"),
		Delete:                v.GetBool("delete"),
		Count:                 count,
		VerboseMode:           v.GetBool("verbose"),
		Quiet:                 v.GetBool("quiet"),
		Oneline:               v.GetBool("oneline"),
		LogLevel:              logLevel,
		LogFormat:             logFormat,
	}
}

// parseStringSlice splits a comma-separated string into a trimmed slice.
func parseStringSlice(s string) []string {
	if s == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	result := make([]string, 0, len(parts))
	for _, p := range parts {
		if t := strings.TrimSpace(p); t != "" {
			result = append(result, t)
		}
	}
	return result
}

// jmapHostOK requires a hostname. An http:// URL is accepted only with
// --allow-http. An https:// URL is rejected so the scheme cannot hide in --host.
func jmapHostOK(config *Config) error {
	if config == nil {
		return fmt.Errorf("host is required (--host flag)")
	}
	host := strings.TrimSpace(config.Host)
	if host == "" {
		return fmt.Errorf("host is required (--host flag)")
	}
	low := strings.ToLower(host)
	switch {
	case strings.HasPrefix(low, "http://"):
		if !config.AllowHTTP {
			return fmt.Errorf("host must be a hostname; pass --allow-http to use a cleartext JMAP URL")
		}
		return nil
	case strings.HasPrefix(low, "https://"):
		// A full https URL is still TLS. The CLI rejects it in --host;
		// library callers (tests, a pinned endpoint URL) may pass one.
		return nil
	default:
		if err := validation.ValidateHostname(host); err != nil {
			return fmt.Errorf("invalid host: %w", err)
		}
		return nil
	}
}

// validateConfiguration validates the configuration.
func validateConfiguration(config *Config) error {
	if config.Action == ActionSendMail {
		if err := config.Queue.Validate(); err != nil {
			return err
		}
	}
	if config.BodySource != "" {
		if err := wikicontent.ValidateBodySource(config.BodySource); err != nil {
			return err
		}
	}

	// Validate action
	validActions := []string{
		ActionTestConnect, ActionTestAuth,
		ActionListFolders, ActionListMail, ActionSendMail, ActionExportMessages, ActionDeleteMessages,
	}
	valid := false
	for _, a := range validActions {
		if config.Action == a {
			valid = true
			break
		}
	}
	if !valid {
		return fmt.Errorf("invalid action: %s (must be one of: %s)", config.Action, strings.Join(validActions, ", "))
	}

	// Validate host. --host stays a hostname; a scheme belongs in the transport, not the flag.
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(config.Host)), "https://") {
		return fmt.Errorf("host must be a hostname without a URL scheme")
	}
	if err := jmapHostOK(config); err != nil {
		return err
	}
	if config.AllowHTTP && strings.HasPrefix(strings.ToLower(strings.TrimSpace(config.Host)), "http://") {
		fmt.Println("Warning: --allow-http sends JMAP credentials without TLS. This is for troubleshooting only.")
	}

	// Validate port
	if config.Port <= 0 || config.Port > 65535 {
		return fmt.Errorf("invalid port: %d (must be 1-65535)", config.Port)
	}

	// Validate connect address (if provided)
	if config.ConnectAddress != "" {
		if err := validation.ValidateHostname(config.ConnectAddress); err != nil {
			return fmt.Errorf("invalid connect address: %w", err)
		}
	}

	// Validate mutual exclusion: --ipv4 and --ipv6 cannot be used together
	if err := network.ValidateIPVersionFlags(config.IPv4Only, config.IPv6Only); err != nil {
		return err
	}

	// Validate auth method
	config.AuthMethod = strings.ToLower(config.AuthMethod)
	validAuthMethods := map[string]bool{
		"auto":   true,
		"basic":  true,
		"bearer": true,
	}
	if !validAuthMethods[config.AuthMethod] {
		return fmt.Errorf("invalid auth method: %s (valid: auto, basic, bearer)", config.AuthMethod)
	}

	// Action-specific credential and parameter validation
	switch config.Action {
	case ActionTestAuth, ActionListFolders, ActionListMail,
		ActionSendMail, ActionExportMessages, ActionDeleteMessages:
		if config.Action == ActionSendMail && config.Queue.Mode == queue.ModeAlways {
			// Storing a message in the queue needs the account, not the password.
			if config.Username == "" {
				return errQueueUsername
			}
			break
		}
		if config.AccessToken == "" && config.Password == "" {
			return fmt.Errorf("%s requires either --password or --accesstoken", config.Action)
		}
	}

	if config.Action == ActionSendMail {
		if config.MessageID != "" || config.MessageIDSuffix != "" {
			if _, err := mimebuilder.ResolveMessageID(config.MessageID, config.MessageIDSuffix, mimebuilder.GenerateMessageID(config.Host, "jmaptool")); err != nil {
				return err
			}
		}
		// Validate --template/--template-vars. An .eml template is parsed
		// and its recognised fields mapped onto Email/set, so recipients
		// may come from its To/Cc/Bcc headers instead of --to.
		emlTemplate := false
		if len(config.TemplateVars) > 0 && config.Template == "" {
			return fmt.Errorf("--template-vars requires --template")
		}
		if config.Template != "" {
			if err := validation.ValidateFilePath(config.Template, "Template file"); err != nil {
				return err
			}
			if config.BodyHTML != "" {
				return fmt.Errorf("cannot use both --template and --bodyhtml simultaneously")
			}
			if config.Body != NewConfig().Body {
				return fmt.Errorf("cannot use both --template and --body simultaneously")
			}
			if _, err := tmpl.ParseVars(config.TemplateVars); err != nil {
				return fmt.Errorf("invalid --template-vars: %w", err)
			}
			emlTemplate = tmpl.IsEML(config.Template)
		}
		if len(config.To) == 0 && !emlTemplate {
			return fmt.Errorf("sendmail requires at least one recipient (--to)")
		}
	}

	if config.Action == ActionExportMessages || config.Action == ActionDeleteMessages {
		if config.MessageID == "" && strings.TrimSpace(config.Subject) == "" {
			return fmt.Errorf("%s requires --messageid and/or --subject", config.Action)
		}
	}

	// Validate log level
	config.LogLevel = strings.ToLower(config.LogLevel)
	validLogLevels := map[string]bool{
		"debug": true,
		"info":  true,
		"warn":  true,
		"error": true,
	}
	if !validLogLevels[config.LogLevel] {
		return fmt.Errorf("invalid log level: %s (valid: debug, info, warn, error)", config.LogLevel)
	}

	// Validate log format
	config.LogFormat = strings.ToLower(config.LogFormat)
	if config.LogFormat != "csv" && config.LogFormat != "json" {
		return fmt.Errorf("invalid log format: %s (valid: csv, json)", config.LogFormat)
	}

	return nil
}

// applyQuiet validates the --quiet and --oneline options against options that
// conflict with them and switches the process into the chosen mode. It must be
// called after validation and before any output is produced.
func applyQuiet(config *Config) error {
	if err := oneline.CheckConflicts(config.Oneline, config.Quiet, config.VerboseMode, config.LogLevel); err != nil {
		return fmt.Errorf("validation failed: %w", err)
	}
	if err := quiet.CheckConflicts(config.Quiet, config.VerboseMode, config.LogLevel); err != nil {
		return fmt.Errorf("validation failed: %w", err)
	}
	if config.Oneline {
		oneline.Enable()
	}
	if config.Quiet {
		quiet.Enable()
	}
	return nil
}
