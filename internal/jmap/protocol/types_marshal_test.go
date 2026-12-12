package protocol

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ehlo-pl/gomailtesttool/internal/common/email"
)

func TestEmailCreateMarshalHeaders(t *testing.T) {
	data, err := json.Marshal(EmailCreate{Subject: "s", Headers: []email.Header{{Name: "X-Testing", Value: "true HOST1"}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"header:X-Testing:asText":"true HOST1"`, `"subject":"s"`} {
		if !strings.Contains(string(data), want) {
			t.Errorf("JSON %s lacks %s", data, want)
		}
	}
}
