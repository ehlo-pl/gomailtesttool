package cli

import (
	"testing"

	"github.com/ehlo-pl/gomailtesttool/internal/common/endpoint"
)

// 'address' is the mail address of the mailbox, not a server to connect to.
func TestEndpointAddressIsNotAServer(t *testing.T) {
	ep := &endpoint.Endpoint{Name: "x", Settings: map[string]any{"host": "mail.example.com", "address": "you@example.com"}}
	for name, got := range map[string]string{
		"imap": imapConfig(ep).ConnectAddress, "pop3": pop3Config(ep).ConnectAddress, "jmap": jmapConfig(ep).ConnectAddress,
	} {
		if got != "" {
			t.Errorf("%s connects to %q", name, got)
		}
	}
}
