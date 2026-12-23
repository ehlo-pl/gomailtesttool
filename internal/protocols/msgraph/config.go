package msgraph

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ehlo-pl/gomailtesttool/internal/common/email"
	"github.com/ehlo-pl/gomailtesttool/internal/common/logger"
	mimebuilder "github.com/ehlo-pl/gomailtesttool/internal/common/mime"
	"github.com/ehlo-pl/gomailtesttool/internal/common/oneline"
	"github.com/ehlo-pl/gomailtesttool/internal/common/quiet"
	tmpl "github.com/ehlo-pl/gomailtesttool/internal/common/template"
	"github.com/ehlo-pl/gomailtesttool/internal/common/validation"
	"github.com/ehlo-pl/gomailtesttool/internal/common/wikicontent"
	"github.com/ehlo-pl/gomailtesttool/internal/queue"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

// Config holds all application configuration including command-line flags,
// environment variables, and runtime state.
type Config struct {
	Queue    queue.SendOptions // sendmail: when to store the message in the persistent queue
	Prepared *queue.Message    // Runtime state: send this message, already built from the other fields
	// Runtime state: a queue with a worker takes over after a temporary refusal,
	// so do not wait and retry here.
	QueueTakesOver bool

	// Core configuration
	ShowVersion bool   // Display version information and exit
	TenantID    string // Azure AD Tenant ID (GUID format)
	ClientID    string // Application (Client) ID (GUID format)
	Mailbox     string // Target user email address
	Action      string // Operation to perform (getevents, sendmail, sendinvite, getinbox, getschedule)

	// Authentication configuration (mutually exclusive)
	Secret      string   // Client Secret for authentication
	PfxPath     string   // Path to .pfx certificate file
	PfxPass     string   // Password for .pfx certificate file
	Thumbprint  string   // SHA1 thumbprint of certificate in Windows Certificate Store
	Delegated   bool     // Use delegated permissions flow instead of application permissions
	AuthFlow    string   // Delegated auth flow: devicecode, browser
	RedirectURL string   // Redirect URL for browser auth flow
	Scopes      []string // OAuth scopes to request (delegated mode)
	BearerToken string   // Pre-obtained Bearer token for authentication

	// Email recipients (using stringSlice type for comma-separated lists)
	To                    stringSlice // To recipients for email
	Cc                    stringSlice // CC recipients for email
	Bcc                   stringSlice // BCC recipients for email
	AttachmentFiles       stringSlice // File paths to attach to email
	InlineAttachmentFiles stringSlice // File paths to embed inline via cid: (referenced from BodyHTML)
	Headers               []string    // Custom headers in "Name: Value" form

	// Email content
	Subject        string   // Email subject line
	Body           string   // Email body text content
	BodySource     string   // Body used when none is given: "wikipedia" (random article), "rfc", "poetry" or "static"
	BodyCategories []string // Wikipedia categories for the "wikipedia" body source; empty means the defaults
	BodyHTML       string   // Email body HTML content (future use)
	Priority       string   // Email priority: high, normal, low (maps to Graph Importance)
	Template       string   // Path to a message template: .eml (fields mapped to the Graph API) or HTML body file
	TemplateVars   []string // Template variables in "key=value" form, referenced as {{.key}}
	MIMEBase64     string   // Path to a complete .eml file sent as base64-encoded MIME
	SaveToSent     bool     // Save a copy in Sent Items (Graph API saveToSentItems)

	// Calendar invite configuration
	InviteSubject string // Subject of calendar meeting invitation
	StartTime     string // Start time in RFC3339 format (e.g., 2026-01-15T14:00:00Z)
	EndTime       string // End time in RFC3339 format
	Timezone      string // Event timezone name Graph interprets start/end in (default: UTC)

	// Meeting response configuration (respondmeeting)
	EventID             string // Graph event ID to respond to
	MeetingResponse     string // accept, decline, or tentative
	Comment             string // Optional comment included in the response
	SendMeetingResponse bool   // Whether to send the response to the organizer (default: true)

	// Folder selection (listmail)
	Folder string // Well-known or custom folder name for listmail (default: inbox)

	// Search configuration
	MessageID       string // Internet Message ID for searches or a complete ID for sendmail/draft
	MessageIDSuffix string // Domain suffix for the generated ID used by sendmail/draft

	// Export configuration
	ExportMethod string // exportmessages method: "content" (.eml via message $value, default) or "exportitems" (Graph beta mailbox exportItems)
	ExportDir    string // Directory under which to create the dated export folder (default: OS temp dir)

	// Message removal configuration
	ConfirmDelete bool // Confirm once for the full matching set instead of per message
	Permanent     bool // Permanently delete messages instead of moving them to Deleted Items
	Delete        bool // Delete messages after successfully exporting them

	// Network configuration
	ProxyURL   string        // HTTP/HTTPS proxy URL (e.g., http://proxy.example.com:8080)
	MaxRetries int           // Maximum retry attempts for transient failures (default: 3)
	RetryDelay time.Duration // Base delay between retries in milliseconds (default: 2000ms)

	// Runtime configuration
	VerboseMode  bool   // Enable verbose diagnostic output (maps to DEBUG log level)
	Quiet        bool   // Suppress all terminal output; data actions print only data
	Oneline      bool   // Print one summary line instead of the normal output
	LogLevel     string // Logging level: DEBUG, INFO, WARN, ERROR (default: INFO)
	OutputFormat string // Output format: text, json (default: text)
	LogFormat    string // Log file format: csv, json (default: csv)
	Count        int    // Number of items to retrieve (for getevents and getinbox actions)
	Duration     int    // Meeting slot length in minutes (findtimeslot)
	Method       string // Availability HTTP method: "post" (calendar/getSchedule, default) or "get" (calendarView)
	ViewType     string // getschedule output view: merged, list, busy, free (default: merged)
}

// NewConfig creates a new Config with sensible default values.
func NewConfig() *Config {
	return &Config{
		Subject:             "Automated Tool Notification",
		Body:                "It's a test message, please ignore",
		Priority:            "normal",
		InviteSubject:       "System Sync",
		Timezone:            "UTC",
		Action:              ActionGetInbox,
		Count:               3,
		VerboseMode:         false,
		LogLevel:            "INFO",
		OutputFormat:        "text",
		LogFormat:           "csv",
		ShowVersion:         false,
		MaxRetries:          3,
		RetryDelay:          2000 * time.Millisecond,
		SendMeetingResponse: true,
	}
}

// Action constants
const (
	ActionGetEvents         = "getevents"
	ActionSendMail          = "sendmail"
	ActionSaveDraft         = "draft"
	ActionSendInvite        = "sendinvite"
	ActionRespondMeeting    = "respondmeeting"
	ActionGetInbox          = "getinbox"
	ActionListFolders       = "listfolders"
	ActionListMail          = "listmail"
	ActionGetSchedule       = "getschedule"
	ActionFindTimeSlot      = "findtimeslot"
	ActionExportInbox       = "exportinbox"
	ActionSearchAndExport   = "searchandexport"
	ActionExportMessages    = "exportmessages"
	ActionRemoveMessages    = "removemessages"
	ActionExportBearerToken = "exportbearertoken"
	ActionTestConnect       = "testconnect"
	ActionTestAuth          = "testauth"
)

// Delegated auth flows accepted by --authflow; an empty AuthFlow means device code.
const (
	AuthFlowDeviceCode = "devicecode"
	AuthFlowBrowser    = "browser"
)

// RegisterPersistentFlags registers flags shared by all msgraph subcommands
// on the given parent command (the "msgraph" cobra.Command).
func RegisterPersistentFlags(cmd *cobra.Command) {
	f := cmd.PersistentFlags()

	// Authentication
	f.String("tenantid", "", "The Azure Tenant ID (env: MSGRAPHTENANTID)")
	f.String("clientid", "", "The Application (Client) ID (env: MSGRAPHCLIENTID)")
	f.String("secret", "", "The Client Secret (env: MSGRAPHSECRET)")
	f.String("pfx", "", "Path to the .pfx certificate file (env: MSGRAPHPFX)")
	f.String("pfxpass", "", "Password for the .pfx file (env: MSGRAPHPFXPASS)")
	f.String("thumbprint", "", "Thumbprint of the certificate in the CurrentUser\\My store (env: MSGRAPHTHUMBPRINT)")
	f.Bool("delegated", false, "Use delegated permissions auth flow (env: MSGRAPHDELEGATED)")
	_ = f.MarkDeprecated("delegated", "delegated mode flags are deprecated; see docs/protocols/msgraph.md")
	// Default is empty (not AuthFlowDeviceCode): a non-empty default would make
	// ConfigFromViper infer delegated mode for every invocation, breaking app-only
	// auth. An empty AuthFlow is treated as device code once delegated mode is
	// explicitly requested (see validateAuthConfiguration and getDelegatedCredential).
	f.String("authflow", "", "Delegated auth flow: devicecode, browser (env: MSGRAPHAUTHFLOW)")
	_ = f.MarkDeprecated("authflow", "delegated mode flags are deprecated; see docs/protocols/msgraph.md")
	f.String("redirecturl", "", "Redirect URL for browser auth flow (env: MSGRAPHREDIRECTURL)")
	_ = f.MarkDeprecated("redirecturl", "delegated mode flags are deprecated; see docs/protocols/msgraph.md")
	f.String("scope", "", "Comma-separated delegated scopes; default covers mail/calendar operations (env: MSGRAPHSCOPE)")
	_ = f.MarkDeprecated("scope", "delegated mode flags are deprecated; see docs/protocols/msgraph.md")
	f.String("bearertoken", "", "Pre-obtained Bearer token for authentication (env: MSGRAPHBEARERTOKEN)")

	// Target
	f.String("mailbox", "", "The target EXO mailbox email address (env: MSGRAPHMAILBOX)")

	// Network
	f.String("proxy", "", "HTTP/HTTPS proxy URL (e.g., http://proxy.example.com:8080) (env: MSGRAPHPROXY)")
	f.Int("maxretries", 3, "Maximum retry attempts for transient failures (env: MSGRAPHMAXRETRIES)")
	f.Int("retrydelay", 2000, "Base delay between retries in milliseconds (env: MSGRAPHRETRYDELAY)")

	// Output
	f.Bool("verbose", false, "Enable verbose output (env: -)")
	f.BoolP("quiet", "q", false, "Suppress all output; only the exit code reports the result (data actions print only essential data). Cannot be combined with --verbose (env: MSGRAPHQUIET)")
	f.Bool("oneline", false, "Print only one line that summarises the action. Cannot be combined with --quiet or --verbose (env: MSGRAPHONELINE)")
	f.String("loglevel", "INFO", "Logging level: DEBUG, INFO, WARN, ERROR (env: MSGRAPHLOGLEVEL)")
	f.String("output", "text", "Output format: text, json (env: MSGRAPHOUTPUT)")
	f.String("logformat", "csv", "Log file format: csv, json (env: MSGRAPHLOGFORMAT)")
}

// BindEnvs registers Viper environment variable bindings for all msgraph config keys.
// Must be called after RegisterPersistentFlags.
func BindEnvs(v *viper.Viper) {
	bindings := map[string]string{
		"quiet":              "MSGRAPHQUIET",
		"oneline":            "MSGRAPHONELINE",
		"tenantid":           "MSGRAPHTENANTID",
		"clientid":           "MSGRAPHCLIENTID",
		"secret":             "MSGRAPHSECRET",
		"pfx":                "MSGRAPHPFX",
		"pfxpass":            "MSGRAPHPFXPASS",
		"thumbprint":         "MSGRAPHTHUMBPRINT",
		"delegated":          "MSGRAPHDELEGATED",
		"authflow":           "MSGRAPHAUTHFLOW",
		"redirecturl":        "MSGRAPHREDIRECTURL",
		"scope":              "MSGRAPHSCOPE",
		"bearertoken":        "MSGRAPHBEARERTOKEN",
		"mailbox":            "MSGRAPHMAILBOX",
		"to":                 "MSGRAPHTO",
		"cc":                 "MSGRAPHCC",
		"bcc":                "MSGRAPHBCC",
		"subject":            "MSGRAPHSUBJECT",
		"body":               "MSGRAPHBODY",
		"bodyhtml":           "MSGRAPHBODYHTML",
		"body-source":        "MSGRAPHBODYSOURCE",
		"body-categories":    "MSGRAPHBODYCATEGORIES",
		"priority":           "MSGRAPHPRIORITY",
		"template":           "MSGRAPHTEMPLATE",
		"template-vars":      "MSGRAPHTEMPLATEVARS",
		"mimebase64":         "MSGRAPHMIMEBASE64",
		"attachments":        "MSGRAPHATTACHMENTS",
		"inline-attachments": "MSGRAPHINLINEATTACHMENTS",
		"start":              "MSGRAPHSTART",
		"end":                "MSGRAPHEND",
		"timezone":           "MSGRAPHTIMEZONE",
		"duration":           "MSGRAPHDURATION",
		"method":             "MSGRAPHMETHOD",
		"folder":             "MSGRAPHFOLDER",
		"messageid":          "MSGRAPHMESSAGEID",
		"messageidsuffix":    "MSGRAPHMESSAGEIDSUFFIX",
		"exportdir":          "MSGRAPHEXPORTDIR",
		"exportmethod":       "MSGRAPHEXPORTMETHOD",
		"confirmdelete":      "MSGRAPHCONFIRMDELETE",
		"permanent":          "MSGRAPHPERMANENT",
		"delete":             "MSGRAPHDELETE",
		"proxy":              "MSGRAPHPROXY",
		"maxretries":         "MSGRAPHMAXRETRIES",
		"retrydelay":         "MSGRAPHRETRYDELAY",
		"loglevel":           "MSGRAPHLOGLEVEL",
		"output":             "MSGRAPHOUTPUT",
		"logformat":          "MSGRAPHLOGFORMAT",
		"count":              "MSGRAPHCOUNT",
		"header":             "MSGRAPHHEADER",
		"save-to-sent":       "MSGRAPHSAVETOSENT",
		"queue":              "MSGRAPHQUEUE",
		"queue-db":           "GOMAILTEST_QUEUE_DB",
		"queue-max-age":      "GOMAILTEST_QUEUE_MAX_AGE",
		"event-id":           "MSGRAPHEVENTID",
		"response":           "MSGRAPHRESPONSE",
		"comment":            "MSGRAPHCOMMENT",
		"send-response":      "MSGRAPHSENDRESPONSE",
	}
	for key, env := range bindings {
		_ = v.BindEnv(key, env)
	}
}

// ConfigFromViper reads all msgraph config values from the given Viper instance.
// The action field must be set by the caller (it comes from which subcommand ran).
func ConfigFromViper(v *viper.Viper) *Config {
	defaults := NewConfig()

	retryDelayMs := v.GetInt("retrydelay")
	if retryDelayMs <= 0 {
		retryDelayMs = 2000
	}

	count := v.GetInt("count")
	if count <= 0 {
		count = defaults.Count
	}

	duration := v.GetInt("duration")
	if duration <= 0 {
		duration = 30
	}

	maxRetries := v.GetInt("maxretries")
	if maxRetries < 0 {
		maxRetries = defaults.MaxRetries
	}

	subject := v.GetString("subject")
	if subject == "" {
		subject = defaults.Subject
	}

	body := v.GetString("body")
	if body == "" {
		body = defaults.Body
	}

	priority := strings.ToLower(v.GetString("priority"))
	if priority == "" {
		priority = defaults.Priority
	}

	logLevel := v.GetString("loglevel")
	if logLevel == "" {
		logLevel = defaults.LogLevel
	}

	outputFormat := strings.ToLower(v.GetString("output"))
	if outputFormat == "" {
		outputFormat = defaults.OutputFormat
	}

	logFormat := strings.ToLower(v.GetString("logformat"))
	if logFormat == "" {
		logFormat = defaults.LogFormat
	}

	authFlow := strings.ToLower(v.GetString("authflow"))
	// --authflow devicecode|browser implies delegated mode; --delegated is deprecated.
	delegated := v.GetBool("delegated") || authFlow == AuthFlowDeviceCode || authFlow == AuthFlowBrowser

	return &Config{
		TenantID:              v.GetString("tenantid"),
		ClientID:              v.GetString("clientid"),
		Mailbox:               v.GetString("mailbox"),
		Secret:                v.GetString("secret"),
		PfxPath:               v.GetString("pfx"),
		PfxPass:               v.GetString("pfxpass"),
		Thumbprint:            v.GetString("thumbprint"),
		BearerToken:           v.GetString("bearertoken"),
		Delegated:             delegated,
		AuthFlow:              authFlow,
		RedirectURL:           strings.TrimSpace(v.GetString("redirecturl")),
		Scopes:                parseStringSlice(v.GetString("scope")),
		To:                    parseStringSlice(v.GetString("to")),
		Cc:                    parseStringSlice(v.GetString("cc")),
		Bcc:                   parseStringSlice(v.GetString("bcc")),
		AttachmentFiles:       parseStringSlice(v.GetString("attachments")),
		InlineAttachmentFiles: parseStringSlice(v.GetString("inline-attachments")),
		Headers:               v.GetStringSlice("header"),
		Subject:               subject,
		Body:                  body,
		BodyHTML:              v.GetString("bodyhtml"),
		BodySource:            strings.ToLower(v.GetString("body-source")),
		BodyCategories:        wikicontent.ParseCategories(v.GetString("body-categories")),
		Priority:              priority,
		Template:              v.GetString("template"),
		TemplateVars:          v.GetStringSlice("template-vars"),
		MIMEBase64:            v.GetString("mimebase64"),
		SaveToSent:            v.GetBool("save-to-sent"),
		Queue:                 queue.SendOptionsFrom(v),
		InviteSubject:         v.GetString("invite-subject"),
		StartTime:             v.GetString("start"),
		EndTime:               v.GetString("end"),
		Timezone:              v.GetString("timezone"),
		EventID:               v.GetString("event-id"),
		MeetingResponse:       strings.ToLower(v.GetString("response")),
		Comment:               v.GetString("comment"),
		SendMeetingResponse:   v.GetBool("send-response"),
		Folder:                v.GetString("folder"),
		MessageID:             v.GetString("messageid"),
		MessageIDSuffix:       v.GetString("messageidsuffix"),
		ExportDir:             v.GetString("exportdir"),
		ExportMethod:          strings.ToLower(v.GetString("exportmethod")),
		ConfirmDelete:         v.GetBool("confirmdelete"),
		Permanent:             v.GetBool("permanent"),
		Delete:                v.GetBool("delete"),
		ProxyURL:              v.GetString("proxy"),
		MaxRetries:            maxRetries,
		RetryDelay:            time.Duration(retryDelayMs) * time.Millisecond,
		VerboseMode:           v.GetBool("verbose"),
		Quiet:                 v.GetBool("quiet"),
		Oneline:               v.GetBool("oneline"),
		LogLevel:              logLevel,
		OutputFormat:          outputFormat,
		LogFormat:             logFormat,
		Count:                 count,
		Duration:              duration,
		Method:                strings.ToLower(strings.TrimSpace(v.GetString("method"))),
		ViewType:              strings.ToLower(strings.TrimSpace(v.GetString("viewtype"))),
	}
}

// parseStringSlice parses a comma-separated string into a stringSlice.
// Returns nil for an empty string.
func parseStringSlice(s string) stringSlice {
	if s == "" {
		return nil
	}
	var result stringSlice
	_ = result.Set(s)
	return result
}

// validateConfiguration validates all required configuration fields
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

	// Storing a message in the queue needs no credentials.
	queueing := config.Action == ActionSendMail && config.Queue.Mode == queue.ModeAlways
	if !queueing {
		if err := validateGUID(config.TenantID, "Tenant ID"); err != nil {
			return err
		}
		if err := validateGUID(config.ClientID, "Client ID"); err != nil {
			return err
		}
	}
	if err := validateEmail(config.Mailbox); err != nil {
		return fmt.Errorf("invalid mailbox: %w", err)
	}

	if !queueing {
		if err := validateAuthConfiguration(config); err != nil {
			return err
		}
	}

	if (config.Action == ActionSendMail || config.Action == ActionSaveDraft) &&
		(config.MessageID != "" || config.MessageIDSuffix != "") {
		if _, err := mimebuilder.ResolveMessageID(config.MessageID, config.MessageIDSuffix, mimebuilder.GenerateMessageID("", "msgraphtool")); err != nil {
			return err
		}
	}

	// Validate attachment file paths
	for i, attachmentPath := range config.AttachmentFiles {
		fieldName := fmt.Sprintf("Attachment file #%d", i+1)
		if err := validateFilePath(attachmentPath, fieldName); err != nil {
			return err
		}
	}

	// Validate inline attachment file paths
	for i, attachmentPath := range config.InlineAttachmentFiles {
		fieldName := fmt.Sprintf("Inline attachment file #%d", i+1)
		if err := validateFilePath(attachmentPath, fieldName); err != nil {
			return err
		}
	}

	// Validate custom headers
	if _, err := email.ParseHeaders(config.Headers); err != nil {
		return fmt.Errorf("invalid --header: %w", err)
	}

	// Validate --template/--template-vars. Unlike SMTP/gmail, an .eml
	// template is parsed and its recognised fields mapped onto the Graph
	// send API, so attachment/header/priority flags still apply.
	if len(config.TemplateVars) > 0 && config.Template == "" {
		return fmt.Errorf("--template-vars requires --template")
	}
	if config.Template != "" {
		if err := validateFilePath(config.Template, "Template file"); err != nil {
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
	}

	if config.MIMEBase64 != "" {
		if config.Action != ActionSendMail {
			return fmt.Errorf("--mimebase64 is only supported by sendmail")
		}
		if !strings.EqualFold(filepath.Ext(config.MIMEBase64), ".eml") {
			return fmt.Errorf("--mimebase64 requires a .eml file")
		}
		if err := validateFilePath(config.MIMEBase64, "MIME message file"); err != nil {
			return err
		}
		file, err := os.Open(config.MIMEBase64)
		if err != nil {
			return fmt.Errorf("MIME message file is not readable: %w", err)
		}
		if err := file.Close(); err != nil {
			return fmt.Errorf("MIME message file is not readable: %w", err)
		}
		if config.Template != "" || len(config.TemplateVars) > 0 {
			return fmt.Errorf("--mimebase64 cannot be used with --template or --template-vars")
		}
		defaults := NewConfig()
		if len(config.To) > 0 || len(config.Cc) > 0 || len(config.Bcc) > 0 ||
			config.Subject != defaults.Subject || config.Body != defaults.Body ||
			config.BodyHTML != "" || len(config.AttachmentFiles) > 0 ||
			len(config.InlineAttachmentFiles) > 0 || len(config.Headers) > 0 ||
			config.Priority != defaults.Priority || config.MessageID != "" ||
			config.MessageIDSuffix != "" || config.SaveToSent {
			return fmt.Errorf("--mimebase64 cannot be combined with message content, recipient, or --save-to-sent options")
		}
	}

	// Validate email priority
	switch config.Priority {
	case "high", "normal", "low":
	default:
		return fmt.Errorf("invalid --priority: %s (must be one of: high, normal, low)", config.Priority)
	}

	// Validate email lists if provided
	if len(config.To) > 0 {
		if err := validateEmails(config.To, "To recipients"); err != nil {
			return err
		}
	}
	if len(config.Cc) > 0 {
		if err := validateEmails(config.Cc, "CC recipients"); err != nil {
			return err
		}
	}
	if len(config.Bcc) > 0 {
		if err := validateEmails(config.Bcc, "BCC recipients"); err != nil {
			return err
		}
	}

	// Validate RFC3339 times if provided
	if err := validateRFC3339Time(config.StartTime, "Start time"); err != nil {
		return err
	}
	if err := validateRFC3339Time(config.EndTime, "End time"); err != nil {
		return err
	}

	// Validate output format
	if config.OutputFormat != "text" && config.OutputFormat != "json" {
		return fmt.Errorf("invalid output format: %s (use: text, json)", config.OutputFormat)
	}

	// Validate availability-method requirements
	if config.Action == ActionGetSchedule || config.Action == ActionFindTimeSlot {
		switch config.Method {
		case "", MethodPost, MethodGet:
		default:
			return fmt.Errorf("invalid --method: %s (use: get, post)", config.Method)
		}
	}

	// Validate getschedule-specific requirements
	if config.Action == ActionGetSchedule {
		switch config.ViewType {
		case "", ViewMerged, ViewList, ViewBusy, ViewFree:
		default:
			return fmt.Errorf("invalid --viewtype: %s (use: merged, list, busy, free)", config.ViewType)
		}
		if len(config.To) == 0 {
			return fmt.Errorf("getschedule action requires --to parameter (recipient email address)")
		}
		if len(config.To) > 1 {
			return fmt.Errorf("getschedule action only supports checking one recipient at a time (got %d recipients)", len(config.To))
		}
	}

	// Validate findtimeslot-specific requirements
	if config.Action == ActionFindTimeSlot {
		if len(config.To) == 0 {
			return fmt.Errorf("findtimeslot action requires --to parameter (recipient email address)")
		}
		if len(config.To) > 1 {
			return fmt.Errorf("findtimeslot action only supports checking one recipient at a time (got %d recipients)", len(config.To))
		}
		if config.Duration < 5 || config.Duration > 480 {
			return fmt.Errorf("invalid --duration: %d (must be 5-480 minutes)", config.Duration)
		}
	}

	// Validate searchandexport-specific requirements
	if config.Action == ActionSearchAndExport {
		if config.MessageID == "" {
			return fmt.Errorf("searchandexport action requires --messageid parameter")
		}

		// SECURITY: Validate Message-ID format to prevent OData injection attacks
		if err := validateMessageID(config.MessageID); err != nil {
			return fmt.Errorf("invalid message ID: %w", err)
		}
	}

	// Validate respondmeeting-specific requirements
	if config.Action == ActionRespondMeeting {
		if config.EventID == "" {
			return fmt.Errorf("respondmeeting action requires --event-id parameter")
		}
		switch config.MeetingResponse {
		case "accept", "decline", "tentative":
		default:
			return fmt.Errorf("respondmeeting --response must be one of: accept, decline, tentative (got %q)", config.MeetingResponse)
		}
	}

	if config.Action == ActionExportMessages {
		if config.Permanent && !config.Delete {
			return fmt.Errorf("--permanent requires --delete for exportmessages")
		}
		switch config.ExportMethod {
		case "", ExportMethodContent, ExportMethodExportItems:
		default:
			return fmt.Errorf("--exportmethod must be %q or %q (got %q)", ExportMethodContent, ExportMethodExportItems, config.ExportMethod)
		}
	}

	// Validate search and removal actions that select messages.
	if config.Action == ActionExportMessages || config.Action == ActionRemoveMessages {
		if config.MessageID == "" && strings.TrimSpace(config.Subject) == "" && strings.TrimSpace(config.Folder) == "" {
			return fmt.Errorf("%s action requires --messageid, --subject and/or --folder parameter", config.Action)
		}

		if config.MessageID != "" {
			// SECURITY: Validate Message-ID format to prevent OData injection attacks
			if err := validateMessageID(config.MessageID); err != nil {
				return fmt.Errorf("invalid message ID: %w", err)
			}
		}

		if config.Subject != "" {
			if err := validateSearchSubject(config.Subject); err != nil {
				return fmt.Errorf("invalid subject: %w", err)
			}
		}
	}

	return nil
}

// validateExportBearerTokenConfiguration validates config for exportbearertoken action.
func validateExportBearerTokenConfiguration(config *Config) error {
	if config.BearerToken == "" {
		if err := validateGUID(config.TenantID, "Tenant ID"); err != nil {
			return err
		}
		if err := validateGUID(config.ClientID, "Client ID"); err != nil {
			return err
		}
	}

	if err := validateAuthConfiguration(config); err != nil {
		return err
	}

	if config.OutputFormat != "text" && config.OutputFormat != "json" {
		return fmt.Errorf("invalid output format: %s (use: text, json)", config.OutputFormat)
	}

	return nil
}

// validateTestConnectConfiguration validates config for the testconnect action.
// testconnect is an unauthenticated network/TLS probe against the Graph endpoint,
// so it needs neither credentials, tenant/client IDs, nor a mailbox — only a
// valid output format (and any proxy is validated at dial time).
func validateTestConnectConfiguration(config *Config) error {
	if config.OutputFormat != "text" && config.OutputFormat != "json" {
		return fmt.Errorf("invalid output format: %s (use: text, json)", config.OutputFormat)
	}
	return nil
}

// validateTestAuthConfiguration validates config for the testauth action. Like
// exportbearertoken it verifies a credential rather than operating on a mailbox,
// so the mailbox is optional (validated only when provided for the supplementary
// Graph check). Tenant/Client IDs are required unless a pre-obtained bearer token
// is supplied.
func validateTestAuthConfiguration(config *Config) error {
	if config.BearerToken == "" {
		if err := validateGUID(config.TenantID, "Tenant ID"); err != nil {
			return err
		}
		if err := validateGUID(config.ClientID, "Client ID"); err != nil {
			return err
		}
	}

	if err := validateAuthConfiguration(config); err != nil {
		return err
	}

	if config.Mailbox != "" {
		if err := validateEmail(config.Mailbox); err != nil {
			return fmt.Errorf("invalid mailbox: %w", err)
		}
	}

	if config.OutputFormat != "text" && config.OutputFormat != "json" {
		return fmt.Errorf("invalid output format: %s (use: text, json)", config.OutputFormat)
	}

	return nil
}

func validateAuthConfiguration(config *Config) error {
	if config.Delegated {
		switch config.AuthFlow {
		case "", AuthFlowDeviceCode:
		case AuthFlowBrowser:
			if config.RedirectURL == "" {
				return fmt.Errorf("browser delegated flow requires --redirecturl")
			}
		default:
			return fmt.Errorf("invalid --authflow: %s (must be one of: %s, %s)", config.AuthFlow, AuthFlowDeviceCode, AuthFlowBrowser)
		}

		if config.Secret != "" || config.PfxPath != "" || config.Thumbprint != "" {
			if config.BearerToken != "" {
				return fmt.Errorf("multiple authentication methods provided: in delegated mode with --bearertoken, do not combine with --secret, --pfx, or --thumbprint")
			}
			return fmt.Errorf("delegated mode without --bearertoken does not support --secret, --pfx, or --thumbprint")
		}
		return nil
	}

	authMethodCount := 0
	if config.Secret != "" {
		authMethodCount++
	}
	if config.PfxPath != "" {
		authMethodCount++
	}
	if config.Thumbprint != "" {
		authMethodCount++
	}
	if config.BearerToken != "" {
		authMethodCount++
	}

	if authMethodCount == 0 {
		return fmt.Errorf("missing authentication: must provide one of --secret, --pfx, --thumbprint, or --bearertoken")
	}
	if authMethodCount > 1 {
		return fmt.Errorf("multiple authentication methods provided: use only one of --secret, --pfx, --thumbprint, or --bearertoken")
	}

	if config.PfxPath != "" {
		if err := validateFilePath(config.PfxPath, "PFX certificate file"); err != nil {
			return err
		}
	}

	return nil
}

// stringSlice implements the pflag.Value interface for comma-separated string lists.
type stringSlice []string

// String returns the comma-separated string representation of the slice.
func (s *stringSlice) String() string {
	if s == nil {
		return ""
	}
	return strings.Join(*s, ",")
}

// Set parses a comma-separated string into a slice of trimmed strings.
func (s *stringSlice) Set(value string) error {
	if value == "" {
		*s = nil
		return nil
	}
	parts := strings.Split(value, ",")
	var result []string
	for _, p := range parts {
		trimmed := strings.TrimSpace(p)
		if trimmed != "" {
			result = append(result, trimmed)
		}
	}
	*s = result
	return nil
}

// Type returns the type name for pflag usage.
func (s *stringSlice) Type() string {
	return "stringSlice"
}

// validateEmail wraps the common validation package.
func validateEmail(email string) error {
	return validation.ValidateEmail(email)
}

// validateEmails wraps the common validation package.
func validateEmails(emails []string, fieldName string) error {
	return validation.ValidateEmails(emails, fieldName)
}

// validateGUID wraps the common validation package.
func validateGUID(guid, fieldName string) error {
	return validation.ValidateGUID(guid, fieldName)
}

// validateRFC3339Time validates that a string matches RFC3339 or PowerShell sortable timestamp format
func validateRFC3339Time(timeStr, fieldName string) error {
	if timeStr == "" {
		return nil // Empty is allowed (defaults are used)
	}
	_, err := parseFlexibleTime(timeStr)
	if err != nil {
		return fmt.Errorf("%s: %w", fieldName, err)
	}
	return nil
}

// validateFilePath wraps the common validation package.
func validateFilePath(path, fieldName string) error {
	return validation.ValidateFilePath(path, fieldName)
}

// Export methods for the exportmessages action.
const (
	ExportMethodContent     = "content"
	ExportMethodExportItems = "exportitems"
)

// getschedule HTTP methods (--method)
const (
	MethodPost = "post"
	MethodGet  = "get"
)

// getschedule view types (--viewtype)
const (
	ViewMerged = "merged"
	ViewList   = "list"
	ViewBusy   = "busy"
	ViewFree   = "free"
)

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
	if (config.Quiet || config.Oneline) && config.Action == ActionRemoveMessages && !config.ConfirmDelete {
		return fmt.Errorf("validation failed: --quiet or --oneline with removemessages requires --confirmdelete (interactive confirmation cannot be shown)")
	}
	if config.Oneline {
		oneline.Enable()
	}
	if config.Quiet {
		quiet.Enable()
		if config.OutputFormat == "json" {
			quiet.UseJSON()
		}
	}
	return nil
}
