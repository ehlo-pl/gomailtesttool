// Package mime assembles RFC 5322 email messages (plain text or MIME
// multipart) in a transport-agnostic way, shared across protocol providers.
//
// Callers supply already-loaded attachments and decide, via IncludeBccHeader,
// whether Bcc appears in the message headers: SMTP relies on the envelope
// (RCPT TO) and omits it, while APIs such as Gmail derive recipients from the
// message headers and require it.
package mime

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"io"
	"mime/multipart"
	"mime/quotedprintable"
	"net/textproto"
	"regexp"
	"strings"
	"time"

	"github.com/ehlo-pl/gomailtesttool/internal/common/email"
)

var messageIDLocalPartPattern = regexp.MustCompile(`^[A-Za-z0-9.!#$%&'*+/=?^_` + "`" + `{|}~-]+$`)
var messageIDDomainPattern = regexp.MustCompile(`^[A-Za-z0-9.-]+$`)

// ResolveMessageID returns the selected Message-ID without surrounding angle
// brackets. An explicit ID and suffix are mutually exclusive; otherwise the
// suffix replaces the domain of defaultID.
func ResolveMessageID(messageID, suffix, defaultID string) (string, error) {
	if messageID != "" && suffix != "" {
		return "", fmt.Errorf("--messageid and --messageidsuffix cannot be used together")
	}

	if messageID != "" {
		value := strings.TrimSpace(messageID)
		if strings.HasPrefix(value, "<") && strings.HasSuffix(value, ">") {
			value = value[1 : len(value)-1]
		}
		if err := validateMessageIDValue(value); err != nil {
			return "", fmt.Errorf("invalid --messageid: %w", err)
		}
		return value, nil
	}

	if suffix == "" {
		return defaultID, nil
	}
	if err := validateMessageIDDomain(suffix); err != nil {
		return "", fmt.Errorf("invalid --messageidsuffix: %w", err)
	}
	local, _, ok := strings.Cut(defaultID, "@")
	if !ok || local == "" {
		return "", fmt.Errorf("cannot apply --messageidsuffix to generated Message-ID %q", defaultID)
	}
	return local + "@" + suffix, nil
}

func validateMessageIDValue(value string) error {
	if strings.Count(value, "@") != 1 {
		return fmt.Errorf("must have the form local@domain")
	}
	local, domain, _ := strings.Cut(value, "@")
	if local == "" || !messageIDLocalPartPattern.MatchString(local) ||
		strings.HasPrefix(local, ".") || strings.HasSuffix(local, ".") || strings.Contains(local, "..") {
		return fmt.Errorf("invalid local part")
	}
	if err := validateMessageIDDomain(domain); err != nil {
		return err
	}
	return nil
}

func validateMessageIDDomain(domain string) error {
	if domain == "" || !messageIDDomainPattern.MatchString(domain) ||
		strings.HasPrefix(domain, ".") || strings.HasSuffix(domain, ".") || strings.Contains(domain, "..") {
		return fmt.Errorf("domain must contain only letters, digits, dots, and hyphens")
	}
	for _, label := range strings.Split(domain, ".") {
		if label == "" || strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
			return fmt.Errorf("invalid domain label")
		}
	}
	return nil
}

// Message describes an email to assemble into an RFC 5322 byte stream.
type Message struct {
	From, Subject      string
	To, Cc, Bcc        []string
	TextBody, HTMLBody string
	Priority           string         // "high", "low", or "" / "normal"
	Headers            []email.Header // pre-parsed custom headers
	Attachments        []email.Attachment
	Inline             []email.Attachment
	// IncludeBccHeader controls whether a Bcc header is written. SMTP leaves
	// this false (recipients travel in the envelope); Gmail sets it true.
	IncludeBccHeader bool
	// MessageID is the value written inside the angle brackets of the
	// Message-ID header. If empty, one is generated from HostID.
	MessageID string
	// HostID is the "@host" portion used when generating a Message-ID.
	HostID string
	// Date is the Date header value. If zero, time.Now() is used.
	Date time.Time
}

// Build assembles m into a complete RFC 5322 message with CRLF line endings.
// When the message has no HTML body, attachments, inline parts, or custom
// headers, it produces a simple single-part text/plain message; otherwise it
// nests multipart/{mixed,related,alternative} parts as needed.
func Build(m Message) ([]byte, error) {
	messageID := m.MessageID
	if messageID == "" {
		messageID = GenerateMessageID(m.HostID, "gomailtest")
	}
	date := m.Date
	if date.IsZero() {
		date = time.Now()
	}

	hasExtras := m.HTMLBody != "" || len(m.Attachments) > 0 || len(m.Inline) > 0 || len(m.Headers) > 0

	contentType := "text/plain; charset=UTF-8"
	cte, body := encodeText(m.TextBody)
	if hasExtras {
		var err error
		contentType, cte, body, err = buildBody(m.TextBody, m.HTMLBody, m.Inline, m.Attachments)
		if err != nil {
			return nil, err
		}
	}

	var buf bytes.Buffer
	fmt.Fprintf(&buf, "Message-ID: <%s>\r\n", messageID)
	fmt.Fprintf(&buf, "Date: %s\r\n", date.Format(time.RFC1123Z))
	fmt.Fprintf(&buf, "From: %s\r\n", SanitizeHeader(m.From))
	fmt.Fprintf(&buf, "To: %s\r\n", strings.Join(SanitizeHeaders(m.To), ", "))
	if len(m.Cc) > 0 {
		fmt.Fprintf(&buf, "Cc: %s\r\n", strings.Join(SanitizeHeaders(m.Cc), ", "))
	}
	if m.IncludeBccHeader && len(m.Bcc) > 0 {
		fmt.Fprintf(&buf, "Bcc: %s\r\n", strings.Join(SanitizeHeaders(m.Bcc), ", "))
	}
	fmt.Fprintf(&buf, "Subject: %s\r\n", SanitizeHeader(m.Subject))
	for _, line := range PriorityHeaderLines(m.Priority) {
		buf.WriteString(line + "\r\n")
	}
	for _, h := range m.Headers {
		fmt.Fprintf(&buf, "%s: %s\r\n", h.Name, h.Value)
	}
	buf.WriteString("MIME-Version: 1.0\r\n")
	fmt.Fprintf(&buf, "Content-Type: %s\r\n", contentType)
	if cte != "" {
		fmt.Fprintf(&buf, "Content-Transfer-Encoding: %s\r\n", cte)
	}
	buf.WriteString("\r\n")
	buf.Write(body)
	if !hasExtras {
		// Preserve the historic simple plain-text form, which terminates the
		// body with a trailing CRLF. Multipart bodies are already terminated
		// by their closing boundary.
		buf.WriteString("\r\n")
	}

	return buf.Bytes(), nil
}

// buildBody assembles the MIME body for a message, nesting parts as needed:
//
//	multipart/mixed          (only if file attachments are present)
//	  multipart/related      (only if inline attachments are present)
//	    multipart/alternative (only if both plain text and HTML bodies are present)
//	      text/plain
//	      text/html
//	    inline attachment parts (cid:...)
//	  attachment parts
//
// It returns the Content-Type header value, the Content-Transfer-Encoding
// header value (empty when none is needed) and body bytes for the outermost
// part.
func buildBody(textBody, htmlBody string, inline, attachments []email.Attachment) (string, string, []byte, error) {
	contentType, cte, body, err := textOrAlternativePart(textBody, htmlBody)
	if err != nil {
		return "", "", nil, err
	}

	contentType, cte, body, err = wrapPart("multipart/related", contentType, cte, body, inline)
	if err != nil {
		return "", "", nil, err
	}

	return wrapPart("multipart/mixed", contentType, cte, body, attachments)
}

// maxLineLength is the RFC 5321 limit on a message line, excluding the CRLF.
const maxLineLength = 998

// encodeText returns the Content-Transfer-Encoding and body for a text part.
// Text with a line longer than maxLineLength (a Wikipedia paragraph, say) is
// quoted-printable encoded so servers do not reject it with "line too long";
// anything else is passed through unchanged.
func encodeText(s string) (string, []byte) {
	long := false
	for _, line := range strings.Split(s, "\n") {
		if len(strings.TrimSuffix(line, "\r")) > maxLineLength {
			long = true
			break
		}
	}
	if !long {
		return "", []byte(s)
	}
	var buf bytes.Buffer
	w := quotedprintable.NewWriter(&buf)
	_, _ = w.Write([]byte(s))
	_ = w.Close()
	return "quoted-printable", buf.Bytes()
}

// textPartHeader builds the header of a text part.
func textPartHeader(contentType, cte string) textproto.MIMEHeader {
	h := textproto.MIMEHeader{"Content-Type": {contentType}}
	if cte != "" {
		h["Content-Transfer-Encoding"] = []string{cte}
	}
	return h
}

// textOrAlternativePart returns a single text/plain or text/html part, or
// (if both bodies are provided) a multipart/alternative wrapping both.
func textOrAlternativePart(textBody, htmlBody string) (string, string, []byte, error) {
	if textBody != "" && htmlBody != "" {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)

		cte, body := encodeText(textBody)
		pw, err := mw.CreatePart(textPartHeader("text/plain; charset=UTF-8", cte))
		if err != nil {
			return "", "", nil, err
		}
		if _, err := pw.Write(body); err != nil {
			return "", "", nil, err
		}

		cte, body = encodeText(htmlBody)
		pw, err = mw.CreatePart(textPartHeader("text/html; charset=UTF-8", cte))
		if err != nil {
			return "", "", nil, err
		}
		if _, err := pw.Write(body); err != nil {
			return "", "", nil, err
		}

		if err := mw.Close(); err != nil {
			return "", "", nil, err
		}
		return fmt.Sprintf("multipart/alternative; boundary=%s", mw.Boundary()), "", buf.Bytes(), nil
	}

	if htmlBody != "" {
		cte, body := encodeText(htmlBody)
		return "text/html; charset=UTF-8", cte, body, nil
	}

	cte, body := encodeText(textBody)
	return "text/plain; charset=UTF-8", cte, body, nil
}

// wrapPart wraps the given part in a multipart (related or mixed) part
// alongside attachments. If there are no attachments, the part is returned
// unchanged.
func wrapPart(multipartType, contentType, cte string, body []byte, attachments []email.Attachment) (string, string, []byte, error) {
	if len(attachments) == 0 {
		return contentType, cte, body, nil
	}

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)

	pw, err := mw.CreatePart(textPartHeader(contentType, cte))
	if err != nil {
		return "", "", nil, err
	}
	if _, err := pw.Write(body); err != nil {
		return "", "", nil, err
	}

	for _, att := range attachments {
		if err := writeAttachmentPart(mw, att); err != nil {
			return "", "", nil, err
		}
	}

	if err := mw.Close(); err != nil {
		return "", "", nil, err
	}

	return fmt.Sprintf("%s; boundary=%s", multipartType, mw.Boundary()), "", buf.Bytes(), nil
}

// writeAttachmentPart writes a single base64-encoded attachment part (inline or
// regular) to the given multipart writer.
func writeAttachmentPart(mw *multipart.Writer, att email.Attachment) error {
	header := textproto.MIMEHeader{
		"Content-Type":              {att.ContentType},
		"Content-Transfer-Encoding": {"base64"},
	}
	if att.Inline {
		header.Set("Content-Disposition", fmt.Sprintf("inline; filename=%q", att.Name))
		header.Set("Content-ID", fmt.Sprintf("<%s>", att.ContentID))
	} else {
		header.Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", att.Name))
	}

	pw, err := mw.CreatePart(header)
	if err != nil {
		return err
	}

	return writeBase64(pw, att.Data)
}

// writeBase64 writes base64-encoded data in RFC 2045 compliant lines of 76
// characters, terminated with CRLF.
func writeBase64(w io.Writer, data []byte) error {
	encoded := base64.StdEncoding.EncodeToString(data)
	for i := 0; i < len(encoded); i += 76 {
		end := min(i+76, len(encoded))
		if _, err := w.Write([]byte(encoded[i:end])); err != nil {
			return err
		}
		if _, err := w.Write([]byte("\r\n")); err != nil {
			return err
		}
	}
	return nil
}

// SanitizeHeader removes CRLF sequences from email header values to prevent
// header injection attacks. This is a defense-in-depth measure.
func SanitizeHeader(header string) string {
	header = strings.ReplaceAll(header, "\r", "")
	header = strings.ReplaceAll(header, "\n", "")
	return header
}

// SanitizeHeaders applies SanitizeHeader to each address in a list.
func SanitizeHeaders(addrs []string) []string {
	sanitized := make([]string, len(addrs))
	for i, addr := range addrs {
		sanitized[i] = SanitizeHeader(addr)
	}
	return sanitized
}

// PriorityHeaderLines returns the "Name: Value" header lines (without CRLF)
// for the given priority. "normal" (and any other value) adds no headers,
// since it matches default mail client behavior.
func PriorityHeaderLines(priority string) []string {
	switch priority {
	case "high":
		return []string{"X-Priority: 1 (Highest)", "Importance: High", "Priority: urgent"}
	case "low":
		return []string{"X-Priority: 5 (Lowest)", "Importance: Low", "Priority: non-urgent"}
	default:
		return nil
	}
}

// GenerateMessageID creates a unique Message-ID value (without angle brackets)
// of the form "<timestamp>.<random>.<tool>@<host>". The random part keeps
// messages created at the same clock tick apart. If host is empty, tool is used
// as the host portion.
func GenerateMessageID(host, tool string) string {
	timestamp := time.Now().UnixNano()
	if host == "" {
		host = tool
	}
	return fmt.Sprintf("%d.%s.%s@%s", timestamp, strings.ToLower(rand.Text()[:12]), tool, host)
}
