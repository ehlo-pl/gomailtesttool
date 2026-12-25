package ews

import (
	"fmt"
	"strings"
	"time"

	"github.com/ehlo-pl/gomailtesttool/internal/common/logger"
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

// Config holds all ewstool configuration.
type Config struct {
	Queue    queue.SendOptions // sendmail: when to store the message in the persistent queue
	Prepared *queue.Message    // Runtime state: send this message, already built from the other fields

	// Core configuration
	Action string

	// EWS server configuration
	Host             string
	Port             int
	EWSPath          string // default /EWS/Exchange.asmx
	AutodiscoverPath string // default /autodiscover/autodiscover.svc
	Timeout          time.Duration

	// Authentication
	Username    string
	Password    string
	AccessToken string // OAuth2 Bearer token
	AuthMethod  string // NTLM, Basic, Bearer, auto
	Domain      string // AD domain for NTLM (can be extracted from DOMAIN\user)
	Mailbox     string // Mailbox to act as, by impersonation (optional)
	// MailboxIsHint: Mailbox only names the mailbox of the credentials, and helps
	// Exchange to route the requests. Set by library callers.
	MailboxIsHint bool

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
	Template              string   // Path to a message template: .eml (fields mapped to EWS CreateItem) or HTML body file
	TemplateVars          []string // Template variables in "key=value" form, referenced as {{.key}}
	AttachmentFiles       []string // File paths to attach
	InlineAttachmentFiles []string // File paths to embed inline via cid:<filename>
	SaveToSent            bool     // Save a copy in the Sent Items folder (EWS SendAndSaveCopy)

	// Calendar (getevents, sendinvite, getschedule)
	StartTime string
	EndTime   string

	// Search / export (exportmessages)
	MessageID       string
	MessageIDSuffix string
	ExportDir       string
	Delete          bool // Delete messages after successfully exporting them

	// Pagination (listmail, exportmessages)
	Count int

	// Meeting slot search (findtimeslot)
	Duration int // slot length in minutes

	// Free/busy test (freebusy)
	Timezone string // IANA timezone name for interpreting/displaying times (default: UTC)
	Interval int    // merged free/busy slot interval in minutes (default: 30)

	// Meeting response (respondmeeting)
	ItemID              string // EWS ItemId of the meeting request or calendar item
	ChangeKey           string // Optional EWS ChangeKey for optimistic concurrency
	MeetingResponse     string // accept, decline, or tentative
	Comment             string // Optional comment included in the response
	SendMeetingResponse bool   // Whether to send the response to the organizer (default: true)

	// TLS configuration
	SkipVerify        bool
	AllowInsecureAuth bool   // troubleshooting: send credentials over HTTP port 80
	TLSVersion        string // 1.2, 1.3

	// Network configuration
	ProxyURL string
	IPv4Only bool // Force resolving --host to an IPv4 (A record) address
	IPv6Only bool // Force resolving --host to an IPv6 (AAAA record) address

	// Runtime configuration
	VerboseMode bool
	Quiet       bool // Suppress all terminal output; data actions print only data
	Oneline     bool // Print one summary line instead of the normal output
	LogLevel    string
	LogFormat   string // csv, json
}

// defaultSendMailBody is the sendmail --body flag default. It is also used to
// detect an explicit --body when checking mutual exclusion with --template.
const defaultSendMailBody = "It's a test message, please ignore"

// Action constants
const (
	ActionTestConnect    = "testconnect"
	ActionTestAuth       = "testauth"
	ActionGetFolder      = "getfolder"
	ActionAutodiscover   = "autodiscover"
	ActionListFolders    = "listfolders"
	ActionListMail       = "listmail"
	ActionSendMail       = "sendmail"
	ActionSaveDraft      = "draft"
	ActionExportMessages = "exportmessages"
	ActionDeleteMessages = "deletemessages"
	ActionFindTimeSlot   = "findtimeslot"
	ActionGetEvents      = "getevents"
	ActionSendInvite     = "sendinvite"
	ActionGetSchedule    = "getschedule"
	ActionFreeBusy       = "freebusy"
	ActionRespondMeeting = "respondmeeting"
)

// NewConfig creates a new Config with default values.
func NewConfig() *Config {
	return &Config{
		Port:                443,
		EWSPath:             "/EWS/Exchange.asmx",
		AutodiscoverPath:    "/autodiscover/autodiscover.svc",
		Timeout:             30 * time.Second,
		AuthMethod:          "auto",
		SkipVerify:          false,
		TLSVersion:          "1.2",
		VerboseMode:         false,
		LogLevel:            "INFO",
		LogFormat:           "csv",
		Timezone:            "UTC",
		Interval:            30,
		SendMeetingResponse: true,
	}
}

// RegisterPersistentFlags registers flags shared by all ews subcommands.
func RegisterPersistentFlags(cmd *cobra.Command) {
	f := cmd.PersistentFlags()

	// EWS server
	f.String("host", "", "Exchange server hostname or IP address (env: EWSHOST)")
	f.Int("port", 443, "HTTPS port (env: EWSPORT)")
	f.Int("timeout", 30, "Connection timeout in seconds (env: EWSTIMEOUT)")
	f.String("ewspath", "/EWS/Exchange.asmx", "EWS endpoint path (env: EWSPATH)")
	f.String("autodiscoverpath", "/autodiscover/autodiscover.svc", "Autodiscover endpoint path (env: EWSAUTODISCOVERPATH)")

	// Authentication
	f.String("username", "", "Username: DOMAIN\\user for NTLM, email for Basic/Bearer (env: EWSUSERNAME)")
	f.String("password", "", "Password (env: EWSPASSWORD)")
	f.String("accesstoken", "", "OAuth2 Bearer token (env: EWSACCESSTOKEN)")
	f.String("authmethod", "auto", "Auth method: NTLM, Basic, Bearer, auto (env: EWSAUTHMETHOD)")
	f.String("domain", "", "AD domain for NTLM (optional, can be embedded in username as DOMAIN\\user) (env: EWSDOMAIN)")
	f.String("mailbox", "", "SMTP address of the mailbox to act as; the account needs the ApplicationImpersonation role unless it is its own mailbox. For freebusy: the mailbox to check (env: EWSMAILBOX)")

	// TLS
	f.Bool("skipverify", false, "Skip TLS certificate verification — use for self-signed certs (env: EWSSKIPVERIFY)")
	f.Bool("allow-insecure-auth", false, "Troubleshooting: send credentials over HTTP port 80 (env: EWSALLOWINSECUREAUTH)")
	f.String("tlsversion", "1.2", "Minimum TLS version: 1.2, 1.3 (env: EWSTLSVERSION)")

	// Network
	f.String("proxy", "", "HTTP/HTTPS proxy URL (env: EWSPROXY)")
	f.Bool("ipv4", false, "Force IPv4: resolve --host to an A record and connect over IPv4 (env: EWSIPV4)")
	f.Bool("ipv6", false, "Force IPv6: resolve --host to an AAAA record and connect over IPv6 (env: EWSIPV6)")

	// Output
	f.Bool("verbose", false, "Enable verbose output")
	f.BoolP("quiet", "q", false, "Suppress all output; only the exit code reports the result (data actions print only essential data). Cannot be combined with --verbose (env: EWSQUIET)")
	f.Bool("oneline", false, "Print only one line that summarises the action. Cannot be combined with --quiet or --verbose (env: EWSONELINE)")
	f.String("loglevel", "INFO", "Logging level: DEBUG, INFO, WARN, ERROR")
	f.String("logformat", "csv", "Log file format: csv, json (env: EWSLOGFORMAT)")
}

// BindEnvs registers Viper environment variable bindings for all ews config keys.
func BindEnvs(v *viper.Viper) {
	bindings := map[string]string{
		"quiet":               "EWSQUIET",
		"oneline":             "EWSONELINE",
		"host":                "EWSHOST",
		"port":                "EWSPORT",
		"timeout":             "EWSTIMEOUT",
		"ewspath":             "EWSPATH",
		"autodiscoverpath":    "EWSAUTODISCOVERPATH",
		"username":            "EWSUSERNAME",
		"password":            "EWSPASSWORD",
		"accesstoken":         "EWSACCESSTOKEN",
		"authmethod":          "EWSAUTHMETHOD",
		"domain":              "EWSDOMAIN",
		"mailbox":             "EWSMAILBOX",
		"skipverify":          "EWSSKIPVERIFY",
		"allow-insecure-auth": "EWSALLOWINSECUREAUTH",
		"tlsversion":          "EWSTLSVERSION",
		"to":                  "EWSTO",
		"cc":                  "EWSCC",
		"bcc":                 "EWSBCC",
		"subject":             "EWSSUBJECT",
		"body":                "EWSBODY",
		"bodyhtml":            "EWSBODYHTML",
		"body-source":         "EWSBODYSOURCE",
		"body-categories":     "EWSBODYCATEGORIES",
		"template":            "EWSTEMPLATE",
		"template-vars":       "EWSTEMPLATEVARS",
		"attachments":         "EWSATTACHMENTS",
		"inline-attachments":  "EWSINLINEATTACHMENTS",
		"save-to-sent":        "EWSSAVETOSENT",
		"queue":               "EWSQUEUE",
		"queue-db":            "GOMAILTEST_QUEUE_DB",
		"queue-max-age":       "GOMAILTEST_QUEUE_MAX_AGE",
		"start":               "EWSSTART",
		"end":                 "EWSEND",
		"messageid":           "EWSMESSAGEID",
		"messageidsuffix":     "EWSMESSAGEIDSUFFIX",
		"exportdir":           "EWSEXPORTDIR",
		"delete":              "EWSDELETE",
		"count":               "EWSCOUNT",
		"duration":            "EWSDURATION",
		"timezone":            "EWSTIMEZONE",
		"interval":            "EWSINTERVAL",
		"proxy":               "EWSPROXY",
		"ipv4":                "EWSIPV4",
		"ipv6":                "EWSIPV6",
		"logformat":           "EWSLOGFORMAT",
		"item-id":             "EWSITEMID",
		"change-key":          "EWSCHANGEKEY",
		"response":            "EWSRESPONSE",
		"comment":             "EWSCOMMENT",
		"send-response":       "EWSSENDRESPONSE",
	}
	for key, env := range bindings {
		_ = v.BindEnv(key, env)
	}
}

// ConfigFromViper reads all ews config values from the given Viper instance.
func ConfigFromViper(v *viper.Viper) *Config {
	defaults := NewConfig()

	port := v.GetInt("port")
	if port <= 0 {
		port = defaults.Port
	}

	timeoutSec := v.GetInt("timeout")
	if timeoutSec <= 0 {
		timeoutSec = 30
	}

	authMethod := v.GetString("authmethod")
	if authMethod == "" {
		authMethod = defaults.AuthMethod
	}

	tlsVersion := v.GetString("tlsversion")
	if tlsVersion == "" {
		tlsVersion = defaults.TLSVersion
	}

	ewsPath := v.GetString("ewspath")
	if ewsPath == "" {
		ewsPath = defaults.EWSPath
	}

	autodiscoverPath := v.GetString("autodiscoverpath")
	if autodiscoverPath == "" {
		autodiscoverPath = defaults.AutodiscoverPath
	}

	logLevel := v.GetString("loglevel")
	if logLevel == "" {
		logLevel = defaults.LogLevel
	}

	logFormat := strings.ToLower(v.GetString("logformat"))
	if logFormat == "" {
		logFormat = defaults.LogFormat
	}

	subject := v.GetString("subject")
	if subject == "" {
		subject = "Automated Tool Notification"
	}

	body := v.GetString("body")
	if body == "" {
		body = defaultSendMailBody
	}

	count := v.GetInt("count")
	if count <= 0 {
		count = 10
	}

	duration := v.GetInt("duration")
	if duration <= 0 {
		duration = 30
	}

	timezone := v.GetString("timezone")
	if timezone == "" {
		timezone = defaults.Timezone
	}

	interval := v.GetInt("interval")
	if interval <= 0 {
		interval = defaults.Interval
	}

	return &Config{
		Host:                  v.GetString("host"),
		Port:                  port,
		EWSPath:               ewsPath,
		AutodiscoverPath:      autodiscoverPath,
		Timeout:               time.Duration(timeoutSec) * time.Second,
		Username:              v.GetString("username"),
		Password:              v.GetString("password"),
		AccessToken:           v.GetString("accesstoken"),
		AuthMethod:            authMethod,
		Domain:                v.GetString("domain"),
		Mailbox:               v.GetString("mailbox"),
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
		StartTime:             v.GetString("start"),
		EndTime:               v.GetString("end"),
		MessageID:             v.GetString("messageid"),
		MessageIDSuffix:       v.GetString("messageidsuffix"),
		ExportDir:             v.GetString("exportdir"),
		Delete:                v.GetBool("delete"),
		Count:                 count,
		Duration:              duration,
		Timezone:              timezone,
		Interval:              interval,
		ItemID:                v.GetString("item-id"),
		ChangeKey:             v.GetString("change-key"),
		MeetingResponse:       strings.ToLower(v.GetString("response")),
		Comment:               v.GetString("comment"),
		SendMeetingResponse:   v.GetBool("send-response"),
		SkipVerify:            v.GetBool("skipverify"),
		AllowInsecureAuth:     v.GetBool("allow-insecure-auth"),
		TLSVersion:            tlsVersion,
		ProxyURL:              v.GetString("proxy"),
		IPv4Only:              v.GetBool("ipv4"),
		IPv6Only:              v.GetBool("ipv6"),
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

// validateConfiguration validates the EWS configuration and resolves auto auth method.
func validateConfiguration(config *Config) error {
	if err := logger.ValidateLogFormat(config.LogFormat); err != nil {
		return err
	}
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

	validActions := []string{
		ActionTestConnect, ActionTestAuth, ActionGetFolder, ActionAutodiscover,
		ActionListFolders, ActionListMail, ActionSendMail, ActionSaveDraft, ActionExportMessages,
		ActionGetEvents, ActionSendInvite, ActionGetSchedule, ActionFindTimeSlot, ActionFreeBusy,
		ActionRespondMeeting, ActionDeleteMessages,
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

	if config.SkipVerify {
		fmt.Println("╔════════════════════════════════════════════════════════════════╗")
		fmt.Println("║  ⚠️  WARNING: TLS CERTIFICATE VERIFICATION DISABLED            ║")
		fmt.Println("║                                                                ║")
		fmt.Println("║  The --skipverify flag disables TLS certificate validation.   ║")
		fmt.Println("║  This makes the connection vulnerable to man-in-the-middle    ║")
		fmt.Println("║  attacks. Only use this for testing with self-signed certs.   ║")
		fmt.Println("╚════════════════════════════════════════════════════════════════╝")
		fmt.Println()
	}

	if config.Host == "" {
		return fmt.Errorf("host is required (--host flag)")
	}
	if err := validation.ValidateHostname(config.Host); err != nil {
		return fmt.Errorf("invalid host: %w", err)
	}
	if err := validation.ValidatePort(config.Port); err != nil {
		return fmt.Errorf("invalid port: %w", err)
	}
	if err := validateEndpointPath("ewspath", config.EWSPath); err != nil {
		return err
	}
	if err := validateEndpointPath("autodiscoverpath", config.AutodiscoverPath); err != nil {
		return err
	}
	if err := refuseInsecureEWS(config); err != nil {
		return err
	}
	if config.Port == 80 && config.AllowInsecureAuth && (config.Password != "" || config.AccessToken != "") {
		fmt.Println("Warning: --allow-insecure-auth sends EWS credentials over HTTP. This is for troubleshooting only.")
	}
	if err := validation.ValidateProxyURL(config.ProxyURL); err != nil {
		return fmt.Errorf("invalid proxy URL: %w", err)
	}

	// Validate mutual exclusion: --ipv4 and --ipv6 cannot be used together
	if err := network.ValidateIPVersionFlags(config.IPv4Only, config.IPv6Only); err != nil {
		return err
	}

	// Resolve "auto" auth method
	if strings.EqualFold(config.AuthMethod, "auto") {
		config.AuthMethod = resolveAuthMethod(config)
	}

	// Action-specific validation
	switch config.Action {
	case ActionTestAuth, ActionGetFolder, ActionListFolders, ActionListMail,
		ActionSendMail, ActionSaveDraft, ActionExportMessages,
		ActionGetEvents, ActionSendInvite, ActionGetSchedule, ActionFindTimeSlot, ActionFreeBusy,
		ActionRespondMeeting, ActionDeleteMessages:
		if config.Username == "" {
			return fmt.Errorf("%s requires --username", config.Action)
		}
		if config.Action == ActionSendMail && config.Queue.Mode == queue.ModeAlways {
			break // storing a message in the queue needs no password
		}
		if strings.EqualFold(config.AuthMethod, "Bearer") {
			if config.AccessToken == "" {
				return fmt.Errorf("bearer authentication requires --accesstoken")
			}
		} else if config.Password == "" {
			return fmt.Errorf("%s requires --password (or --accesstoken for Bearer)", config.Action)
		}

	case ActionAutodiscover:
		if config.Username == "" {
			return fmt.Errorf("autodiscover requires --username (email address)")
		}
		if err := validation.ValidateEmail(config.Username); err != nil {
			return fmt.Errorf("autodiscover --username must be an email address: %w", err)
		}
	}

	if config.Action == ActionSendMail || config.Action == ActionSaveDraft {
		if config.MessageID != "" || config.MessageIDSuffix != "" {
			if _, err := mimebuilder.ResolveMessageID(config.MessageID, config.MessageIDSuffix, mimebuilder.GenerateMessageID(config.Host, "ewstool")); err != nil {
				return err
			}
		}
		// Validate --template/--template-vars. An .eml template is parsed
		// and its recognised fields mapped onto EWS CreateItem, so
		// recipients may come from its To/Cc headers instead of --to.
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
			if config.Body != defaultSendMailBody {
				return fmt.Errorf("cannot use both --template and --body simultaneously")
			}
			if _, err := tmpl.ParseVars(config.TemplateVars); err != nil {
				return fmt.Errorf("invalid --template-vars: %w", err)
			}
			emlTemplate = tmpl.IsEML(config.Template)
		}
		if len(config.To) == 0 && !emlTemplate {
			return fmt.Errorf("%s requires at least one recipient (--to)", config.Action)
		}
	}

	if config.Action == ActionExportMessages || config.Action == ActionDeleteMessages {
		if config.MessageID == "" && strings.TrimSpace(config.Subject) == "" {
			return fmt.Errorf("%s requires --messageid and/or --subject", config.Action)
		}
	}

	if config.Action == ActionSendInvite {
		if len(config.To) == 0 {
			return fmt.Errorf("sendinvite requires at least one attendee (--to)")
		}
		if config.StartTime == "" || config.EndTime == "" {
			return fmt.Errorf("sendinvite requires --start and --end parameters")
		}
	}

	if config.Action == ActionGetSchedule || config.Action == ActionFindTimeSlot {
		if len(config.To) == 0 {
			return fmt.Errorf("%s requires --to parameter (recipient email address)", config.Action)
		}
		if len(config.To) > 1 {
			return fmt.Errorf("%s only supports checking one recipient at a time (got %d recipients)", config.Action, len(config.To))
		}
	}

	if config.Action == ActionFindTimeSlot {
		if config.Duration < 5 || config.Duration > 480 {
			return fmt.Errorf("invalid --duration: %d (must be 5-480 minutes)", config.Duration)
		}
	}

	if config.Action != ActionFreeBusy {
		if err := validateImpersonation(config); err != nil {
			return err
		}
	}

	if config.Action == ActionFreeBusy {
		if config.Mailbox == "" {
			return fmt.Errorf("freebusy requires --mailbox (target mailbox SMTP address)")
		}
		if config.StartTime == "" {
			return fmt.Errorf("freebusy requires --start")
		}
		if config.EndTime == "" {
			return fmt.Errorf("freebusy requires --end")
		}
		start, err := parseFlexibleTime(config.StartTime)
		if err != nil {
			return fmt.Errorf("invalid --start: %w", err)
		}
		end, err := parseFlexibleTime(config.EndTime)
		if err != nil {
			return fmt.Errorf("invalid --end: %w", err)
		}
		if !end.After(start) {
			return fmt.Errorf("freebusy --end must be after --start")
		}
		if _, err := time.LoadLocation(config.Timezone); err != nil {
			return fmt.Errorf("invalid --timezone %q: %w", config.Timezone, err)
		}
		if config.Interval < 5 || config.Interval > 60 {
			return fmt.Errorf("invalid --interval: %d (must be 5-60 minutes)", config.Interval)
		}
	}

	if config.Action == ActionRespondMeeting {
		if config.ItemID == "" {
			return fmt.Errorf("respondmeeting requires --item-id (EWS ItemId of the meeting request)")
		}
		switch config.MeetingResponse {
		case "accept", "decline", "tentative":
		default:
			return fmt.Errorf("respondmeeting --response must be one of: accept, decline, tentative (got %q)", config.MeetingResponse)
		}
	}

	// Validate time formats when provided (getevents defaults both).
	if config.Action == ActionGetEvents || config.Action == ActionSendInvite ||
		config.Action == ActionGetSchedule || config.Action == ActionFindTimeSlot {
		if config.StartTime != "" {
			if _, err := parseFlexibleTime(config.StartTime); err != nil {
				return fmt.Errorf("invalid --start: %w", err)
			}
		}
		if config.EndTime != "" {
			if _, err := parseFlexibleTime(config.EndTime); err != nil {
				return fmt.Errorf("invalid --end: %w", err)
			}
		}
	}

	return nil
}

// resolveAuthMethod determines the auth method from config when set to "auto".
func resolveAuthMethod(config *Config) string {
	if config.AccessToken != "" {
		return "Bearer"
	}
	if strings.Contains(config.Username, `\`) || config.Domain != "" {
		return "NTLM"
	}
	return "Basic"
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
