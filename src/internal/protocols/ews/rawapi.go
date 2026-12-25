package ews

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/ehlo-pl/gomailtesttool/internal/common/validation"
)

// This file holds helpers shared by the quiet (library) API of the package:
// sendraw.go, fetchraw.go, calendar.go and the structured autodiscover and
// availability functions. They never print; callers pass a *slog.Logger.

// PrepareConfig checks the settings needed by the quiet API (host, port and
// credentials) and resolves AuthMethod "auto" the same way the CLI does. It
// prints nothing, unlike the CLI's validateConfiguration. Callers that need
// silence must leave VerboseMode off (it traces requests to stdout).
func PrepareConfig(config *Config) error {
	if config == nil {
		return errors.New("ews: config is required")
	}
	if config.Host == "" {
		return errors.New("ews: 'host' is required")
	}
	if err := validation.ValidateHostname(config.Host); err != nil {
		return fmt.Errorf("ews: invalid host: %w", err)
	}
	if config.Port == 0 {
		config.Port = 443
	}
	if err := validation.ValidatePort(config.Port); err != nil {
		return fmt.Errorf("ews: invalid port: %w", err)
	}
	if config.EWSPath == "" {
		config.EWSPath = "/EWS/Exchange.asmx"
	}
	if config.AutodiscoverPath == "" {
		config.AutodiscoverPath = "/autodiscover/autodiscover.svc"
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
	if err := validateImpersonation(config); err != nil {
		return err
	}
	if config.AuthMethod == "" || strings.EqualFold(config.AuthMethod, "auto") {
		config.AuthMethod = resolveAuthMethod(config)
	}
	switch strings.ToUpper(config.AuthMethod) {
	case "BEARER":
		if config.AccessToken == "" {
			return errors.New("ews: 'accesstoken' is required for Bearer authentication")
		}
	case "NTLM", "BASIC":
		if config.Username == "" {
			return errors.New("ews: 'username' is required")
		}
		if config.Password == "" {
			return errors.New("ews: 'password' is required")
		}
	default:
		return fmt.Errorf("ews: unsupported auth method %q (NTLM, Basic, Bearer)", config.AuthMethod)
	}
	return nil
}

// impersonated returns the address of the mailbox that the requests act as
// instead of the one of the credentials, or "". Impersonation needs a special
// role, so it is not used for the account's own mailbox.
func (c *Config) impersonated() string {
	if c.MailboxIsHint || strings.EqualFold(c.Mailbox, c.Username) {
		return ""
	}
	return c.Mailbox
}

func validateImpersonation(config *Config) error {
	mailbox := config.impersonated()
	if mailbox == "" {
		return nil
	}
	if err := validation.ValidateEmail(mailbox); err != nil {
		return fmt.Errorf("invalid mailbox: %w", err)
	}
	return nil
}

// validateEndpointPath rejects a path that can rewrite the URL authority.
// A value such as "@evil.example/EWS/Exchange.asmx" turns
// https://mail.example.com:443 + path into a request to evil.example.
func validateEndpointPath(field, p string) error {
	if p == "" || !strings.HasPrefix(p, "/") || strings.Contains(p, "@") || strings.Contains(p, "://") || strings.ContainsAny(p, " \t\r\n\\") {
		return fmt.Errorf("ews: invalid %s %q: must start with / and must not contain '@', a scheme, whitespace, or a backslash", field, p)
	}
	return nil
}

// refuseInsecureEWS rejects credential use on cleartext HTTP (port 80).
// --allow-insecure-auth is the troubleshooting opt-in.
func refuseInsecureEWS(config *Config) error {
	if config.Port != 80 || (config.Password == "" && config.AccessToken == "") {
		return nil
	}
	if config.AllowInsecureAuth {
		return nil
	}
	return errors.New("ews: refusing to send credentials over HTTP (port 80); pass --allow-insecure-auth for troubleshooting")
}

// Verify checks credentials and mailbox access with a GetFolder request on
// the Inbox. It is what OpenSender and OpenFetchSession run before returning.
func Verify(ctx context.Context, config *Config) error {
	if err := PrepareConfig(config); err != nil {
		return err
	}
	client, err := NewEWSClient(config)
	if err != nil {
		return err
	}
	return verifyClient(ctx, client)
}

func verifyClient(ctx context.Context, client *EWSClient) error {
	resp, err := client.SendSOAP(ctx, getFolderSOAPBody)
	if err != nil {
		return fmt.Errorf("ews logon to %s: %w", client.EWSUrl(), err)
	}
	return checkResponse("GetFolder", resp)
}

// MailboxAddress returns the SMTP address the configured credentials act as:
// Mailbox when set, otherwise Username when it looks like an address.
func (c *Config) MailboxAddress() string {
	if c.Mailbox != "" {
		return c.Mailbox
	}
	if strings.Contains(c.Username, "@") && !strings.Contains(c.Username, `\`) {
		return c.Username
	}
	return ""
}

// ResponseError is an EWS response message whose ResponseClass is not Success.
type ResponseError struct {
	Operation string
	Class     string
	Code      string
	Text      string
}

func (e *ResponseError) Error() string {
	if e.Text == "" {
		return fmt.Sprintf("EWS %s: %s", e.Operation, e.Code)
	}
	return fmt.Sprintf("EWS %s: %s: %s", e.Operation, e.Code, e.Text)
}

// checkResponse finds every EWS response message (any element carrying a
// ResponseClass attribute) and returns a *ResponseError for the first one
// that is not "Success". A SOAP fault is reported as well. A body with no
// response message at all is an error.
func checkResponse(operation string, body []byte) error {
	dec := xml.NewDecoder(bytes.NewReader(body))
	found := false
	var cur *ResponseError
	var field string
	var faultString string
	inFault := false
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("EWS %s: parse response: %w", operation, err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Local == "Fault" {
				inFault = true
			}
			for _, a := range t.Attr {
				if a.Name.Local == "ResponseClass" {
					found = true
					if a.Value != "Success" && cur == nil {
						cur = &ResponseError{Operation: operation, Class: a.Value}
					}
				}
			}
			field = t.Name.Local
		case xml.CharData:
			text := strings.TrimSpace(string(t))
			if text == "" {
				continue
			}
			if inFault && field == "faultstring" {
				faultString = text
			}
			if cur != nil {
				switch field {
				case "ResponseCode":
					if cur.Code == "" {
						cur.Code = text
					}
				case "MessageText":
					if cur.Text == "" {
						cur.Text = text
					}
				}
			}
		case xml.EndElement:
			field = ""
		}
	}
	if cur != nil {
		return cur
	}
	if faultString != "" {
		return &ResponseError{Operation: operation, Class: "Fault", Code: "SOAPFault", Text: faultString}
	}
	if !found {
		return fmt.Errorf("EWS %s: no response message in reply", operation)
	}
	return nil
}

// distinguishedFolders are the well-known folder names EWS accepts as
// DistinguishedFolderId (lower-case).
var distinguishedFolders = map[string]string{
	"inbox":        "inbox",
	"junkemail":    "junkemail",
	"junk":         "junkemail",
	"deleteditems": "deleteditems",
	"sentitems":    "sentitems",
	"drafts":       "drafts",
	"outbox":       "outbox",
	"calendar":     "calendar",
	"archive":      "archive",
}

// folderIDXML returns the folder element for a folder name: a well-known
// name (inbox, junkemail, ...) becomes a DistinguishedFolderId, anything else
// is used as an EWS FolderId.
func folderIDXML(folder string) string {
	name := strings.ToLower(strings.TrimSpace(folder))
	if name == "" {
		name = "inbox"
	}
	if id, ok := distinguishedFolders[name]; ok {
		return fmt.Sprintf(`<t:DistinguishedFolderId Id="%s"/>`, id)
	}
	return fmt.Sprintf(`<t:FolderId Id="%s"/>`, xmlEscape(strings.TrimSpace(folder)))
}
