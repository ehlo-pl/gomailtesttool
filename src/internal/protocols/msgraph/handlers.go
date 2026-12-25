package msgraph

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ehlo-pl/gomailtesttool/internal/common/email"
	"github.com/ehlo-pl/gomailtesttool/internal/common/export"
	"github.com/ehlo-pl/gomailtesttool/internal/common/logger"
	mimebuilder "github.com/ehlo-pl/gomailtesttool/internal/common/mime"
	"github.com/ehlo-pl/gomailtesttool/internal/common/quiet"
	"github.com/ehlo-pl/gomailtesttool/internal/common/send"
	tmpl "github.com/ehlo-pl/gomailtesttool/internal/common/template"
	"github.com/ehlo-pl/gomailtesttool/internal/common/timeslot"
	abstractions "github.com/microsoft/kiota-abstractions-go"
	nethttplibrary "github.com/microsoft/kiota-http-go"
	msgraphsdk "github.com/microsoftgraph/msgraph-sdk-go"
	"github.com/microsoftgraph/msgraph-sdk-go/models"
	"github.com/microsoftgraph/msgraph-sdk-go/models/odataerrors"
	"github.com/microsoftgraph/msgraph-sdk-go/users"
)

// Status constants
const (
	StatusSuccess = "Success"
	StatusError   = "Error"
)

func listEvents(ctx context.Context, client *msgraphsdk.GraphServiceClient, mailbox string, count int, config *Config, logger logger.Logger) (retErr error) {
	rlog := newResultLog(logger, ActionGetEvents)
	defer func() { rlog.Fail(retErr, mailbox) }()
	// Configure request to get top N events
	requestConfig := &users.ItemEventsRequestBuilderGetRequestConfiguration{
		QueryParameters: &users.ItemEventsRequestBuilderGetQueryParameters{
			Top: Int32Ptr(int32(count)),
		},
	}

	logVerbose(config.VerboseMode, "Calling Graph API: GET /users/%s/events?$top=%d", mailbox, count)

	// Execute API call with retry logic
	var getValueFunc func() []models.Eventable
	err := retryWithBackoff(ctx, config.MaxRetries, config.RetryDelay, func() error {
		apiResult, apiErr := client.Users().ByUserId(mailbox).Events().Get(ctx, requestConfig)
		if apiErr == nil {
			getValueFunc = apiResult.GetValue
		}
		return apiErr
	})

	if err != nil {
		// Enrich error with rate limit and service error details
		enrichedErr := enrichGraphAPIError(err, logger, "listEvents")
		return fmt.Errorf("error fetching calendar for %s: %w", mailbox, enrichedErr)
	}

	events := getValueFunc()
	eventCount := len(events)

	logVerbose(config.VerboseMode, "API response received: %d events", eventCount)

	if config.OutputFormat == "json" {
		printDataJSON(formatEventsOutput(events))
	} else {
		fmt.Printf("Upcoming events for %s:\n", mailbox)

		if eventCount == 0 {
			fmt.Println("No events found.")
		} else {
			for _, event := range events {
				subject := "N/A"
				if event.GetSubject() != nil {
					subject = *event.GetSubject()
				}

				id := "N/A"
				if event.GetId() != nil {
					id = *event.GetId()
				}

				fmt.Printf("- %s (ID: %s)\n", subject, id)
				evStart, evEnd := "", ""
				if t, err := parseGraphDateTime(event.GetStart()); err == nil {
					evStart = t.Format(time.RFC3339)
				}
				if t, err := parseGraphDateTime(event.GetEnd()); err == nil {
					evEnd = t.Format(time.RFC3339)
				}
				quiet.Row(evStart, evEnd, subject, id)
			}
			// Log summary entry after all events
			fmt.Printf("\nTotal events retrieved: %d\n", eventCount)
		}
	}

	// Always write to CSV logger regardless of output format
	if logger != nil {
		if eventCount == 0 {
			rlog.Write(ActionGetEvents, StatusSuccess, mailbox, "No events found (0 events)", "N/A")
		} else {
			for _, event := range events {
				subject := "N/A"
				if event.GetSubject() != nil {
					subject = *event.GetSubject()
				}
				id := "N/A"
				if event.GetId() != nil {
					id = *event.GetId()
				}
				rlog.Write(ActionGetEvents, StatusSuccess, mailbox, subject, id)
			}
			rlog.Write(ActionGetEvents, StatusSuccess, mailbox, fmt.Sprintf("Retrieved %d event(s)", eventCount), "SUMMARY")
		}
	}

	return nil
}

// resolveTemplate renders --template (if set) and applies it to the config.
// HTML mode (non-.eml extension) fills BodyHTML with the rendered content;
// EML mode parses the rendered message and maps its recognised fields onto
// the config consumed by the Graph send API: recipients fall back to the EML
// headers where flags were not provided, subject and bodies come from the
// EML. The From header is ignored (Graph always sends as --mailbox) and any
// unmapped headers are reported in verbose mode.
func resolveTemplate(config *Config) error {
	if config.Template == "" {
		return nil
	}

	vars, err := tmpl.ParseVars(config.TemplateVars)
	if err != nil {
		return fmt.Errorf("invalid --template-vars: %w", err)
	}
	rendered, err := tmpl.Render(config.Template, vars)
	if err != nil {
		return err
	}

	if !tmpl.IsEML(config.Template) {
		config.BodyHTML = rendered
		return nil
	}

	parsed, err := tmpl.ParseEML(rendered)
	if err != nil {
		return fmt.Errorf("template %s: %w", config.Template, err)
	}
	if parsed.TextBody == "" && parsed.HTMLBody == "" {
		return fmt.Errorf("template %s has no text or HTML body", config.Template)
	}
	if len(config.To) == 0 {
		config.To = stringSlice(parsed.To)
	}
	if len(config.Cc) == 0 {
		config.Cc = stringSlice(parsed.Cc)
	}
	if len(config.Bcc) == 0 {
		config.Bcc = stringSlice(parsed.Bcc)
	}
	if parsed.Subject != "" {
		config.Subject = parsed.Subject
	}
	config.Body = parsed.TextBody
	config.BodyHTML = parsed.HTMLBody

	if parsed.From != "" && !strings.EqualFold(parsed.From, config.Mailbox) {
		logVerbose(config.VerboseMode, "Template From header %s is ignored; Graph sends as %s", parsed.From, config.Mailbox)
	}
	if len(parsed.UnmappedHeaders) > 0 {
		logVerbose(config.VerboseMode, "Template headers not mapped to the Graph API: %s", strings.Join(parsed.UnmappedHeaders, ", "))
	}
	return nil
}

// buildMessage assembles a Graph Message (subject, importance, body, recipients,
// attachments, custom headers) shared by the send and draft paths. Attachment and
// header errors are logged and skipped rather than aborting, matching the tool's
// lenient send behaviour.
func buildMessage(to, cc, bcc []string, subject, textContent, htmlContent string, attachmentPaths []string, config *Config) (models.Messageable, error) {
	message := models.NewMessage()

	// Set Subject
	message.SetSubject(&subject)

	// Set Importance (high/normal/low); defaults to normal
	if importance, err := models.ParseImportance(config.Priority); err == nil && importance != nil {
		imp := importance.(*models.Importance)
		message.SetImportance(imp)
		logVerbose(config.VerboseMode, "Email importance: %s", config.Priority)
	}

	// Set body - prefer HTML if provided, otherwise use text
	body := models.NewItemBody()
	if htmlContent != "" {
		body.SetContent(&htmlContent)
		contentType := models.HTML_BODYTYPE
		body.SetContentType(&contentType)
		logVerbose(config.VerboseMode, "Email body type: HTML")
	} else {
		body.SetContent(&textContent)
		contentType := models.TEXT_BODYTYPE
		body.SetContentType(&contentType)
		logVerbose(config.VerboseMode, "Email body type: Text")
	}
	message.SetBody(body)

	// Add Recipients
	if len(to) > 0 {
		message.SetToRecipients(createRecipients(to))
	}
	if len(cc) > 0 {
		message.SetCcRecipients(createRecipients(cc))
	}
	if len(bcc) > 0 {
		message.SetBccRecipients(createRecipients(bcc))
	}

	// Add Attachments (regular + inline)
	if len(attachmentPaths) > 0 || len(config.InlineAttachmentFiles) > 0 {
		fileAttachments, err := createFileAttachments(attachmentPaths, config.InlineAttachmentFiles, config)
		if err != nil {
			log.Printf("Error creating attachments: %v", err)
		} else if len(fileAttachments) > 0 {
			message.SetAttachments(fileAttachments)
			logVerbose(config.VerboseMode, "Attachments added: %d file(s)", len(fileAttachments))
		}
	}

	// Add custom headers
	if len(config.Headers) > 0 {
		if headers, err := email.ParseHeaders(config.Headers); err != nil {
			log.Printf("Error parsing custom headers: %v", err)
		} else if len(headers) > 0 {
			msgHeaders := make([]models.InternetMessageHeaderable, 0, len(headers))
			for _, h := range headers {
				header := models.NewInternetMessageHeader()
				name, value := h.Name, h.Value
				header.SetName(&name)
				header.SetValue(&value)
				msgHeaders = append(msgHeaders, header)
			}
			message.SetInternetMessageHeaders(msgHeaders)
			logVerbose(config.VerboseMode, "Custom headers added: %d", len(msgHeaders))
		}
	}

	if config.MessageID != "" || config.MessageIDSuffix != "" {
		messageID, err := mimebuilder.ResolveMessageID(config.MessageID, config.MessageIDSuffix, mimebuilder.GenerateMessageID("", "msgraphtool"))
		if err != nil {
			return nil, err
		}
		header := models.NewInternetMessageHeader()
		name, value := "X-Message-ID", "<"+messageID+">"
		header.SetName(&name)
		header.SetValue(&value)
		message.SetInternetMessageHeaders(append(message.GetInternetMessageHeaders(), header))
	}

	return message, nil
}

// buildMIMERequestFromBytes builds the base64 MIME POST /users/{mailbox}/sendMail request.
func buildMIMERequestFromBytes(adapter abstractions.RequestAdapter, senderMailbox string, message []byte) (*abstractions.RequestInformation, error) {
	request, err := newSendMailRequest(adapter, senderMailbox)
	if err != nil {
		return nil, err
	}
	request.Headers.Add("Content-Type", "text/plain")
	request.Content = []byte(base64.StdEncoding.EncodeToString(message))
	return request, nil
}

// sendMailErrors makes the SDK decode the error code and message of a refused
// request.
var sendMailErrors = abstractions.ErrorMappings{"XXX": odataerrors.CreateODataErrorFromDiscriminatorValue}

// newSendMailRequest returns a POST /users/{mailbox}/sendMail request without content.
func newSendMailRequest(adapter abstractions.RequestAdapter, senderMailbox string) (*abstractions.RequestInformation, error) {
	endpoint := strings.TrimRight(adapter.GetBaseUrl(), "/") + "/users/" + url.PathEscape(senderMailbox) + "/sendMail"
	requestURL, err := url.Parse(endpoint)
	if err != nil {
		return nil, fmt.Errorf("invalid Graph sendMail URL: %w", err)
	}
	request := abstractions.NewRequestInformation()
	request.Method = abstractions.POST
	request.SetUri(*requestURL)
	return request, nil
}

func newSendMailBody(message models.Messageable, saveToSent bool) *users.ItemSendMailPostRequestBody {
	body := users.NewItemSendMailPostRequestBody()
	body.SetMessage(message)
	body.SetSaveToSentItems(&saveToSent)
	return body
}

// SendEmail sends an email via the Microsoft Graph API.
// Returns a non-nil error if the send fails; logging to CSV and console occurs regardless.
func SendEmail(ctx context.Context, client *msgraphsdk.GraphServiceClient, senderMailbox string, to, cc, bcc []string, subject, textContent, htmlContent string, attachmentPaths []string, config *Config, logger logger.Logger) (retErr error) {
	rlog := newResultLog(logger, ActionSendMail)
	defer func() { rlog.Fail(retErr, senderMailbox) }()
	prepared := config.Prepared
	if prepared == nil {
		cfg := *config
		cfg.Mailbox, cfg.To, cfg.Cc, cfg.Bcc = senderMailbox, to, cc, bcc
		cfg.Subject, cfg.Body, cfg.BodyHTML, cfg.AttachmentFiles = subject, textContent, htmlContent, attachmentPaths
		var err error
		if prepared, err = BuildQueued(&cfg); err != nil {
			return err
		}
	}
	request, err := newStoredRequest(client.GetAdapter(), senderMailbox, prepared.Raw)
	if err != nil {
		return err
	}
	// Not a response handler: with one, the SDK would skip its check for HTTP
	// errors and a refused message would look like a sent one.
	responseOption := nethttplibrary.NewHeadersInspectionOptions()
	responseOption.InspectResponseHeaders = true
	request.AddRequestOptions([]abstractions.RequestOption{responseOption})
	if config.QueueTakesOver {
		request.AddRequestOptions([]abstractions.RequestOption{leaveThrottlingToQueue})
	}

	logVerbose(config.VerboseMode, "Calling Graph API: POST /users/%s/sendMail", senderMailbox)
	if config.MIMEBase64 != "" {
		logVerbose(config.VerboseMode, "Sending complete MIME message from %s", config.MIMEBase64)
	} else {
		logVerbose(config.VerboseMode, "Email details - To: %v, CC: %v, BCC: %v", to, cc, bcc)
	}
	err = client.GetAdapter().SendNoContent(ctx, request, sendMailErrors)

	status := StatusSuccess
	attachmentCount := len(attachmentPaths) + len(config.InlineAttachmentFiles)
	var returnErr error
	if err != nil {
		// Enrich error with rate limit and service error details
		enrichedErr := send.WithVerdict(enrichGraphAPIError(err, logger, "sendEmail"), graphVerdict(err))
		log.Printf("Error sending mail: %v", enrichedErr)
		status = fmt.Sprintf("%s: %v", StatusError, enrichedErr)
		returnErr = enrichedErr
	} else {
		logVerbose(config.VerboseMode, "Email sent successfully via Graph API")
		fmt.Printf("Email sent successfully from %s.\n", senderMailbox)
		if config.MIMEBase64 == "" {
			fmt.Printf("To: %v\n", to)
			fmt.Printf("Cc: %v\n", cc)
			fmt.Printf("Bcc: %v\n", bcc)
			fmt.Printf("Subject: %s\n", subject)
		} else {
			fmt.Println("Message format: base64 MIME")
		}
		if sentMessageID := extractSendMailMessageID(responseHeaders(responseOption.GetResponseHeaders())); sentMessageID != "" {
			fmt.Printf("Message ID: %s\n", sentMessageID)
		}
		if config.MIMEBase64 != "" {
			fmt.Println("Body Type: MIME")
		} else if htmlContent != "" {
			fmt.Println("Body Type: HTML")
		} else {
			fmt.Println("Body Type: Text")
		}
		if attachmentCount > 0 {
			fmt.Printf("Attachments: %d file(s)\n", attachmentCount)
		}
	}

	// Write to CSV
	if logger != nil {
		toStr := strings.Join(to, "; ")
		ccStr := strings.Join(cc, "; ")
		bccStr := strings.Join(bcc, "; ")
		bodyType := "Text"
		if config.MIMEBase64 != "" {
			bodyType = "MIME"
		} else if htmlContent != "" {
			bodyType = "HTML"
		}
		logSubject := subject
		if config.MIMEBase64 != "" {
			logSubject = "MIME message"
		}
		rlog.Write(ActionSendMail, status, senderMailbox, toStr, ccStr, bccStr, logSubject, bodyType, fmt.Sprintf("%d", attachmentCount))
	}

	return returnErr
}

func responseHeaders(headers *abstractions.ResponseHeaders) http.Header {
	out := http.Header{}
	for _, key := range headers.ListKeys() {
		for _, value := range headers.Get(key) {
			out.Add(key, value)
		}
	}
	return out
}

func extractSendMailMessageID(headers http.Header) string {
	if headers == nil {
		return ""
	}

	headerCandidates := []string{"Message-ID", "Message-Id", "Internet-Message-ID", "Internet-Message-Id"}
	for _, key := range headerCandidates {
		if value := strings.TrimSpace(headers.Get(key)); value != "" {
			return value
		}
	}

	return ""
}

// SaveDraft builds the same message as SendEmail but POSTs it to
// /users/{id}/messages, which stores it in the mailbox's Drafts folder without
// sending. Requires the Mail.ReadWrite permission (Mail.Send alone is not enough).
// Returns a non-nil error if the request fails; logging to CSV and console occurs regardless.
func SaveDraft(ctx context.Context, client *msgraphsdk.GraphServiceClient, senderMailbox string, to, cc, bcc []string, subject, textContent, htmlContent string, attachmentPaths []string, config *Config, logger logger.Logger) (retErr error) {
	rlog := newResultLog(logger, ActionSaveDraft)
	defer func() { rlog.Fail(retErr, senderMailbox) }()
	message, err := buildMessage(to, cc, bcc, subject, textContent, htmlContent, attachmentPaths, config)
	if err != nil {
		return fmt.Errorf("invalid Message-ID: %w", err)
	}

	logVerbose(config.VerboseMode, "Calling Graph API: POST /users/%s/messages", senderMailbox)
	logVerbose(config.VerboseMode, "Draft details - To: %v, CC: %v, BCC: %v", to, cc, bcc)
	created, err := client.Users().ByUserId(senderMailbox).Messages().Post(ctx, message, nil)

	status := StatusSuccess
	attachmentCount := len(attachmentPaths) + len(config.InlineAttachmentFiles)
	var returnErr error
	if err != nil {
		enrichedErr := enrichGraphAPIError(err, logger, "saveDraft")
		log.Printf("Error saving draft: %v", enrichedErr)
		status = fmt.Sprintf("%s: %v", StatusError, enrichedErr)
		returnErr = enrichedErr
	} else {
		logVerbose(config.VerboseMode, "Draft saved successfully via Graph API")
		fmt.Printf("Draft saved successfully in %s.\n", senderMailbox)
		if created != nil && created.GetId() != nil {
			fmt.Printf("Message ID: %s\n", *created.GetId())
		}
		fmt.Printf("To: %v\n", to)
		fmt.Printf("Cc: %v\n", cc)
		fmt.Printf("Bcc: %v\n", bcc)
		fmt.Printf("Subject: %s\n", subject)
		if htmlContent != "" {
			fmt.Println("Body Type: HTML")
		} else {
			fmt.Println("Body Type: Text")
		}
		if attachmentCount > 0 {
			fmt.Printf("Attachments: %d file(s)\n", attachmentCount)
		}
	}

	// Write to CSV
	if logger != nil {
		toStr := strings.Join(to, "; ")
		ccStr := strings.Join(cc, "; ")
		bccStr := strings.Join(bcc, "; ")
		bodyType := "Text"
		if htmlContent != "" {
			bodyType = "HTML"
		}
		rlog.Write(ActionSaveDraft, status, senderMailbox, toStr, ccStr, bccStr, subject, bodyType, fmt.Sprintf("%d", attachmentCount))
	}

	return returnErr
}

func createInvite(ctx context.Context, client *msgraphsdk.GraphServiceClient, mailbox, subject, startTimeStr, endTimeStr string, config *Config, logger logger.Logger) error {
	rlog := newResultLog(logger, ActionSendInvite)
	event := models.NewEvent()
	event.SetSubject(&subject)

	// Parse start time, default to now if not provided
	var startTime time.Time
	var err error
	if startTimeStr == "" {
		startTime = time.Now()
	} else {
		startTime, err = parseFlexibleTime(startTimeStr)
		if err != nil {
			log.Printf("Error parsing start time: %v. Using current time instead.", err)
			startTime = time.Now()
		}
	}

	// Parse end time, default to 1 hour after start if not provided
	var endTime time.Time
	if endTimeStr == "" {
		endTime = startTime.Add(1 * time.Hour)
	} else {
		endTime, err = parseFlexibleTime(endTimeStr)
		if err != nil {
			log.Printf("Error parsing end time: %v. Using start + 1 hour instead.", err)
			endTime = startTime.Add(1 * time.Hour)
		}
	}

	// Timezone Graph interprets the start/end wall-clock values in. The
	// dateTime is emitted WITHOUT an offset so the numbers are taken as-is in
	// this zone ("relabel, don't convert"). Defaults to UTC for back-compat.
	timezone := config.Timezone
	if timezone == "" {
		timezone = "UTC"
	}
	const graphWallClock = "2006-01-02T15:04:05"

	// Set start time
	startDateTime := models.NewDateTimeTimeZone()
	startTimeFormatted := startTime.Format(graphWallClock)
	startDateTime.SetDateTime(&startTimeFormatted)
	startDateTime.SetTimeZone(&timezone)
	event.SetStart(startDateTime)

	// Set end time
	endDateTime := models.NewDateTimeTimeZone()
	endTimeFormatted := endTime.Format(graphWallClock)
	endDateTime.SetDateTime(&endTimeFormatted)
	endDateTime.SetTimeZone(&timezone)
	event.SetEnd(endDateTime)

	// Attendees. Graph events only support required/optional/resource, and
	// cannot hide attendees, so --bcc is mapped to optional (informational).
	var attendees []models.Attendeeable
	attendees = append(attendees, createAttendees(config.To, models.REQUIRED_ATTENDEETYPE)...)
	attendees = append(attendees, createAttendees(config.Cc, models.OPTIONAL_ATTENDEETYPE)...)
	attendees = append(attendees, createAttendees(config.Bcc, models.OPTIONAL_ATTENDEETYPE)...)
	if len(attendees) > 0 {
		event.SetAttendees(attendees)
	}
	if len(config.Bcc) > 0 {
		fmt.Println("Note: --bcc recipients are added as informational (optional) attendees and ARE visible; calendar invites cannot hide attendees.")
	}

	// Create the event
	logVerbose(config.VerboseMode, "Calling Graph API: POST /users/%s/events", mailbox)
	logVerbose(config.VerboseMode, "Calendar invite - Subject: %s, Start: %s, End: %s", subject, startTime.Format(time.RFC3339), endTime.Format(time.RFC3339))
	createdEvent, err := client.Users().ByUserId(mailbox).Events().Post(ctx, event, nil)

	var returnErr error
	status := StatusSuccess
	eventID := "N/A"
	if err != nil {
		// Enrich error with rate limit and service error details
		enrichedErr := enrichGraphAPIError(err, logger, "createInvite")
		log.Printf("Error creating invite: %v", enrichedErr)
		returnErr = fmt.Errorf("error creating invite: %w", enrichedErr)
		status = fmt.Sprintf("%s: %v", StatusError, enrichedErr)
	} else {
		if createdEvent.GetId() != nil {
			eventID = *createdEvent.GetId()
		}
		logVerbose(config.VerboseMode, "Calendar event created successfully via Graph API")
		logVerbose(config.VerboseMode, "Event ID: %s", eventID)
		fmt.Printf("Calendar invitation created in mailbox: %s\n", mailbox)
		fmt.Printf("Subject: %s\n", subject)
		if len(config.To) > 0 {
			fmt.Printf("To (required): %s\n", strings.Join(config.To, ", "))
		}
		if len(config.Cc) > 0 {
			fmt.Printf("Cc (optional): %s\n", strings.Join(config.Cc, ", "))
		}
		if len(config.Bcc) > 0 {
			fmt.Printf("Bcc (informational): %s\n", strings.Join(config.Bcc, ", "))
		}
		fmt.Printf("Start: %s %s\n", startTime.Format(graphWallClock), timezone)
		fmt.Printf("End: %s %s\n", endTime.Format(graphWallClock), timezone)
		fmt.Printf("Event ID: %s\n", eventID)
	}

	// Write to CSV
	if logger != nil {
		rlog.Write(ActionSendInvite, status, mailbox, subject, startTime.Format(time.RFC3339), endTime.Format(time.RFC3339), eventID)
	}
	return returnErr
}

func listMailFolders(ctx context.Context, client *msgraphsdk.GraphServiceClient, mailbox string, config *Config, csvLogger logger.Logger) (retErr error) {
	rlog := newResultLog(csvLogger, ActionListFolders)
	defer func() { rlog.Fail(retErr, mailbox) }()
	requestConfig := &users.ItemMailFoldersRequestBuilderGetRequestConfiguration{
		QueryParameters: &users.ItemMailFoldersRequestBuilderGetQueryParameters{
			Select: []string{"displayName", "totalItemCount", "unreadItemCount", "childFolderCount"},
		},
	}

	logVerbose(config.VerboseMode, "Calling Graph API: GET /users/%s/mailFolders", mailbox)

	var getValueFunc func() []models.MailFolderable
	err := retryWithBackoff(ctx, config.MaxRetries, config.RetryDelay, func() error {
		result, apiErr := client.Users().ByUserId(mailbox).MailFolders().Get(ctx, requestConfig)
		if apiErr == nil {
			getValueFunc = result.GetValue
		}
		return apiErr
	})
	if err != nil {
		enrichedErr := enrichGraphAPIError(err, csvLogger, "listfolders")
		return fmt.Errorf("error listing folders for %s: %w", mailbox, enrichedErr)
	}

	folders := getValueFunc()

	if config.OutputFormat == "json" {
		type folderJSON struct {
			Name         string `json:"displayName"`
			TotalItems   int32  `json:"totalItemCount"`
			UnreadItems  int32  `json:"unreadItemCount"`
			ChildFolders int32  `json:"childFolderCount"`
		}
		out := make([]folderJSON, 0, len(folders))
		for _, f := range folders {
			out = append(out, folderJSON{
				Name:         derefOr(f.GetDisplayName(), ""),
				TotalItems:   derefInt32(f.GetTotalItemCount()),
				UnreadItems:  derefInt32(f.GetUnreadItemCount()),
				ChildFolders: derefInt32(f.GetChildFolderCount()),
			})
		}
		printDataJSON(out)
	} else {
		fmt.Printf("Mail folders for %s (%d):\n\n", mailbox, len(folders))
		for i, f := range folders {
			quiet.Row(derefOr(f.GetDisplayName(), ""), fmt.Sprintf("%d", derefInt32(f.GetTotalItemCount())), fmt.Sprintf("%d", derefInt32(f.GetUnreadItemCount())))
			fmt.Printf("%d. %s  (total: %d, unread: %d, child folders: %d)\n",
				i+1,
				derefOr(f.GetDisplayName(), ""),
				derefInt32(f.GetTotalItemCount()),
				derefInt32(f.GetUnreadItemCount()),
				derefInt32(f.GetChildFolderCount()),
			)
		}
	}

	if csvLogger != nil {
		if len(folders) == 0 {
			rlog.Write(ActionListFolders, StatusSuccess, mailbox, "No folders found", "0", "0", "0", "")
		}
		for _, f := range folders {
			rlog.Write(
				ActionListFolders, StatusSuccess, mailbox,
				derefOr(f.GetDisplayName(), ""),
				fmt.Sprintf("%d", derefInt32(f.GetTotalItemCount())),
				fmt.Sprintf("%d", derefInt32(f.GetUnreadItemCount())),
				fmt.Sprintf("%d", derefInt32(f.GetChildFolderCount())),
				"",
			)
		}
	}

	return nil
}

func listMailInFolder(ctx context.Context, client *msgraphsdk.GraphServiceClient, mailbox string, folder string, count int, config *Config, csvLogger logger.Logger) (retErr error) {
	rlog := newResultLog(csvLogger, ActionListMail)
	defer func() { rlog.Fail(retErr, mailbox, folder) }()
	requestConfig := &users.ItemMailFoldersItemMessagesRequestBuilderGetRequestConfiguration{
		QueryParameters: &users.ItemMailFoldersItemMessagesRequestBuilderGetQueryParameters{
			Top:     Int32Ptr(int32(count)),
			Orderby: []string{"receivedDateTime DESC"},
			Select:  []string{"subject", "receivedDateTime", "from", "toRecipients", "internetMessageId"},
		},
	}

	logVerbose(config.VerboseMode, "Calling Graph API: GET /users/%s/mailFolders/%s/messages?$top=%d", mailbox, folder, count)

	var getValueFunc func() []models.Messageable
	err := retryWithBackoff(ctx, config.MaxRetries, config.RetryDelay, func() error {
		result, apiErr := client.Users().ByUserId(mailbox).MailFolders().ByMailFolderId(folder).Messages().Get(ctx, requestConfig)
		if apiErr == nil {
			getValueFunc = result.GetValue
		}
		return apiErr
	})
	if err != nil {
		enrichedErr := enrichGraphAPIError(err, csvLogger, "listmail")
		return fmt.Errorf("error listing mail in folder %q for %s: %w", folder, mailbox, enrichedErr)
	}

	messages := getValueFunc()
	messageCount := len(messages)

	if config.OutputFormat == "json" {
		printDataJSON(formatMessagesOutput(messages))
	} else {
		fmt.Printf("Messages in %q for %s (%d):\n\n", folder, mailbox, messageCount)
		if messageCount == 0 {
			fmt.Println("No messages found.")
		}
		for i, msg := range messages {
			sender := "N/A"
			if msg.GetFrom() != nil && msg.GetFrom().GetEmailAddress() != nil && msg.GetFrom().GetEmailAddress().GetAddress() != nil {
				sender = *msg.GetFrom().GetEmailAddress().GetAddress()
			}
			recipient := "N/A"
			if recipients := msg.GetToRecipients(); len(recipients) > 0 {
				if recipients[0].GetEmailAddress() != nil && recipients[0].GetEmailAddress().GetAddress() != nil {
					recipient = *recipients[0].GetEmailAddress().GetAddress()
				}
			}
			subject := derefOr(msg.GetSubject(), "N/A")
			receivedDate := "N/A"
			if msg.GetReceivedDateTime() != nil {
				receivedDate = msg.GetReceivedDateTime().Format("2006-01-02 15:04:05")
			}
			internetMessageID := derefOr(msg.GetInternetMessageId(), "N/A")
			fmt.Printf("%d. Subject: %s\n   From: %s\n   To: %s\n   Received: %s\n   Message-ID: %s\n\n", i+1, subject, sender, recipient, receivedDate, internetMessageID)
			quiet.Row(derefOr(msg.GetId(), ""), receivedDate, sender, subject, internetMessageID)
		}
	}

	if csvLogger != nil {
		if messageCount == 0 {
			rlog.Write(ActionListMail, StatusSuccess, mailbox, folder, "No messages found", "N/A", "N/A", "N/A", "N/A")
		}
		for _, msg := range messages {
			sender := "N/A"
			if msg.GetFrom() != nil && msg.GetFrom().GetEmailAddress() != nil && msg.GetFrom().GetEmailAddress().GetAddress() != nil {
				sender = *msg.GetFrom().GetEmailAddress().GetAddress()
			}
			recipient := "N/A"
			if recipients := msg.GetToRecipients(); len(recipients) > 0 {
				if recipients[0].GetEmailAddress() != nil && recipients[0].GetEmailAddress().GetAddress() != nil {
					recipient = *recipients[0].GetEmailAddress().GetAddress()
				}
			}
			subject := derefOr(msg.GetSubject(), "N/A")
			receivedDate := "N/A"
			if msg.GetReceivedDateTime() != nil {
				receivedDate = msg.GetReceivedDateTime().Format("2006-01-02 15:04:05")
			}
			internetMessageID := derefOr(msg.GetInternetMessageId(), "N/A")
			rlog.Write(ActionListMail, StatusSuccess, mailbox, folder, subject, sender, recipient, receivedDate, internetMessageID)
		}
	}

	return nil
}

// getSchedule retrieves a recipient's merged availability view over a time
// window (default: the next 24 hours) via the Graph getSchedule API. It honors
// --start/--end and mirrors the EWS getschedule output: a digit-per-interval
// availability string with a legend.
func getSchedule(ctx context.Context, client *msgraphsdk.GraphServiceClient, mailbox string, recipient string, config *Config, logger logger.Logger) (retErr error) {
	rlog := newResultLog(logger, ActionGetSchedule)
	defer func() { rlog.Fail(retErr, mailbox, recipient) }()
	// Resolve the time window: now → +24h by default, overridable via --start/--end.
	windowStart := time.Now().UTC()
	if config.StartTime != "" {
		t, err := parseFlexibleTime(config.StartTime)
		if err != nil {
			return fmt.Errorf("invalid start time: %w", err)
		}
		windowStart = t.UTC()
	}
	windowEnd := windowStart.Add(24 * time.Hour)
	if config.EndTime != "" {
		t, err := parseFlexibleTime(config.EndTime)
		if err != nil {
			return fmt.Errorf("invalid end time: %w", err)
		}
		windowEnd = t.UTC()
	}
	if !windowEnd.After(windowStart) {
		return fmt.Errorf("end time must be after start time")
	}
	windowStartStr := windowStart.Format(time.RFC3339)
	windowEndStr := windowEnd.Format(time.RFC3339)

	logVerbose(config.VerboseMode, "Checking availability for %s between %s and %s", recipient, windowStartStr, windowEndStr)

	var scheduleInfo []models.ScheduleInformationable
	var err error
	if config.Method == MethodGet {
		scheduleInfo, err = getScheduleViaGet(ctx, client, recipient, windowStart, windowEnd, config)
	} else {
		scheduleInfo, err = getScheduleViaPost(ctx, client, mailbox, recipient, windowStartStr, windowEndStr, config)
	}

	if err != nil {
		// Enrich error with rate limit and service error details
		enrichedErr := enrichGraphAPIError(err, logger, "getSchedule")
		csvRow := []string{ActionGetSchedule, fmt.Sprintf("Error: %v", enrichedErr), mailbox, recipient, windowStartStr, "N/A"}
		if logger != nil {
			rlog.Write(csvRow...)
		}
		return fmt.Errorf("error checking availability for %s: %w", recipient, enrichedErr)
	}

	logVerbose(config.VerboseMode, "API response received: %d schedule(s)", len(scheduleInfo))

	// Parse availability view
	if len(scheduleInfo) == 0 {
		errMsg := "no schedule information returned"
		csvRow := []string{ActionGetSchedule, fmt.Sprintf("Error: %s", errMsg), mailbox, recipient, windowStartStr, "N/A"}
		if logger != nil {
			rlog.Write(csvRow...)
		}
		return fmt.Errorf("no schedule information returned")
	}

	// Get availability view from first schedule
	info := scheduleInfo[0]
	if err := scheduleError(info); err != nil {
		if logger != nil {
			rlog.Write(ActionGetSchedule, fmt.Sprintf("Error: %v", err), mailbox, recipient, windowStartStr, "N/A")
		}
		return fmt.Errorf("error checking availability for %s: %w", recipient, err)
	}
	availabilityView := ""
	if info.GetAvailabilityView() != nil {
		availabilityView = *info.GetAvailabilityView()
	}

	if availabilityView == "" {
		errMsg := "empty availability view returned"
		csvRow := []string{ActionGetSchedule, fmt.Sprintf("Error: %s", errMsg), mailbox, recipient, windowStartStr, "N/A"}
		if logger != nil {
			rlog.Write(csvRow...)
		}
		return fmt.Errorf("empty availability view returned")
	}

	// Interpret the first interval's status.
	firstSlot := interpretAvailability(availabilityView)

	if config.OutputFormat == "json" {
		printDataJSON(formatScheduleOutput(scheduleInfo))
	} else {
		// Display results
		fmt.Printf("Availability Check Results:\n")
		fmt.Printf("━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━\n")
		fmt.Printf("Organizer:     %s\n", mailbox)
		fmt.Printf("Recipient:     %s\n", recipient)
		fmt.Printf("Window:        %s — %s (UTC)\n", windowStartStr, windowEndStr)
		switch config.ViewType {
		case ViewList:
			fmt.Printf("Slots (per hour):\n")
			for _, e := range availabilityList(availabilityView, windowStart, time.Hour) {
				fmt.Printf("  %s  %s=%s\n", e.Start.Format("2006-01-02 15:04 MST"), e.Code, e.Status)
				quiet.Row(e.Start.Format(time.RFC3339), e.Start.Add(time.Hour).Format(time.RFC3339), e.Status)
			}
		case ViewBusy:
			busyItems := 0
			fmt.Printf("Busy items:\n")
			for _, item := range info.GetScheduleItems() {
				if st := item.GetStatus(); st != nil && *st == models.FREE_FREEBUSYSTATUS {
					continue
				}
				status := "busy"
				if st := item.GetStatus(); st != nil {
					status = st.String()
				}
				start, err1 := parseGraphDateTime(item.GetStart())
				end, err2 := parseGraphDateTime(item.GetEnd())
				if err1 != nil || err2 != nil {
					continue
				}
				busyItems++
				fmt.Printf("  %s — %s  %s\n", start.Format("2006-01-02 15:04"), end.Format("2006-01-02 15:04 MST"), status)
				quiet.Row(start.Format(time.RFC3339), end.Format(time.RFC3339), status)
			}
			if busyItems == 0 {
				fmt.Println("  (none)")
			}
		case ViewFree:
			fmt.Printf("Free slots:\n")
			slots := freeRangesFromView(availabilityView, windowStart, time.Hour)
			for _, s := range slots {
				fmt.Printf("  %s — %s\n", s.Start.Format("2006-01-02 15:04"), s.End.Format("2006-01-02 15:04 MST"))
				quiet.Row(s.Start.Format(time.RFC3339), s.End.Format(time.RFC3339), "Free")
			}
			if len(slots) == 0 {
				fmt.Println("  (none)")
			}
		default:
			quiet.Row(availabilityView, firstSlot)
			fmt.Printf("Merged view:   %s (one digit per hour)\n", availabilityView)
			fmt.Printf("First slot:    %s\n", firstSlot)
		}
		fmt.Printf("Legend:        0=Free 1=Tentative 2=Busy 3=Out of Office 4=Working Elsewhere\n")
		fmt.Printf("━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━\n\n")
	}

	logVerbose(config.VerboseMode, "Availability view: %s → %s", availabilityView, firstSlot)

	// Log to CSV
	if logger != nil {
		csvRow := []string{ActionGetSchedule, StatusSuccess, mailbox, recipient, windowStartStr, availabilityView}
		rlog.Write(csvRow...)
	}

	return nil
}

// scheduleError returns the reason why Graph could not read a calendar. It is
// part of a successful response; without it the person would look free.
func scheduleError(info models.ScheduleInformationable) error {
	e := info.GetError()
	if e == nil {
		return nil
	}
	return fmt.Errorf("%s: %s", derefOr(e.GetResponseCode(), "Error"), derefOr(e.GetMessage(), "no details"))
}

// getScheduleViaPost reads availability with POST /users/{id}/calendar/getSchedule.
func getScheduleViaPost(ctx context.Context, client *msgraphsdk.GraphServiceClient, mailbox, recipient, windowStartStr, windowEndStr string, config *Config) ([]models.ScheduleInformationable, error) {
	startTimeZone := models.NewDateTimeTimeZone()
	startTimeZone.SetDateTime(pointerTo(windowStartStr))
	startTimeZone.SetTimeZone(pointerTo("UTC"))

	endTimeZone := models.NewDateTimeTimeZone()
	endTimeZone.SetDateTime(pointerTo(windowEndStr))
	endTimeZone.SetTimeZone(pointerTo("UTC"))

	requestBody := users.NewItemCalendarGetSchedulePostRequestBody()
	requestBody.SetSchedules([]string{recipient})
	requestBody.SetStartTime(startTimeZone)
	requestBody.SetEndTime(endTimeZone)
	interval := int32(60) // 60-minute intervals (one digit per hour)
	requestBody.SetAvailabilityViewInterval(&interval)

	logVerbose(config.VerboseMode, "Calling Graph API: POST /users/%s/calendar/getSchedule", mailbox)

	var scheduleInfo []models.ScheduleInformationable
	err := retryWithBackoff(ctx, config.MaxRetries, config.RetryDelay, func() error {
		response, apiErr := client.Users().ByUserId(mailbox).Calendar().GetSchedule().Post(ctx, requestBody, nil)
		if apiErr == nil && response != nil {
			scheduleInfo = response.GetValue()
		}
		return apiErr
	})
	return scheduleInfo, err
}

// getScheduleViaGet reads availability with GET /users/{recipient}/calendarView
// and derives the availability view (one digit per hour) from the events.
func getScheduleViaGet(ctx context.Context, client *msgraphsdk.GraphServiceClient, recipient string, windowStart, windowEnd time.Time, config *Config) ([]models.ScheduleInformationable, error) {
	headers := abstractions.NewRequestHeaders()
	headers.Add("Prefer", `outlook.timezone="UTC"`)
	requestConfig := &users.ItemCalendarViewRequestBuilderGetRequestConfiguration{
		Headers: headers,
		QueryParameters: &users.ItemCalendarViewRequestBuilderGetQueryParameters{
			StartDateTime: pointerTo(windowStart.Format(time.RFC3339)),
			EndDateTime:   pointerTo(windowEnd.Format(time.RFC3339)),
			Select:        []string{"start", "end", "showAs"},
			Top:           Int32Ptr(1000),
		},
	}

	logVerbose(config.VerboseMode, "Calling Graph API: GET /users/%s/calendarView?startDateTime=%s&endDateTime=%s", recipient, windowStart.Format(time.RFC3339), windowEnd.Format(time.RFC3339))

	var events []models.Eventable
	err := retryWithBackoff(ctx, config.MaxRetries, config.RetryDelay, func() error {
		response, apiErr := client.Users().ByUserId(recipient).CalendarView().Get(ctx, requestConfig)
		if apiErr == nil && response != nil {
			events = response.GetValue()
		}
		return apiErr
	})
	if err != nil {
		return nil, err
	}

	var items []models.ScheduleItemable
	var busy []eventSlot
	for _, ev := range events {
		start, err1 := parseGraphDateTime(ev.GetStart())
		end, err2 := parseGraphDateTime(ev.GetEnd())
		if err1 != nil || err2 != nil {
			continue
		}
		status := models.BUSY_FREEBUSYSTATUS
		if st := ev.GetShowAs(); st != nil {
			status = *st
		}
		item := models.NewScheduleItem()
		item.SetStart(ev.GetStart())
		item.SetEnd(ev.GetEnd())
		item.SetStatus(&status)
		items = append(items, item)
		busy = append(busy, eventSlot{start: start, end: end, status: status})
	}

	info := models.NewScheduleInformation()
	info.SetScheduleId(&recipient)
	info.SetAvailabilityView(pointerTo(buildAvailabilityView(busy, windowStart, windowEnd, time.Hour)))
	info.SetScheduleItems(items)
	return []models.ScheduleInformationable{info}, nil
}

type eventSlot struct {
	start, end time.Time
	status     models.FreeBusyStatus
}

// availabilityCode maps a free/busy status to its availability-view digit and priority.
func availabilityCode(s models.FreeBusyStatus) (byte, int) {
	switch s {
	case models.FREE_FREEBUSYSTATUS:
		return '0', 0
	case models.WORKINGELSEWHERE_FREEBUSYSTATUS:
		return '4', 1
	case models.TENTATIVE_FREEBUSYSTATUS:
		return '1', 2
	case models.OOF_FREEBUSYSTATUS:
		return '3', 4
	default:
		return '2', 3
	}
}

// buildAvailabilityView builds a Graph-style availability view string with one digit per interval.
func buildAvailabilityView(events []eventSlot, windowStart, windowEnd time.Time, interval time.Duration) string {
	var view []byte
	for t := windowStart; t.Before(windowEnd); t = t.Add(interval) {
		slotEnd := t.Add(interval)
		code, prio := byte('0'), 0
		for _, e := range events {
			if e.start.Before(slotEnd) && e.end.After(t) {
				if c, p := availabilityCode(e.status); p > prio {
					code, prio = c, p
				}
			}
		}
		view = append(view, code)
	}
	return string(view)
}

type availabilityEntry struct {
	Start  time.Time
	Code   string
	Status string
}

// availabilityList expands an availability view into one entry per interval.
func availabilityList(view string, start time.Time, interval time.Duration) []availabilityEntry {
	entries := make([]availabilityEntry, 0, len(view))
	for i := 0; i < len(view); i++ {
		entries = append(entries, availabilityEntry{
			Start:  start.Add(time.Duration(i) * interval),
			Code:   string(view[i]),
			Status: interpretAvailability(view[i : i+1]),
		})
	}
	return entries
}

// freeRangesFromView merges consecutive free ('0') intervals into ranges.
func freeRangesFromView(view string, start time.Time, interval time.Duration) []timeslot.Interval {
	var out []timeslot.Interval
	for i := 0; i < len(view); i++ {
		if view[i] != '0' {
			continue
		}
		s := start.Add(time.Duration(i) * interval)
		e := s.Add(interval)
		if n := len(out); n > 0 && out[n-1].End.Equal(s) {
			out[n-1].End = e
		} else {
			out = append(out, timeslot.Interval{Start: s, End: e})
		}
	}
	return out
}

// findTimeSlot searches for free meeting slots of the configured duration in
// the recipient's calendar. It fetches the recipient's busy items via the
// getSchedule API over the whole window and computes free slots client-side
// (working hours 08:00-17:00 UTC, Monday-Friday).
func findTimeSlot(ctx context.Context, client *msgraphsdk.GraphServiceClient, mailbox string, recipient string, config *Config, logger logger.Logger) (retErr error) {
	rlog := newResultLog(logger, ActionFindTimeSlot)
	defer func() { rlog.Fail(retErr, mailbox, recipient) }()
	windowStart := time.Now().UTC()
	if config.StartTime != "" {
		t, err := parseFlexibleTime(config.StartTime)
		if err != nil {
			return fmt.Errorf("invalid start time: %w", err)
		}
		windowStart = t.UTC()
	}
	windowEnd := timeslot.AddWorkingDays(windowStart, 5)
	if config.EndTime != "" {
		t, err := parseFlexibleTime(config.EndTime)
		if err != nil {
			return fmt.Errorf("invalid end time: %w", err)
		}
		windowEnd = t.UTC()
	}
	if !windowEnd.After(windowStart) {
		return fmt.Errorf("end time must be after start time")
	}

	logVerbose(config.VerboseMode, "Searching %d-minute slots for %s between %s and %s",
		config.Duration, recipient, windowStart.Format(time.RFC3339), windowEnd.Format(time.RFC3339))

	var scheduleInfo []models.ScheduleInformationable
	var err error
	if config.Method == MethodGet {
		scheduleInfo, err = getScheduleViaGet(ctx, client, recipient, windowStart, windowEnd, config)
	} else {
		startTimeZone := models.NewDateTimeTimeZone()
		startTimeZone.SetDateTime(pointerTo(windowStart.Format(time.RFC3339)))
		startTimeZone.SetTimeZone(pointerTo("UTC"))

		endTimeZone := models.NewDateTimeTimeZone()
		endTimeZone.SetDateTime(pointerTo(windowEnd.Format(time.RFC3339)))
		endTimeZone.SetTimeZone(pointerTo("UTC"))

		requestBody := users.NewItemCalendarGetSchedulePostRequestBody()
		requestBody.SetSchedules([]string{recipient})
		requestBody.SetStartTime(startTimeZone)
		requestBody.SetEndTime(endTimeZone)
		interval := int32(30)
		requestBody.SetAvailabilityViewInterval(&interval)

		logVerbose(config.VerboseMode, "Calling Graph API: POST /users/%s/calendar/getSchedule", mailbox)

		err = retryWithBackoff(ctx, config.MaxRetries, config.RetryDelay, func() error {
			response, apiErr := client.Users().ByUserId(mailbox).Calendar().GetSchedule().Post(ctx, requestBody, nil)
			if apiErr == nil && response != nil {
				scheduleInfo = response.GetValue()
			}
			return apiErr
		})
	}
	if err != nil {
		enrichedErr := enrichGraphAPIError(err, logger, "findTimeSlot")
		if logger != nil {
			rlog.Write(ActionFindTimeSlot, fmt.Sprintf("Error: %v", enrichedErr), mailbox, recipient, "", "")
		}
		return fmt.Errorf("error fetching schedule for %s: %w", recipient, enrichedErr)
	}

	if len(scheduleInfo) == 0 {
		errMsg := "no schedule information returned"
		if logger != nil {
			rlog.Write(ActionFindTimeSlot, fmt.Sprintf("Error: %s", errMsg), mailbox, recipient, "", "")
		}
		return fmt.Errorf("%s", errMsg)
	}

	if err := scheduleError(scheduleInfo[0]); err != nil {
		if logger != nil {
			rlog.Write(ActionFindTimeSlot, fmt.Sprintf("Error: %v", err), mailbox, recipient, "", "")
		}
		return fmt.Errorf("error fetching schedule for %s: %w", recipient, err)
	}

	// Collect busy intervals (everything not explicitly free).
	var busy []timeslot.Interval
	for _, item := range scheduleInfo[0].GetScheduleItems() {
		if status := item.GetStatus(); status != nil && *status == models.FREE_FREEBUSYSTATUS {
			continue
		}
		start, err1 := parseGraphDateTime(item.GetStart())
		end, err2 := parseGraphDateTime(item.GetEnd())
		if err1 != nil || err2 != nil {
			logVerbose(config.VerboseMode, "Skipping schedule item with unparsable time: %v %v", err1, err2)
			continue
		}
		busy = append(busy, timeslot.Interval{Start: start, End: end})
	}

	slots := timeslot.FindFreeSlots(busy, windowStart, windowEnd, timeslot.Options{
		Duration:     time.Duration(config.Duration) * time.Minute,
		Count:        config.Count,
		WorkDayStart: 8,
		WorkDayEnd:   17,
		WorkdaysOnly: true,
	})

	printTimeSlots(config.OutputFormat, mailbox, recipient, config.Duration, windowStart, windowEnd, busy, slots)

	if logger != nil {
		if len(slots) == 0 {
			rlog.Write(ActionFindTimeSlot, StatusSuccess, mailbox, recipient, "No free slots found", "")
		}
		for _, slot := range slots {
			rlog.Write(ActionFindTimeSlot, StatusSuccess, mailbox, recipient,
				slot.Start.Format(time.RFC3339), slot.End.Format(time.RFC3339))
		}
	}

	return nil
}

// parseGraphDateTime parses a Graph DateTimeTimeZone value requested in UTC
// (e.g. "2026-07-20T08:00:00.0000000").
func parseGraphDateTime(dt models.DateTimeTimeZoneable) (time.Time, error) {
	if dt == nil || dt.GetDateTime() == nil {
		return time.Time{}, fmt.Errorf("missing dateTime")
	}
	s := *dt.GetDateTime()
	if i := strings.IndexByte(s, '.'); i >= 0 {
		s = s[:i]
	}
	t, err := time.Parse("2006-01-02T15:04:05", s)
	if err != nil {
		return time.Time{}, fmt.Errorf("invalid dateTime %q: %w", s, err)
	}
	return t.UTC(), nil
}

// printTimeSlots renders the findtimeslot result in text or JSON form.
func printTimeSlots(outputFormat, mailbox, recipient string, durationMinutes int, windowStart, windowEnd time.Time, busy []timeslot.Interval, slots []timeslot.Interval) {
	if outputFormat == "json" {
		type slotJSON struct {
			Start string `json:"start"`
			End   string `json:"end"`
		}
		out := make([]slotJSON, 0, len(slots))
		for _, s := range slots {
			out = append(out, slotJSON{Start: s.Start.Format(time.RFC3339), End: s.End.Format(time.RFC3339)})
		}
		printDataJSON(out)
		return
	}

	fmt.Printf("Free %d-minute slots for a meeting with %s:\n", durationMinutes, recipient)
	fmt.Printf("━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━\n")
	fmt.Printf("Organizer:     %s\n", mailbox)
	fmt.Printf("Window:        %s — %s\n", windowStart.Format("2006-01-02 15:04 MST"), windowEnd.Format("2006-01-02 15:04 MST"))
	fmt.Printf("Busy blocks:   %d\n", len(busy))
	fmt.Printf("Working hours: 08:00-17:00 UTC, Monday-Friday\n")
	fmt.Printf("━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━\n")
	if len(slots) == 0 {
		fmt.Println("No free slots found in the window.")
		return
	}
	for i, s := range slots {
		fmt.Printf("%d. %s — %s\n", i+1, s.Start.Format("Mon 2006-01-02 15:04"), s.End.Format("15:04 MST"))
		quiet.Row(s.Start.Format(time.RFC3339), s.End.Format(time.RFC3339))
	}
}

// exportInbox exports messages from the inbox to JSON files
func exportInbox(ctx context.Context, client *msgraphsdk.GraphServiceClient, mailbox string, count int, config *Config, logger logger.Logger) (retErr error) {
	rlog := newResultLog(logger, ActionExportInbox)
	defer func() { rlog.Fail(retErr, mailbox) }()
	// Configure request to get top N messages
	requestConfig := &users.ItemMailFoldersItemMessagesRequestBuilderGetRequestConfiguration{
		QueryParameters: &users.ItemMailFoldersItemMessagesRequestBuilderGetQueryParameters{
			Top:     Int32Ptr(int32(count)),
			Orderby: []string{"receivedDateTime DESC"},
			Select:  []string{"id", "internetMessageId", "subject", "receivedDateTime", "from", "toRecipients", "ccRecipients", "bccRecipients", "body", "hasAttachments"},
		},
	}

	logVerbose(config.VerboseMode, "Calling Graph API: GET /users/%s/mailFolders/Inbox/messages?$top=%d&$orderby=receivedDateTime DESC", mailbox, count)

	// Execute API call with retry logic
	var getValueFunc func() []models.Messageable
	err := retryWithBackoff(ctx, config.MaxRetries, config.RetryDelay, func() error {
		// Specifically target Inbox folder
		apiResult, apiErr := client.Users().ByUserId(mailbox).MailFolders().ByMailFolderId("Inbox").Messages().Get(ctx, requestConfig)
		if apiErr == nil {
			getValueFunc = apiResult.GetValue
		}
		return apiErr
	})

	if err != nil {
		enrichedErr := enrichGraphAPIError(err, logger, "exportInbox")
		return fmt.Errorf("error fetching inbox for %s: %w", mailbox, enrichedErr)
	}

	messages := getValueFunc()
	messageCount := len(messages)

	logVerbose(config.VerboseMode, "API response received: %d messages", messageCount)

	if config.OutputFormat != "json" {
		fmt.Printf("Exporting %d messages from inbox for %s...\n", messageCount, mailbox)
	}

	if messageCount == 0 {
		if config.OutputFormat == "json" {
			printDataJSON([]interface{}{})
		} else {
			fmt.Println("No messages found.")
		}
		if logger != nil {
			rlog.Write(ActionExportInbox, StatusSuccess, mailbox, "No messages found (0 messages)", "N/A")
		}
		return nil
	}

	// Print JSON output if requested
	if config.OutputFormat == "json" {
		printDataJSON(formatMessagesOutput(messages))
	}

	// Create export directory
	exportDir, err := export.CreateExportDir(config.ExportDir)
	if err != nil {
		return err
	}

	if config.OutputFormat != "json" {
		fmt.Printf("Export directory: %s\n", exportDir)
	}

	successCount := 0
	for _, message := range messages {
		if err := exportMessageToJSON(message, exportDir, config); err != nil {
			log.Printf("Error exporting message ID %s: %v", *message.GetId(), err)
			continue
		}
		successCount++
	}

	if config.OutputFormat != "json" {
		fmt.Printf("Successfully exported %d/%d messages.\n", successCount, messageCount)
	}
	if logger != nil {
		rlog.Write(ActionExportInbox, StatusSuccess, mailbox, fmt.Sprintf("Exported %d/%d messages", successCount, messageCount), exportDir)
	}

	return nil
}

// searchAndExport searches for a message by Internet Message ID and exports it
func searchAndExport(ctx context.Context, client *msgraphsdk.GraphServiceClient, mailbox string, messageID string, config *Config, logger logger.Logger) (retErr error) {
	rlog := newResultLog(logger, ActionSearchAndExport)
	defer func() { rlog.Fail(retErr, mailbox, "", messageID) }()
	// Configure request with filter
	// Note: We search the whole mailbox (Messages endpoint), not just Inbox
	// SECURITY: Escape single quotes for OData filter (defense-in-depth)
	// Even though validateMessageID() blocks quotes, we escape as an additional safeguard
	escapedMessageID := strings.ReplaceAll(messageID, "'", "''")
	filter := fmt.Sprintf("internetMessageId eq '%s'", escapedMessageID)
	selectFields := []string{"id", "internetMessageId", "subject", "receivedDateTime", "from", "toRecipients", "ccRecipients", "bccRecipients", "body", "hasAttachments"}
	requestConfig := &users.ItemMessagesRequestBuilderGetRequestConfiguration{
		QueryParameters: &users.ItemMessagesRequestBuilderGetQueryParameters{
			Filter: &filter,
			Select: selectFields,
		},
	}

	queryDesc := fmt.Sprintf("GET /users/%s/messages?$filter=%s&$select=%s", mailbox, filter, strings.Join(selectFields, ","))

	logVerbose(config.VerboseMode, "Calling Graph API: %s", queryDesc)

	// Execute API call with retry logic; empty results are also retried
	// because Graph is eventually consistent for just-delivered messages.
	messages, err := fetchMessagesWithRetry(ctx, config.MaxRetries, config.RetryDelay, "searchAndExport", func() ([]models.Messageable, error) {
		apiResult, apiErr := client.Users().ByUserId(mailbox).Messages().Get(ctx, requestConfig)
		if apiErr != nil {
			return nil, apiErr
		}
		return apiResult.GetValue(), nil
	})

	if err != nil {
		log.Printf("[DEBUG] Graph API query attempted: %s", queryDesc)
		enrichedErr := enrichGraphAPIError(err, logger, "searchAndExport")
		return fmt.Errorf("error searching message for %s: %w", mailbox, enrichedErr)
	}

	messageCount := len(messages)

	logVerbose(config.VerboseMode, "API response received: %d messages", messageCount)

	if messageCount == 0 {
		if config.OutputFormat == "json" {
			printDataJSON([]interface{}{}) // Empty array
		} else {
			fmt.Printf("No message found with Internet Message ID: %s\n", messageID)
		}
		if logger != nil {
			rlog.Write(ActionSearchAndExport, StatusSuccess, mailbox, "Message not found", messageID)
		}
		return nil
	}

	// Print JSON output if requested
	if config.OutputFormat == "json" {
		printDataJSON(formatMessagesOutput(messages))
	}

	// Create export directory
	exportDir, err := export.CreateExportDir(config.ExportDir)
	if err != nil {
		return err
	}

	if config.OutputFormat != "json" {
		fmt.Printf("Export directory: %s\n", exportDir)
	}

	// Export found messages (usually 1, but duplicates technically possible in some scenarios)
	for _, message := range messages {
		if err := exportMessageToJSON(message, exportDir, config); err != nil {
			return fmt.Errorf("failed to export message: %w", err)
		}
		if config.OutputFormat != "json" {
			fmt.Printf("Successfully exported message: %s\n", derefOr(message.GetSubject(), "(no subject)"))
		}
		if logger != nil {
			rlog.Write(ActionSearchAndExport, StatusSuccess, mailbox, "Exported successfully", derefOr(message.GetId(), ""))
		}
	}

	return nil
}

// exportMessages searches for messages matching the given Internet Message-ID
// and/or subject pattern and exports each match as a raw .eml (RFC822) file.
// When folder is non-empty the search is scoped to that mail folder; with no
// other criteria the newest count messages of the folder are exported.
func exportMessages(ctx context.Context, client *msgraphsdk.GraphServiceClient, mailbox string, messageID string, subject string, folder string, count int, config *Config, logger logger.Logger) (retErr error) {
	rlog := newResultLog(logger, ActionExportMessages)
	defer func() { rlog.Fail(retErr, mailbox, "", messageID) }()
	messages, err := searchMessages(ctx, client, mailbox, messageID, subject, folder, count, config, logger, "exportMessages")
	if err != nil {
		return err
	}
	messageCount := len(messages)

	logVerbose(config.VerboseMode, "API response received: %d messages", messageCount)

	if messageCount == 0 {
		if config.OutputFormat == "json" {
			printDataJSON([]interface{}{}) // Empty array
		} else {
			fmt.Println("No messages found matching the given criteria.")
		}
		if logger != nil {
			rlog.Write(ActionExportMessages, StatusSuccess, mailbox, "No messages found (0 messages)", "", "")
		}
		return nil
	}

	// Print JSON output if requested
	if config.OutputFormat == "json" {
		printDataJSON(formatMessagesOutput(messages))
	}

	// Create export directory
	exportDir, err := export.CreateExportDir(config.ExportDir)
	if err != nil {
		return err
	}

	if config.OutputFormat != "json" {
		fmt.Printf("Export directory: %s\n", exportDir)
	}

	successCount := 0
	var failures []error
	for _, message := range messages {
		messageID := derefOr(message.GetId(), "")
		filePath, err := exportOne(ctx, client, mailbox, message, exportDir, config)
		if err != nil {
			log.Printf("Error exporting message ID %s: %v", messageID, err)
			failures = append(failures, err)
			if logger != nil {
				rlog.Write(ActionExportMessages, StatusError, mailbox, err.Error(), messageID, "")
			}
			continue
		}

		if config.Delete {
			if err := deleteGraphMessage(ctx, client, mailbox, messageID, config.Permanent); err != nil {
				log.Printf("Error deleting exported message ID %s: %v", messageID, err)
				failures = append(failures, fmt.Errorf("exported, but not deleted: %w", err))
				if logger != nil {
					rlog.Write(ActionExportMessages, StatusError, mailbox, err.Error(), messageID, filePath)
				}
				continue
			}
		}

		successCount++
		if config.OutputFormat != "json" {
			fmt.Printf("Successfully exported message: %s -> %s\n", derefOr(message.GetSubject(), "(no subject)"), filePath)
		}
		quiet.Row(filePath)
		if logger != nil {
			rlog.Write(ActionExportMessages, StatusSuccess, mailbox, "Exported successfully", messageID, filePath)
		}
	}

	if config.OutputFormat != "json" {
		fmt.Printf("Successfully exported %d/%d messages.\n", successCount, messageCount)
	}

	return export.Incomplete("exported", messageCount, failures)
}

func exportOne(ctx context.Context, client *msgraphsdk.GraphServiceClient, mailbox string, message models.Messageable, dir string, config *Config) (string, error) {
	if config.ExportMethod == ExportMethodExportItems {
		return exportMessageViaExportItems(ctx, client, mailbox, message, dir, config)
	}
	return exportMessageToEML(ctx, client, mailbox, message, dir, config)
}

// exportItemsURL is the Graph beta mailbox exportItems endpoint.
func exportItemsURL(mailbox string) string {
	return "https://graph.microsoft.com/beta/admin/exchange/mailboxes/" + url.PathEscape(mailbox) + "/exportItems"
}

type exportItemsResponse struct {
	Value []struct {
		ItemID string          `json:"itemId"`
		Data   string          `json:"data"`
		Error  json.RawMessage `json:"error"`
	} `json:"value"`
}

// exportMessageViaExportItems exports a message using the Graph beta
// mailbox exportItems API (requires MailboxItem.Export permission).
func exportMessageViaExportItems(ctx context.Context, client *msgraphsdk.GraphServiceClient, mailbox string, message models.Messageable, dir string, config *Config) (string, error) {
	if message.GetId() == nil {
		return "", fmt.Errorf("message has no ID")
	}
	id := *message.GetId()

	body, err := json.Marshal(map[string][]string{"itemIds": {id}})
	if err != nil {
		return "", err
	}

	reqURL, err := url.Parse(exportItemsURL(mailbox))
	if err != nil {
		return "", fmt.Errorf("invalid exportItems URL: %w", err)
	}

	var raw []byte
	err = retryWithBackoff(ctx, config.MaxRetries, config.RetryDelay, func() error {
		req := abstractions.NewRequestInformation()
		req.Method = abstractions.POST
		req.SetUri(*reqURL)
		req.SetStreamContentAndContentType(body, "application/json")
		req.Headers.TryAdd("Accept", "application/json")
		resp, apiErr := client.GetAdapter().SendPrimitive(ctx, req, "[]byte", nil)
		if apiErr != nil {
			return apiErr
		}
		raw, _ = resp.([]byte)
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("exportItems request failed: %w", err)
	}

	data, err := parseExportItemsResponse(raw)
	if err != nil {
		return "", err
	}

	name := id
	if message.GetInternetMessageId() != nil && *message.GetInternetMessageId() != "" {
		name = *message.GetInternetMessageId()
	}
	filePath, err := export.WriteUnique(filepath.Join(dir, fmt.Sprintf("msg_%s.bin", export.SanitizeFilename(name))), data)
	if err != nil {
		return "", fmt.Errorf("failed to write export file: %w", err)
	}
	logVerbose(config.VerboseMode, "Exported message via exportItems to %s", filePath)
	return filePath, nil
}

// parseExportItemsResponse extracts the decoded item data from an exportItems response.
func parseExportItemsResponse(raw []byte) ([]byte, error) {
	var parsed exportItemsResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("failed to parse exportItems response: %w", err)
	}
	if len(parsed.Value) == 0 {
		return nil, fmt.Errorf("exportItems response contained no items")
	}
	item := parsed.Value[0]
	if len(item.Error) > 0 && string(item.Error) != "null" {
		return nil, fmt.Errorf("exportItems returned an error for item %s: %s", item.ItemID, string(item.Error))
	}
	data, err := base64.StdEncoding.DecodeString(item.Data)
	if err != nil {
		return nil, fmt.Errorf("failed to decode exportItems data: %w", err)
	}
	return data, nil
}

func searchMessages(ctx context.Context, client *msgraphsdk.GraphServiceClient, mailbox string, messageID string, subject string, folder string, count int, config *Config, logger logger.Logger, operation string) ([]models.Messageable, error) {
	// Build OData filter from the supplied criteria.
	// SECURITY: Escape single quotes for OData filter (defense-in-depth);
	// validateMessageID()/validateSearchSubject() already reject control
	// characters and (for messageID) quotes.
	var clauses []string
	if messageID != "" {
		escapedMessageID := strings.ReplaceAll(messageID, "'", "''")
		clauses = append(clauses, fmt.Sprintf("internetMessageId eq '%s'", escapedMessageID))
	}
	if subject != "" {
		escapedSubject := strings.ReplaceAll(subject, "'", "''")
		clauses = append(clauses, fmt.Sprintf("contains(subject,'%s')", escapedSubject))
	}
	filter := strings.Join(clauses, " and ")

	// Graph rejects $orderby combined with a $filter on unrelated properties,
	// so only order (newest first) when exporting a whole folder unfiltered.
	var filterPtr *string
	var orderBy []string
	if filter != "" {
		filterPtr = &filter
	} else {
		orderBy = []string{"receivedDateTime DESC"}
	}
	selectFields := []string{"id", "internetMessageId", "subject", "receivedDateTime", "from", "toRecipients", "ccRecipients", "bccRecipients", "hasAttachments"}

	// Build the query description once so it can be reused for verbose
	// pre-call logging and for the debug log emitted on error.
	queryDesc := buildExportMessagesQueryDesc(mailbox, folder, filter, orderBy, count, selectFields)

	logVerbose(config.VerboseMode, "Calling Graph API: %s", queryDesc)

	// Execute API call with retry logic; empty results are also retried
	// because Graph is eventually consistent for just-delivered messages.
	messages, err := fetchMessagesWithRetry(ctx, config.MaxRetries, config.RetryDelay, operation, func() ([]models.Messageable, error) {
		if folder != "" {
			requestConfig := &users.ItemMailFoldersItemMessagesRequestBuilderGetRequestConfiguration{
				QueryParameters: &users.ItemMailFoldersItemMessagesRequestBuilderGetQueryParameters{
					Filter:  filterPtr,
					Top:     Int32Ptr(int32(count)),
					Orderby: orderBy,
					Select:  selectFields,
				},
			}
			apiResult, apiErr := client.Users().ByUserId(mailbox).MailFolders().ByMailFolderId(folder).Messages().Get(ctx, requestConfig)
			if apiErr != nil {
				return nil, apiErr
			}
			return apiResult.GetValue(), nil
		}
		requestConfig := &users.ItemMessagesRequestBuilderGetRequestConfiguration{
			QueryParameters: &users.ItemMessagesRequestBuilderGetQueryParameters{
				Filter:  filterPtr,
				Top:     Int32Ptr(int32(count)),
				Orderby: orderBy,
				Select:  selectFields,
			},
		}
		apiResult, apiErr := client.Users().ByUserId(mailbox).Messages().Get(ctx, requestConfig)
		if apiErr != nil {
			return nil, apiErr
		}
		return apiResult.GetValue(), nil
	})

	if err != nil {
		log.Printf("[DEBUG] Graph API query attempted: %s", queryDesc)
		enrichedErr := enrichGraphAPIError(err, logger, operation)
		return nil, fmt.Errorf("error searching messages for %s: %w", mailbox, enrichedErr)
	}

	return messages, nil
}

type removeMessageResult struct {
	ID      string `json:"id"`
	Subject string `json:"subject"`
	Status  string `json:"status"`
	Error   string `json:"error,omitempty"`
}

func removeMessages(ctx context.Context, client *msgraphsdk.GraphServiceClient, mailbox string, messageID string, subject string, folder string, count int, config *Config, logger logger.Logger, input io.Reader, previewWriter io.Writer, resultWriter io.Writer) (retErr error) {
	rlog := newResultLog(logger, ActionRemoveMessages)
	defer func() { rlog.Fail(retErr, mailbox, "", messageID) }()
	messages, err := searchMessages(ctx, client, mailbox, messageID, subject, folder, count, config, logger, "removeMessages")
	if err != nil {
		return err
	}

	results := make([]removeMessageResult, 0, len(messages))
	if len(messages) == 0 {
		if config.OutputFormat == "json" {
			return json.NewEncoder(resultWriter).Encode(results)
		}
		_, _ = fmt.Fprintln(previewWriter, "No messages found matching the given criteria.")
		if logger != nil {
			rlog.Write(ActionRemoveMessages, StatusSuccess, mailbox, "No messages found (0 messages)", "", "")
		}
		return nil
	}

	_, _ = fmt.Fprintf(previewWriter, "Messages matching the removal criteria (%d):\n", len(messages))
	for _, message := range messages {
		_, _ = fmt.Fprintf(previewWriter, "- %s (ID: %s)\n", derefOr(message.GetSubject(), "(no subject)"), derefOr(message.GetId(), "(missing ID)"))
	}

	reader := bufio.NewReader(input)
	confirmedAll := false
	if config.ConfirmDelete {
		confirmedAll, err = confirmRemoval(reader, previewWriter, fmt.Sprintf("Remove all %d listed messages? [y/N] ", len(messages)))
		if err != nil {
			return err
		}
		if !confirmedAll {
			_, _ = fmt.Fprintln(previewWriter, "Removal cancelled.")
		}
	}

	removedCount := 0
	var removalErrors []error
	for _, message := range messages {
		id := derefOr(message.GetId(), "")
		result := removeMessageResult{ID: id, Subject: derefOr(message.GetSubject(), "(no subject)")}

		confirmed := confirmedAll
		if !config.ConfirmDelete {
			confirmed, err = confirmRemoval(reader, previewWriter, fmt.Sprintf("Remove %q (ID: %s)? [y/N] ", result.Subject, derefOr(message.GetId(), "(missing ID)")))
			if err != nil {
				return err
			}
		}
		if !confirmed {
			result.Status = "skipped"
			if logger != nil {
				rlog.Write(ActionRemoveMessages, StatusSuccess, mailbox, "Skipped (not confirmed)", id, "")
			}
			results = append(results, result)
			continue
		}
		if id == "" {
			err := fmt.Errorf("message has no ID")
			result.Status = "error"
			result.Error = err.Error()
			removalErrors = append(removalErrors, err)
			results = append(results, result)
			if logger != nil {
				rlog.Write(ActionRemoveMessages, StatusError, mailbox, err.Error(), "", "")
			}
			continue
		}

		err = deleteGraphMessage(ctx, client, mailbox, id, config.Permanent)
		if err != nil {
			result.Status = "error"
			result.Error = err.Error()
			removalErrors = append(removalErrors, fmt.Errorf("failed to remove message %s: %w", id, err))
			if logger != nil {
				rlog.Write(ActionRemoveMessages, StatusError, mailbox, err.Error(), id, "")
			}
		} else {
			result.Status = StatusSuccess
			removedCount++
			if logger != nil {
				rlog.Write(ActionRemoveMessages, StatusSuccess, mailbox, "Removed successfully", id, "")
			}
		}
		results = append(results, result)
	}

	if config.OutputFormat == "json" {
		if err := json.NewEncoder(resultWriter).Encode(results); err != nil {
			return err
		}
	} else {
		_, _ = fmt.Fprintf(previewWriter, "Removed %d/%d messages.\n", removedCount, len(messages))
	}

	return errors.Join(removalErrors...)
}

func deleteGraphMessage(ctx context.Context, client *msgraphsdk.GraphServiceClient, mailbox, id string, permanent bool) error {
	if permanent {
		return client.Users().ByUserId(mailbox).Messages().ByMessageId(id).PermanentDelete().Post(ctx, nil)
	}
	return client.Users().ByUserId(mailbox).Messages().ByMessageId(id).Delete(ctx, nil)
}

func confirmRemoval(reader *bufio.Reader, output io.Writer, prompt string) (bool, error) {
	if _, err := io.WriteString(output, prompt); err != nil {
		return false, err
	}
	response, err := reader.ReadString('\n')
	if err != nil && err != io.EOF {
		return false, err
	}
	response = strings.TrimSpace(response)
	return strings.EqualFold(response, "y") || strings.EqualFold(response, "yes"), nil
}

// folderPathSegment renders the Graph URL path segment used for message
// queries, for verbose logging only.
func folderPathSegment(folder string) string {
	if folder == "" {
		return "messages"
	}
	return fmt.Sprintf("mailFolders/%s/messages", folder)
}

// buildExportMessagesQueryDesc constructs a human-readable description of the
// Graph API query issued by exportMessages. It is used for verbose pre-call
// logging and for the debug log emitted when the call fails, so that operators
// can inspect the exact request that triggered an error (e.g. ErrorInvalidIdMalformed).
func buildExportMessagesQueryDesc(mailbox, folder, filter string, orderBy []string, count int, selectFields []string) string {
	path := fmt.Sprintf("GET /users/%s/%s", mailbox, folderPathSegment(folder))
	params := fmt.Sprintf("$top=%d", count)
	if filter != "" {
		params += fmt.Sprintf("&$filter=%s", filter)
	}
	if len(orderBy) > 0 {
		params += fmt.Sprintf("&$orderby=%s", strings.Join(orderBy, ","))
	}
	if len(selectFields) > 0 {
		params += fmt.Sprintf("&$select=%s", strings.Join(selectFields, ","))
	}
	return path + "?" + params
}

// exportMessageToEML fetches a message's raw RFC822/MIME content via the
// Graph API "$value" endpoint and writes it to a .eml file in dir. It returns
// the path to the written file.
func exportMessageToEML(ctx context.Context, client *msgraphsdk.GraphServiceClient, mailbox string, message models.Messageable, dir string, config *Config) (string, error) {
	if message.GetId() == nil {
		return "", fmt.Errorf("message has no ID")
	}
	id := *message.GetId()

	var mimeContent []byte
	err := retryWithBackoff(ctx, config.MaxRetries, config.RetryDelay, func() error {
		content, apiErr := client.Users().ByUserId(mailbox).Messages().ByMessageId(id).Content().Get(ctx, nil)
		if apiErr == nil {
			mimeContent = content
		}
		return apiErr
	})
	if err != nil {
		return "", fmt.Errorf("failed to fetch message content: %w", err)
	}

	// Prefer the Internet Message-ID for the filename when available, since
	// it's more useful for cross-referencing than the Graph-internal ID.
	name := id
	if message.GetInternetMessageId() != nil && *message.GetInternetMessageId() != "" {
		name = *message.GetInternetMessageId()
	}

	filename := fmt.Sprintf("msg_%s.eml", export.SanitizeFilename(name))
	filePath, err := export.WriteUnique(filepath.Join(dir, filename), mimeContent)
	if err != nil {
		return "", fmt.Errorf("failed to write EML file: %w", err)
	}

	logVerbose(config.VerboseMode, "Exported message to %s", filePath)
	return filePath, nil
}

// exportMessageToJSON serializes a message to JSON and saves it to a file
func exportMessageToJSON(message models.Messageable, dir string, config *Config) error {
	// Extract basic info for filename
	id := "unknown_id"
	if message.GetId() != nil {
		id = *message.GetId()
	}

	// Create a simplified structure for export to ensure clean JSON
	exportData := make(map[string]interface{})

	if message.GetId() != nil {
		exportData["id"] = *message.GetId()
	}
	if message.GetInternetMessageId() != nil {
		exportData["internetMessageId"] = *message.GetInternetMessageId()
	}
	if message.GetSubject() != nil {
		exportData["subject"] = *message.GetSubject()
	}
	if message.GetReceivedDateTime() != nil {
		exportData["receivedDateTime"] = message.GetReceivedDateTime().Format(time.RFC3339)
	}

	// From
	if message.GetFrom() != nil && message.GetFrom().GetEmailAddress() != nil {
		exportData["from"] = extractEmailAddress(message.GetFrom().GetEmailAddress())
	}

	// Recipients
	if message.GetToRecipients() != nil {
		exportData["to"] = extractRecipients(message.GetToRecipients())
	}
	if message.GetCcRecipients() != nil {
		exportData["cc"] = extractRecipients(message.GetCcRecipients())
	}
	if message.GetBccRecipients() != nil {
		exportData["bcc"] = extractRecipients(message.GetBccRecipients())
	}

	// Body
	if message.GetBody() != nil {
		bodyData := make(map[string]string)
		if message.GetBody().GetContentType() != nil {
			bodyData["contentType"] = message.GetBody().GetContentType().String()
		}
		if message.GetBody().GetContent() != nil {
			bodyData["content"] = *message.GetBody().GetContent()
		}
		exportData["body"] = bodyData
	}

	// Marshal to JSON
	jsonData, err := json.MarshalIndent(exportData, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal message to JSON: %w", err)
	}

	// Sanitize filename
	filename := fmt.Sprintf("msg_%s.json", export.SanitizeFilename(id))
	filePath := filepath.Join(dir, filename)

	if err := export.WriteFile(filePath, jsonData); err != nil {
		return fmt.Errorf("failed to write JSON file: %w", err)
	}

	logVerbose(config.VerboseMode, "Exported message to %s", filePath)
	quiet.Row(filePath)
	return nil
}

// extractEmailAddress helper
func extractEmailAddress(addr models.EmailAddressable) map[string]string {
	res := make(map[string]string)
	if addr.GetName() != nil {
		res["name"] = *addr.GetName()
	}
	if addr.GetAddress() != nil {
		res["address"] = *addr.GetAddress()
	}
	return res
}

// extractRecipients helper
func extractRecipients(recipients []models.Recipientable) []map[string]string {
	var res []map[string]string
	for _, r := range recipients {
		if r.GetEmailAddress() != nil {
			res = append(res, extractEmailAddress(r.GetEmailAddress()))
		}
	}
	return res
}

// interpretAvailability converts Microsoft Graph availability view codes to human-readable status.
func interpretAvailability(view string) string {
	if len(view) == 0 {
		return "Unknown (empty response)"
	}

	// Get the first character (representing the time slot status)
	code := string(view[0])

	switch code {
	case "0":
		return "Free"
	case "1":
		return "Tentative"
	case "2":
		return "Busy"
	case "3":
		return "Out of Office"
	case "4":
		return "Working Elsewhere"
	default:
		return fmt.Sprintf("Unknown (%s)", code)
	}
}

// createFileAttachments reads files and creates Graph API attachment objects.
// Files in inlinePaths are embedded inline (IsInline=true, ContentId set to
// their filename) so they can be referenced from HTML bodies via "cid:<filename>".
func createFileAttachments(filePaths, inlinePaths []string, config *Config) ([]models.Attachmentable, error) {
	onSkip := func(path string, err error) {
		log.Printf("Warning: Could not read attachment file %s: %v", path, err)
	}

	regular, err := email.LoadAttachments(filePaths, onSkip)
	if err != nil {
		return nil, err
	}
	inline, err := email.LoadInlineAttachments(inlinePaths, onSkip)
	if err != nil {
		return nil, err
	}

	var attachments []models.Attachmentable
	for _, att := range append(regular, inline...) {
		attachment := models.NewFileAttachment()

		// Set the OData type for file attachment
		odataType := "#microsoft.graph.fileAttachment"
		attachment.SetOdataType(&odataType)

		name := att.Name
		attachment.SetName(&name)

		contentType := att.ContentType
		attachment.SetContentType(&contentType)

		// Set content as base64 encoded bytes
		attachment.SetContentBytes(att.Data)

		if att.Inline {
			isInline := true
			attachment.SetIsInline(&isInline)
			contentID := att.ContentID
			attachment.SetContentId(&contentID)
		}

		logVerbose(config.VerboseMode, "Attachment: %s (%s, %d bytes, inline=%v)", att.Name, att.ContentType, len(att.Data), att.Inline)
		attachments = append(attachments, attachment)
	}

	return attachments, nil
}

func createRecipients(emails []string) []models.Recipientable {
	recipients := make([]models.Recipientable, len(emails))
	for i, email := range emails {
		recipient := models.NewRecipient()
		emailAddress := models.NewEmailAddress()
		// Need to create a new variable for the address pointer
		address := email
		emailAddress.SetAddress(&address)
		recipient.SetEmailAddress(emailAddress)
		recipients[i] = recipient
	}
	return recipients
}

// createAttendees builds Graph event attendees of the given type from email addresses.
func createAttendees(emails []string, attendeeType models.AttendeeType) []models.Attendeeable {
	attendees := make([]models.Attendeeable, len(emails))
	for i, email := range emails {
		attendee := models.NewAttendee()
		emailAddress := models.NewEmailAddress()
		// Need a new variable for the address pointer
		address := email
		emailAddress.SetAddress(&address)
		attendee.SetEmailAddress(emailAddress)
		attendeeType := attendeeType
		attendee.SetTypeEscaped(&attendeeType)
		attendees[i] = attendee
	}
	return attendees
}

// parseFlexibleTime parses a time string accepting multiple formats
func parseFlexibleTime(timeStr string) (time.Time, error) {
	if timeStr == "" {
		return time.Time{}, fmt.Errorf("time string is empty")
	}

	// Try RFC3339 first (with timezone)
	t, err := time.Parse(time.RFC3339, timeStr)
	if err == nil {
		return t, nil
	}

	// Try PowerShell sortable format (without timezone) - assume UTC
	t, err = time.Parse("2006-01-02T15:04:05", timeStr)
	if err == nil {
		return t.UTC(), nil
	}

	return time.Time{}, fmt.Errorf("invalid time format (expected RFC3339 like '2026-01-15T14:00:00Z' or PowerShell sortable like '2026-01-15T14:00:00')")
}

// Output helper functions

// printJSON marshals the data to JSON and prints it to stdout
func printJSON(data interface{}) {
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(data); err != nil {
		fmt.Fprintf(os.Stderr, "Error encoding JSON output: %v\n", err)
	}
}

// formatEventsOutput converts a list of Eventable items to a JSON-friendly slice of maps
func formatEventsOutput(events []models.Eventable) []map[string]interface{} {
	var output []map[string]interface{}
	for _, event := range events {
		eventMap := make(map[string]interface{})
		if event.GetId() != nil {
			eventMap["id"] = *event.GetId()
		}
		if event.GetSubject() != nil {
			eventMap["subject"] = *event.GetSubject()
		}
		if event.GetStart() != nil && event.GetStart().GetDateTime() != nil {
			eventMap["start"] = *event.GetStart().GetDateTime()
		}
		if event.GetEnd() != nil && event.GetEnd().GetDateTime() != nil {
			eventMap["end"] = *event.GetEnd().GetDateTime()
		}
		if event.GetOrganizer() != nil && event.GetOrganizer().GetEmailAddress() != nil {
			eventMap["organizer"] = extractEmailAddress(event.GetOrganizer().GetEmailAddress())
		}
		output = append(output, eventMap)
	}
	return output
}

// formatMessagesOutput converts a list of Messageable items to a JSON-friendly slice of maps
func formatMessagesOutput(messages []models.Messageable) []map[string]interface{} {
	var output []map[string]interface{}
	for _, message := range messages {
		msgMap := make(map[string]interface{})
		if message.GetId() != nil {
			msgMap["id"] = *message.GetId()
		}
		if message.GetSubject() != nil {
			msgMap["subject"] = *message.GetSubject()
		}
		if message.GetReceivedDateTime() != nil {
			msgMap["receivedDateTime"] = message.GetReceivedDateTime().Format(time.RFC3339)
		}
		if message.GetFrom() != nil && message.GetFrom().GetEmailAddress() != nil {
			msgMap["from"] = extractEmailAddress(message.GetFrom().GetEmailAddress())
		}
		if message.GetToRecipients() != nil {
			msgMap["toRecipients"] = extractRecipients(message.GetToRecipients())
		}
		output = append(output, msgMap)
	}
	return output
}

// formatScheduleOutput converts a list of ScheduleInformationable items to a JSON-friendly structure
func formatScheduleOutput(schedules []models.ScheduleInformationable) []map[string]interface{} {
	var output []map[string]interface{}
	for _, schedule := range schedules {
		schMap := make(map[string]interface{})
		if schedule.GetScheduleId() != nil {
			schMap["scheduleId"] = *schedule.GetScheduleId()
		}
		if schedule.GetAvailabilityView() != nil {
			schMap["availabilityView"] = *schedule.GetAvailabilityView()
			schMap["availabilityStatus"] = interpretAvailability(*schedule.GetAvailabilityView())
		}
		// Include working hours if available
		if schedule.GetWorkingHours() != nil {
			wh := schedule.GetWorkingHours()
			whMap := make(map[string]interface{})
			if wh.GetStartTime() != nil {
				whMap["startTime"] = *wh.GetStartTime()
			}
			if wh.GetEndTime() != nil {
				whMap["endTime"] = *wh.GetEndTime()
			}
			schMap["workingHours"] = whMap
		}
		output = append(output, schMap)
	}
	return output
}

// printDataJSON writes the JSON payload of a data action. Unlike printJSON it
// writes to the real stdout even in --quiet mode, because the data is the
// essential output of the action.
func printDataJSON(data interface{}) {
	encoder := json.NewEncoder(quiet.Stdout())
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(data); err != nil {
		fmt.Fprintf(os.Stderr, "Error encoding JSON output: %v\n", err)
	}
}
