package probe

import (
	"bytes"
	"net/mail"
	"strconv"
	"strings"
)

// Exchange transport headers that show how a message was attributed when it
// crossed from one premises to the other in a hybrid deployment. A message
// sent between on-premises Exchange and Exchange Online over correctly
// configured hybrid connectors (TLS with the hybrid certificate) is
// authenticated as Internal; Anonymous means it was treated like Internet
// mail (wrong connector, certificate or TlsCertificateName mismatch).
const (
	HeaderAuthAs        = "X-MS-Exchange-Organization-AuthAs"
	HeaderAuthSource    = "X-MS-Exchange-Organization-AuthSource"
	HeaderAuthMechanism = "X-MS-Exchange-Organization-AuthMechanism"
	HeaderSCL           = "X-MS-Exchange-Organization-SCL"
	HeaderCrossTenantID = "X-MS-Exchange-CrossTenant-Id"
)

// ExchangeInfo holds the Exchange attribution headers of a delivered message.
// Empty fields mean the header was not present in the delivered copy.
type ExchangeInfo struct {
	AuthAs        string `json:"auth_as,omitempty"`
	AuthSource    string `json:"auth_source,omitempty"`
	AuthMechanism string `json:"auth_mechanism,omitempty"`
	// SCL is the spam confidence level; HasSCL is false when the header is
	// missing. -1 means the message bypassed filtering (internal mail).
	SCL           int    `json:"scl"`
	HasSCL        bool   `json:"has_scl"`
	CrossTenantID string `json:"cross_tenant_id,omitempty"`
}

// Internal reports AuthAs: Internal.
func (e ExchangeInfo) Internal() bool { return strings.EqualFold(e.AuthAs, "Internal") }

// Header returns all values of the named header of raw in order (topmost
// first), unfolded and trimmed. The body is not parsed.
func Header(raw []byte, name string) []string {
	msg, err := mail.ReadMessage(bytes.NewReader(headerBlock(raw)))
	if err != nil {
		return nil
	}
	vals := msg.Header[textprotoKey(name)]
	out := make([]string, 0, len(vals))
	for _, v := range vals {
		out = append(out, strings.Join(strings.Fields(v), " "))
	}
	return out
}

// Exchange extracts the Exchange attribution headers of raw. When a header
// occurs more than once, the topmost (last added) value wins.
func Exchange(raw []byte) ExchangeInfo {
	var e ExchangeInfo
	msg, err := mail.ReadMessage(bytes.NewReader(headerBlock(raw)))
	if err != nil {
		return e
	}
	h := msg.Header
	first := func(name string) string { return strings.TrimSpace(h.Get(name)) }
	e.AuthAs = first(HeaderAuthAs)
	e.AuthSource = first(HeaderAuthSource)
	e.AuthMechanism = first(HeaderAuthMechanism)
	e.CrossTenantID = first(HeaderCrossTenantID)
	if s := first(HeaderSCL); s != "" {
		if n, err := strconv.Atoi(s); err == nil {
			e.SCL, e.HasSCL = n, true
		}
	}
	return e
}

// textprotoKey canonicalizes a header name the way net/mail stores it.
func textprotoKey(name string) string {
	parts := strings.Split(strings.ToLower(strings.TrimSpace(name)), "-")
	for i, p := range parts {
		if p != "" {
			parts[i] = strings.ToUpper(p[:1]) + p[1:]
		}
	}
	return strings.Join(parts, "-")
}
