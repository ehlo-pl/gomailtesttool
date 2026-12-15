package smtp

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"

	"github.com/ehlo-pl/gomailtesttool/internal/common/email"
	"github.com/ehlo-pl/gomailtesttool/internal/common/logger"
	mimebuilder "github.com/ehlo-pl/gomailtesttool/internal/common/mime"
	"github.com/ehlo-pl/gomailtesttool/internal/common/security"
	"github.com/ehlo-pl/gomailtesttool/internal/common/template"
	tlsutil "github.com/ehlo-pl/gomailtesttool/internal/common/tls"
	"github.com/ehlo-pl/gomailtesttool/internal/common/validation"
)

// SendMail performs end-to-end email sending test.
func SendMail(ctx context.Context, config *Config, csvLogger logger.Logger, slogLogger *slog.Logger) error {
	if config.SMTPS {
		if config.ConnectAddress != "" {
			fmt.Printf("Sending test email via %s:%d (SMTPS) (connecting via %s)...\n\n", config.Host, config.Port, config.ConnectAddress)
		} else {
			fmt.Printf("Sending test email via %s:%d (SMTPS)...\n\n", config.Host, config.Port)
		}
	} else {
		if config.ConnectAddress != "" {
			fmt.Printf("Sending test email via %s:%d (connecting via %s)...\n\n", config.Host, config.Port, config.ConnectAddress)
		} else {
			fmt.Printf("Sending test email via %s:%d...\n\n", config.Host, config.Port)
		}
	}

	// Write CSV header
	if err := writeSMTPCSVHeader(csvLogger, []string{
		"Action", "Status", "Server", "Port", "Connect_Address", "From", "To", "Cc", "Bcc",
		"Subject", "Body_Type", "Attachment_Count", "SMTP_Response_Code", "Message_ID",
		"TLS_Version", "Cipher_Suite", "Cipher_Strength",
		"Cert_Subject", "Cert_Issuer", "Cert_SANs",
		"Cert_Valid_From", "Cert_Valid_To", "Cert_Verification_Status",
		"Error",
	}); err != nil {
		logger.LogError(slogLogger, "Failed to write CSV header", "error", err)
	}

	bodyType := "Text"
	if config.BodyHTML != "" {
		bodyType = "HTML"
	}
	if config.RawMessage != nil {
		bodyType = "EML"
	}
	attachmentCount := len(config.Attachments) + len(config.InlineAttachments)
	attachmentCountStr := fmt.Sprintf("%d", attachmentCount)

	fmt.Printf("From:    %s\n", config.From)
	fmt.Printf("To:      %s\n", strings.Join(config.To, ", "))
	if len(config.Cc) > 0 {
		fmt.Printf("Cc:      %s\n", strings.Join(config.Cc, ", "))
	}
	if len(config.Bcc) > 0 {
		fmt.Printf("Bcc:     %s\n", strings.Join(config.Bcc, ", "))
	}
	fmt.Printf("Subject: %s\n", config.Subject)
	fmt.Printf("Body Type: %s\n", bodyType)
	if attachmentCount > 0 {
		fmt.Printf("Attachments: %d file(s)\n", attachmentCount)
	}
	fmt.Println()

	// Create and connect client
	client := NewSMTPClient(config.Host, config.Port, config)
	logger.LogDebug(slogLogger, "Connecting to SMTP server")

	if err := client.Connect(ctx); err != nil {
		logger.LogError(slogLogger, "Connection failed", "error", err)
		if logErr := writeSMTPCSVRow(csvLogger, []string{
			config.Action, "FAILURE", config.Host, fmt.Sprintf("%d", config.Port),
			config.ConnectAddress, config.From, strings.Join(config.To, ", "), strings.Join(config.Cc, ", "), strings.Join(config.Bcc, ", "), config.Subject, bodyType, attachmentCountStr, "", "",
			"", "", "", "", "", "", "", "", "", // No TLS info on connection failure
			err.Error(),
		}); logErr != nil {
			logger.LogError(slogLogger, "Failed to write CSV row", "error", logErr)
		}
		return err
	}
	defer func() { _ = client.Close() }()

	if config.SMTPS {
		if config.ConnectAddress != "" {
			fmt.Printf("✓ Connected with SMTPS (implicit TLS) via %s\n", config.ConnectAddress)
		} else {
			fmt.Printf("✓ Connected with SMTPS (implicit TLS)\n")
		}
	} else {
		if config.ConnectAddress != "" {
			fmt.Printf("✓ Connected via %s\n", config.ConnectAddress)
		} else {
			fmt.Printf("✓ Connected\n")
		}
	}

	// Send EHLO
	logger.LogDebug(slogLogger, "Sending EHLO command")
	caps, err := client.EHLO("smtptool.local")
	if err != nil {
		logger.LogError(slogLogger, "EHLO failed", "error", err)
		if logErr := writeSMTPCSVRow(csvLogger, []string{
			config.Action, "FAILURE", config.Host, fmt.Sprintf("%d", config.Port),
			config.ConnectAddress, config.From, strings.Join(config.To, ", "), strings.Join(config.Cc, ", "), strings.Join(config.Bcc, ", "), config.Subject, bodyType, attachmentCountStr, "", "",
			"", "", "", "", "", "", "", "", "", // No TLS info on EHLO failure
			err.Error(),
		}); logErr != nil {
			logger.LogError(slogLogger, "Failed to write CSV row", "error", logErr)
		}
		return err
	}

	// Handle TLS: either already established via SMTPS, or upgrade via STARTTLS
	var tlsState *tls.ConnectionState
	if config.SMTPS {
		// For SMTPS, TLS is already established
		tlsState = client.GetTLSState()
		if config.VerboseMode && tlsState != nil {
			displayComprehensiveTLSInfo(tlsState, client.GetHost(), config.VerboseMode)
		}
	} else if needsStartTLS(config, caps, hasCredentials(config)) && caps.SupportsSTARTTLS() {
		// STARTTLS if forced, available on a common SMTP port, or needed to get AUTH
		fmt.Println("Upgrading to TLS...")
		tlsVersion := tlsutil.ParseTLSVersion(config.TLSVersion)
		tlsConfig := &tls.Config{
			ServerName:         client.GetHost(), // resolved MX hostname if --use-mx, otherwise --host
			InsecureSkipVerify: config.SkipVerify,
			MinVersion:         tlsVersion,
			MaxVersion:         tlsVersion, // Force exact TLS version
		}

		tlsState, err = client.StartTLS(tlsConfig)
		if err != nil {
			logger.LogError(slogLogger, "STARTTLS failed", "error", err)
			if logErr := writeSMTPCSVRow(csvLogger, []string{
				config.Action, "FAILURE", config.Host, fmt.Sprintf("%d", config.Port),
				config.ConnectAddress, config.From, strings.Join(config.To, ", "), strings.Join(config.Cc, ", "), strings.Join(config.Bcc, ", "), config.Subject, bodyType, attachmentCountStr, "", "",
				"", "", "", "", "", "", "", "", "", // No TLS info on STARTTLS failure
				fmt.Sprintf("STARTTLS failed: %v", err),
			}); logErr != nil {
				logger.LogError(slogLogger, "Failed to write CSV row", "error", logErr)
			}
			return fmt.Errorf("STARTTLS failed: %w", err)
		}

		fmt.Println("✓ TLS upgrade successful")

		// Show TLS cipher information in verbose mode
		if config.VerboseMode {
			displayComprehensiveTLSInfo(tlsState, client.GetHost(), config.VerboseMode)
		}

		// Re-run EHLO on encrypted connection
		caps, err = client.EHLO("smtptool.local")
		if err != nil {
			return fmt.Errorf("EHLO on encrypted connection failed: %w", err)
		}
	} else if config.StartTLS {
		msg := "STARTTLS required but not offered by the server"
		fmt.Printf("✗ %s\n", msg)
		if logErr := writeSMTPCSVRow(csvLogger, []string{
			config.Action, "FAILURE", config.Host, fmt.Sprintf("%d", config.Port),
			config.ConnectAddress, config.From, strings.Join(config.To, ", "), strings.Join(config.Cc, ", "), strings.Join(config.Bcc, ", "), config.Subject, bodyType, attachmentCountStr, "", "",
			"", "", "", "", "", "", "", "", "", // No TLS info without STARTTLS
			msg,
		}); logErr != nil {
			logger.LogError(slogLogger, "Failed to write CSV row", "error", logErr)
		}
		return errors.New(msg)
	}

	if warn, err := refusePlaintextCredentials(config, client.GetTLSState() != nil); err != nil {
		msg := err.Error()
		fmt.Printf("✗ %s\n", msg)
		tlsData := formatTLSInfoForCSV(tlsState, client.GetHost())
		if logErr := writeSMTPCSVRow(csvLogger, []string{
			config.Action, "FAILURE", config.Host, fmt.Sprintf("%d", config.Port),
			config.ConnectAddress, config.From, strings.Join(config.To, ", "), strings.Join(config.Cc, ", "), strings.Join(config.Bcc, ", "), config.Subject, bodyType, attachmentCountStr, "", "",
			tlsData.TLSVersion, tlsData.CipherSuite, tlsData.CipherStrength,
			tlsData.CertSubject, tlsData.CertIssuer, tlsData.CertSANs,
			tlsData.CertValidFrom, tlsData.CertValidTo, tlsData.VerificationStatus,
			msg,
		}); logErr != nil {
			logger.LogError(slogLogger, "Failed to write CSV row", "error", logErr)
		}
		return err
	} else if warn {
		fmt.Println("Warning: " + insecureAuthNote)
	}

	// Authenticate if credentials provided (password or access token)
	if hasCredentials(config) {
		fmt.Println("Authenticating...")
		authMechanisms := caps.GetAuthMechanisms()
		methodToUse := selectAuthMechanism([]string{config.AuthMethod}, authMechanisms, config.AccessToken != "")

		if methodToUse == "" {
			msg := "No compatible authentication mechanism found"
			tlsData := formatTLSInfoForCSV(tlsState, client.GetHost())
			if logErr := writeSMTPCSVRow(csvLogger, []string{
				config.Action, "FAILURE", config.Host, fmt.Sprintf("%d", config.Port),
				config.ConnectAddress, config.From, strings.Join(config.To, ", "), strings.Join(config.Cc, ", "), strings.Join(config.Bcc, ", "), config.Subject, bodyType, attachmentCountStr, "", "",
				tlsData.TLSVersion, tlsData.CipherSuite, tlsData.CipherStrength,
				tlsData.CertSubject, tlsData.CertIssuer, tlsData.CertSANs,
				tlsData.CertValidFrom, tlsData.CertValidTo, tlsData.VerificationStatus,
				msg,
			}); logErr != nil {
				logger.LogError(slogLogger, "Failed to write CSV row", "error", logErr)
			}
			return fmt.Errorf("no compatible authentication mechanism found")
		}

		if err := client.Auth(config.Username, config.Password, config.AccessToken, []string{methodToUse}); err != nil {
			logger.LogError(slogLogger, "Authentication failed",
				"error", err,
				"username", security.MaskUsername(config.Username),
				"password", security.MaskPassword(config.Password),
				"accesstoken", security.MaskAccessToken(config.AccessToken),
				"method", methodToUse)

			// Show TLS cipher information on auth failure if verbose and TLS was used
			if config.VerboseMode && tlsState != nil {
				fmt.Println("\nAuthentication failed. TLS Connection Details:")
				displayComprehensiveTLSInfo(tlsState, client.GetHost(), config.VerboseMode)
			}

			tlsData := formatTLSInfoForCSV(tlsState, client.GetHost())
			if logErr := writeSMTPCSVRow(csvLogger, []string{
				config.Action, "FAILURE", config.Host, fmt.Sprintf("%d", config.Port),
				config.ConnectAddress, config.From, strings.Join(config.To, ", "), strings.Join(config.Cc, ", "), strings.Join(config.Bcc, ", "), config.Subject, bodyType, attachmentCountStr, "", "",
				tlsData.TLSVersion, tlsData.CipherSuite, tlsData.CipherStrength,
				tlsData.CertSubject, tlsData.CertIssuer, tlsData.CertSANs,
				tlsData.CertValidFrom, tlsData.CertValidTo, tlsData.VerificationStatus,
				fmt.Sprintf("Auth failed: %v", err),
			}); logErr != nil {
				logger.LogError(slogLogger, "Failed to write CSV row", "error", logErr)
			}
			return fmt.Errorf("authentication failed: %w", err)
		}

		fmt.Println("✓ Authentication successful")
	}

	// Build email message — unless an .eml --template already provided the
	// complete rendered message for raw injection.
	messageData := config.RawMessage
	messageID := config.RawMessageID
	if messageData == nil {
		messageID, err = mimebuilder.ResolveMessageID(config.MessageID, config.MessageIDSuffix, generateMessageID(config.Host))
		if err != nil {
			return fmt.Errorf("invalid Message-ID: %w", err)
		}
		messageData, err = buildMIMEMessageWithID(config, slogLogger, messageID)
		if err != nil {
			logger.LogError(slogLogger, "Failed to build email message", "error", err)
			if logErr := writeSMTPCSVRow(csvLogger, []string{
				config.Action, "FAILURE", config.Host, fmt.Sprintf("%d", config.Port),
				config.ConnectAddress, config.From, strings.Join(config.To, ", "), strings.Join(config.Cc, ", "), strings.Join(config.Bcc, ", "), config.Subject, bodyType, attachmentCountStr, "", "",
				"", "", "", "", "", "", "", "", "",
				fmt.Sprintf("Failed to build message: %v", err),
			}); logErr != nil {
				logger.LogError(slogLogger, "Failed to write CSV row", "error", logErr)
			}
			return fmt.Errorf("failed to build email message: %w", err)
		}
	} else if config.MessageID != "" || config.MessageIDSuffix != "" {
		defaultID := config.RawMessageID
		if defaultID == "" {
			defaultID = generateMessageID(config.Host)
		}
		messageID, err = mimebuilder.ResolveMessageID(config.MessageID, config.MessageIDSuffix, defaultID)
		if err != nil {
			return fmt.Errorf("invalid Message-ID: %w", err)
		}
		messageData, err = replaceRawMessageID(messageData, messageID)
		if err != nil {
			return fmt.Errorf("failed to set template Message-ID: %w", err)
		}
	}

	// Send email. The SMTP envelope (RCPT TO) includes To, Cc, and Bcc
	// recipients; only To and Cc appear in the message headers.
	envelopeRecipients := collectEnvelopeRecipients(config)

	fmt.Println("\nSending message...")
	logger.LogDebug(slogLogger, "Sending email", "from", config.From, "to", config.To, "cc", config.Cc, "bcc", config.Bcc)

	serverResponse, err := client.SendMail(config.From, envelopeRecipients, messageData)
	if err != nil {
		logger.LogError(slogLogger, "Failed to send email", "error", err)
		tlsData := formatTLSInfoForCSV(tlsState, client.GetHost())
		if logErr := writeSMTPCSVRow(csvLogger, []string{
			config.Action, "FAILURE", config.Host, fmt.Sprintf("%d", config.Port),
			config.ConnectAddress, config.From, strings.Join(config.To, ", "), strings.Join(config.Cc, ", "), strings.Join(config.Bcc, ", "), config.Subject, bodyType, attachmentCountStr, "", "",
			tlsData.TLSVersion, tlsData.CipherSuite, tlsData.CipherStrength,
			tlsData.CertSubject, tlsData.CertIssuer, tlsData.CertSANs,
			tlsData.CertValidFrom, tlsData.CertValidTo, tlsData.VerificationStatus,
			err.Error(),
		}); logErr != nil {
			logger.LogError(slogLogger, "Failed to write CSV row", "error", logErr)
		}
		return fmt.Errorf("failed to send email: %w", err)
	}

	fmt.Println("✓ Message sent successfully")
	if messageID != "" {
		fmt.Printf("  Message-ID: <%s>\n", messageID)
	}
	if internetMessageID := extractInternetMessageID(serverResponse); internetMessageID != "" {
		fmt.Printf("  InternetMessage-ID: %s\n", internetMessageID)
	}

	// Log to CSV
	tlsData := formatTLSInfoForCSV(tlsState, client.GetHost())
	if logErr := writeSMTPCSVRow(csvLogger, []string{
		config.Action, "SUCCESS", config.Host, fmt.Sprintf("%d", config.Port),
		config.ConnectAddress, config.From, strings.Join(config.To, ", "), strings.Join(config.Cc, ", "), strings.Join(config.Bcc, ", "), config.Subject,
		bodyType, attachmentCountStr,
		"250", messageID,
		tlsData.TLSVersion, tlsData.CipherSuite, tlsData.CipherStrength,
		tlsData.CertSubject, tlsData.CertIssuer, tlsData.CertSANs,
		tlsData.CertValidFrom, tlsData.CertValidTo, tlsData.VerificationStatus,
		"",
	}); logErr != nil {
		logger.LogError(slogLogger, "Failed to write CSV row", "error", logErr)
	}

	fmt.Println("\n✓ Email sending test completed successfully")
	logger.LogInfo(slogLogger, "sendmail completed successfully", "messageID", messageID)

	return nil
}

func writeSMTPCSVHeader(csvLogger logger.Logger, columns []string) error {
	if csvLogger == nil {
		return nil
	}

	shouldWrite, err := csvLogger.ShouldWriteHeader()
	if err != nil {
		return err
	}
	if !shouldWrite {
		return nil
	}

	return csvLogger.WriteHeader(columns)
}

func writeSMTPCSVRow(csvLogger logger.Logger, row []string) error {
	if csvLogger == nil {
		return nil
	}

	return csvLogger.WriteRow(row)
}

// buildEmailMessage constructs a simple RFC 5322 plain-text email message.
// It delegates assembly to the shared mime builder. The plain-text path loads
// no attachments and parses no custom headers, so Build cannot fail. SMTP omits
// Bcc from the headers — recipients travel in the envelope (RCPT TO).
func buildEmailMessage(from string, to, cc []string, subject, body, priority string) []byte {
	return buildEmailMessageWithID(from, to, cc, subject, body, priority, generateMessageID(""))
}

func buildEmailMessageWithID(from string, to, cc []string, subject, body, priority, messageID string) []byte {
	data, _ := mimebuilder.Build(mimebuilder.Message{
		From:      from,
		To:        to,
		Cc:        cc,
		Subject:   subject,
		TextBody:  body,
		Priority:  priority,
		MessageID: messageID,
	})
	return data
}

// buildMIMEMessage constructs an RFC 5322 email message, adding MIME multipart
// structure as needed for an HTML body, attachments, inline attachments, and/or
// custom headers. If none of these extras are configured, it falls back to the
// simple plain-text message produced by buildEmailMessage (unchanged behavior).
func buildMIMEMessage(config *Config, slogLogger *slog.Logger) ([]byte, error) {
	messageID, err := mimebuilder.ResolveMessageID(config.MessageID, config.MessageIDSuffix, generateMessageID(config.Host))
	if err != nil {
		return nil, err
	}
	return buildMIMEMessageWithID(config, slogLogger, messageID)
}

func buildMIMEMessageWithID(config *Config, slogLogger *slog.Logger, messageID string) ([]byte, error) {
	hasExtras := config.BodyHTML != "" || len(config.Attachments) > 0 || len(config.InlineAttachments) > 0 || len(config.Headers) > 0
	if !hasExtras {
		return buildEmailMessageWithID(config.From, config.To, config.Cc, config.Subject, config.Body, config.Priority, messageID), nil
	}

	customHeaders, err := email.ParseHeaders(config.Headers)
	if err != nil {
		return nil, err
	}

	onSkip := func(path string, loadErr error) {
		logger.LogWarn(slogLogger, "Could not read attachment file", "path", path, "error", loadErr)
	}

	attachments, err := email.LoadAttachments(config.Attachments, onSkip)
	if err != nil {
		return nil, fmt.Errorf("attachments: %w", err)
	}
	inlineAttachments, err := email.LoadInlineAttachments(config.InlineAttachments, onSkip)
	if err != nil {
		return nil, fmt.Errorf("inline attachments: %w", err)
	}

	// SMTP omits Bcc from the message headers — the envelope carries recipients.
	return mimebuilder.Build(mimebuilder.Message{
		From:        config.From,
		To:          config.To,
		Cc:          config.Cc,
		Subject:     config.Subject,
		TextBody:    config.Body,
		HTMLBody:    config.BodyHTML,
		Priority:    config.Priority,
		Headers:     customHeaders,
		Attachments: attachments,
		Inline:      inlineAttachments,
		MessageID:   messageID,
	})
}

func replaceRawMessageID(message []byte, messageID string) ([]byte, error) {
	if messageID == "" {
		return nil, fmt.Errorf("Message-ID is empty")
	}
	headerEnd := bytes.Index(message, []byte("\r\n\r\n"))
	lineEnding := "\r\n"
	if headerEnd < 0 {
		headerEnd = bytes.Index(message, []byte("\n\n"))
		lineEnding = "\n"
	}
	if headerEnd < 0 {
		return nil, fmt.Errorf("message template has no header/body separator")
	}

	headers := strings.Split(string(message[:headerEnd]), lineEnding)
	replaced := false
	for i, header := range headers {
		if strings.HasPrefix(strings.ToLower(header), "message-id:") {
			headers[i] = "Message-ID: <" + messageID + ">"
			replaced = true
			break
		}
	}
	if !replaced {
		headers = append(headers, "Message-ID: <"+messageID+">")
	}
	return append([]byte(strings.Join(headers, lineEnding)+lineEnding+lineEnding), message[headerEnd+len(lineEnding)*2:]...), nil
}

// sanitizeEmailHeader removes CRLF sequences from email header values to prevent
// header injection attacks. This is a defense-in-depth measure.
func sanitizeEmailHeader(header string) string {
	return mimebuilder.SanitizeHeader(header)
}

// priorityHeaderLines returns the "Name: Value" header lines (without CRLF)
// for the given priority.
func priorityHeaderLines(priority string) []string {
	return mimebuilder.PriorityHeaderLines(priority)
}

// resolveTemplate renders --template (if set) and applies it to the config.
// HTML mode (non-.eml extension) fills BodyHTML with the rendered content;
// EML mode stores the complete rendered message for raw injection into DATA
// and fills the envelope fields from the EML headers where flags were not
// provided (flags win over EML headers).
func resolveTemplate(config *Config) error {
	if config.Template == "" {
		return nil
	}

	vars, err := template.ParseVars(config.TemplateVars)
	if err != nil {
		return fmt.Errorf("invalid --template-vars: %w", err)
	}
	rendered, err := template.Render(config.Template, vars)
	if err != nil {
		return err
	}

	if !template.IsEML(config.Template) {
		config.BodyHTML = rendered
		return nil
	}

	parsed, err := template.ParseEML(rendered)
	if err != nil {
		return fmt.Errorf("template %s: %w", config.Template, err)
	}
	if config.From == "" {
		config.From = parsed.From
	}
	if len(config.To) == 0 {
		config.To = parsed.To
	}
	if len(config.Cc) == 0 {
		config.Cc = parsed.Cc
	}
	if len(config.Bcc) == 0 {
		config.Bcc = parsed.Bcc
	}
	if parsed.Subject != "" {
		config.Subject = parsed.Subject
	}

	if config.From == "" {
		return fmt.Errorf("template %s has no From header; provide --from", config.Template)
	}
	if err := validation.ValidateEmail(config.From); err != nil {
		return fmt.Errorf("invalid sender email in template: %w", err)
	}
	if len(config.To)+len(config.Cc)+len(config.Bcc) == 0 {
		return fmt.Errorf("template %s has no recipients; provide --to", config.Template)
	}
	for _, addr := range collectEnvelopeRecipients(config) {
		if err := validation.ValidateEmail(strings.TrimSpace(addr)); err != nil {
			return fmt.Errorf("invalid recipient email in template: %w", err)
		}
	}

	config.RawMessage = []byte(rendered)
	config.RawMessageID = parsed.MessageID
	return nil
}

// collectEnvelopeRecipients returns the full list of SMTP envelope (RCPT TO)
// recipients: To, then Cc, then Bcc, in that order.
func collectEnvelopeRecipients(config *Config) []string {
	recipients := make([]string, 0, len(config.To)+len(config.Cc)+len(config.Bcc))
	recipients = append(recipients, config.To...)
	recipients = append(recipients, config.Cc...)
	recipients = append(recipients, config.Bcc...)
	return recipients
}

var internetMessageIDPattern = regexp.MustCompile(`<[^<>\s@]+@[^<>\s@]+>`)

func extractInternetMessageID(serverResponse string) string {
	return internetMessageIDPattern.FindString(serverResponse)
}

// generateMessageID creates a unique message ID in the SMTP tool's historic
// "<timestamp>.smtptool@<host>" form.
func generateMessageID(host string) string {
	return mimebuilder.GenerateMessageID(host, "smtptool")
}
