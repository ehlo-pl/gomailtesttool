package ews

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"

	"github.com/ehlo-pl/gomailtesttool/internal/common/send"
)

// createItemMIMESOAPBodyFmt submits a complete RFC 5322 message. Exchange
// takes the recipients from the To/Cc/Bcc headers of the MIME content.
// Args: MessageDisposition (SendOnly|SendAndSaveCopy), base64 MIME.
const createItemMIMESOAPBodyFmt = `    <m:CreateItem MessageDisposition="%s">
      <m:Items>
        <t:Message>
          <t:MimeContent CharacterSet="UTF-8">%s</t:MimeContent>
        </t:Message>
      </m:Items>
    </m:CreateItem>`

// rawSender implements send.Sender over EWS (on-premises Exchange).
type rawSender struct {
	client *EWSClient
	config *Config
	log    *slog.Logger
}

// OpenSender returns a quiet sender that submits ready-made messages as the
// mailbox of the configured credentials (config.Mailbox, when set, is only
// sent as the X-AnchorMailbox routing hint; there is no impersonation). The message is sent with SendOnly unless
// config.SaveToSent is set. The credentials are verified before returning.
func OpenSender(ctx context.Context, config *Config, log *slog.Logger) (send.Sender, error) {
	if err := PrepareConfig(config); err != nil {
		return nil, err
	}
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	client, err := NewEWSClient(config)
	if err != nil {
		return nil, err
	}
	if err := verifyClient(ctx, client); err != nil {
		return nil, err
	}
	return &rawSender{client: client, config: config, log: log}, nil
}

// buildSendMIMEBody returns the CreateItem body for raw.
func buildSendMIMEBody(raw []byte, saveCopy bool) string {
	disposition := "SendOnly"
	if saveCopy {
		disposition = "SendAndSaveCopy"
	}
	return fmt.Sprintf(createItemMIMESOAPBodyFmt, disposition, base64.StdEncoding.EncodeToString(raw))
}

// Send submits m.Raw. The envelope fields of m are ignored: Exchange sends as
// the authenticated mailbox and reads the recipients from the headers.
func (s *rawSender) Send(ctx context.Context, m send.Message) (send.Result, error) {
	res := send.Result{RemoteHost: s.config.Host, TLSVersion: "TLS"}
	if s.config.Port == 80 {
		res.TLSVersion = ""
	}
	if len(m.Raw) == 0 {
		return res, errors.New("ews: empty message")
	}
	resp, err := s.client.SendSOAP(ctx, buildSendMIMEBody(m.Raw, s.config.SaveToSent))
	if err != nil {
		return res, fmt.Errorf("ews CreateItem on %s: %w", s.config.Host, err)
	}
	if err := checkResponse("CreateItem", resp); err != nil {
		return res, err
	}
	res.ServerResponse = "CreateItem Success"
	s.log.Debug("ews message accepted", "host", s.config.Host, "user", s.config.Username)
	return res, nil
}

func (s *rawSender) Close() error { return nil }
