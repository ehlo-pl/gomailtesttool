package ews

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ehlo-pl/gomailtesttool/internal/common/fetch"
	"github.com/ehlo-pl/gomailtesttool/internal/common/send"
)

func TestPrepareConfig(t *testing.T) {
	cases := []struct {
		name     string
		cfg      Config
		wantErr  string
		wantAuth string
	}{
		{"no host", Config{Username: "u", Password: "p"}, "'host' is required", ""},
		{"ntlm from domain", Config{Host: "mail.contoso.com", Username: `CONTOSO\u`, Password: "p"}, "", "NTLM"},
		{"basic from upn", Config{Host: "mail.contoso.com", Username: "u@contoso.com", Password: "p"}, "", "Basic"},
		{"bearer", Config{Host: "mail.contoso.com", AccessToken: "tok"}, "", "Bearer"},
		{"no password", Config{Host: "mail.contoso.com", Username: "u@contoso.com"}, "'password' is required", ""},
		{"bad method", Config{Host: "mail.contoso.com", Username: "u", Password: "p", AuthMethod: "Kerberos"}, "unsupported auth method", ""},
		{"path retarget", Config{Host: "mail.contoso.com", Username: "u", Password: "p", EWSPath: "@evil.example/EWS/Exchange.asmx"}, "invalid ewspath", ""},
		{"http without opt-in", Config{Host: "mail.contoso.com", Port: 80, Username: "u", Password: "p"}, "port 80", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := tc.cfg
			err := PrepareConfig(&cfg)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if cfg.AuthMethod != tc.wantAuth {
				t.Errorf("AuthMethod = %q, want %q", cfg.AuthMethod, tc.wantAuth)
			}
			if cfg.Port != 443 || cfg.EWSPath == "" {
				t.Errorf("defaults not applied: port %d path %q", cfg.Port, cfg.EWSPath)
			}
		})
	}
}

func TestPrepareConfigAllowsHTTPWhenAsked(t *testing.T) {
	cfg := Config{Host: "mail.contoso.com", Port: 80, Username: "u@contoso.com", Password: "p", AllowInsecureAuth: true}
	if err := PrepareConfig(&cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Port != 80 || cfg.AuthMethod != "Basic" {
		t.Fatalf("port %d auth %s", cfg.Port, cfg.AuthMethod)
	}
}

func TestCheckResponse(t *testing.T) {
	ok := soapOK(`<m:CreateItemResponse><m:ResponseMessages><m:CreateItemResponseMessage ResponseClass="Success"><m:ResponseCode>NoError</m:ResponseCode></m:CreateItemResponseMessage></m:ResponseMessages></m:CreateItemResponse>`)
	if err := checkResponse("CreateItem", []byte(ok)); err != nil {
		t.Fatalf("success: %v", err)
	}
	bad := soapOK(`<m:CreateItemResponse><m:ResponseMessages><m:CreateItemResponseMessage ResponseClass="Error"><m:MessageText>Access is denied.</m:MessageText><m:ResponseCode>ErrorAccessDenied</m:ResponseCode></m:CreateItemResponseMessage></m:ResponseMessages></m:CreateItemResponse>`)
	err := checkResponse("CreateItem", []byte(bad))
	var re *ResponseError
	if !errors.As(err, &re) || re.Code != "ErrorAccessDenied" || re.Text != "Access is denied." {
		t.Fatalf("error = %#v", err)
	}
	fault := soapOK(`<s:Fault><faultcode>a:ErrorSchemaValidation</faultcode><faultstring>The request failed schema validation</faultstring></s:Fault>`)
	if err := checkResponse("FindItem", []byte(fault)); err == nil || !strings.Contains(err.Error(), "schema validation") {
		t.Fatalf("fault = %v", err)
	}
	if err := checkResponse("X", []byte(soapOK(""))); err == nil {
		t.Fatal("empty body must be an error")
	}
}

func TestFolderIDXML(t *testing.T) {
	if got := folderIDXML(""); got != `<t:DistinguishedFolderId Id="inbox"/>` {
		t.Errorf("empty = %s", got)
	}
	if got := folderIDXML("Junk"); got != `<t:DistinguishedFolderId Id="junkemail"/>` {
		t.Errorf("junk = %s", got)
	}
	if got := folderIDXML("AAMk<x>"); got != `<t:FolderId Id="AAMk&lt;x&gt;"/>` {
		t.Errorf("id = %s", got)
	}
}

func TestBuildReceivedRestriction(t *testing.T) {
	if got := buildReceivedRestriction(time.Time{}, time.Time{}); got != "" {
		t.Errorf("none = %q", got)
	}
	since := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	one := buildReceivedRestriction(since, time.Time{})
	if !strings.Contains(one, `IsGreaterThanOrEqualTo`) || strings.Contains(one, "<t:And>") || !strings.Contains(one, "2026-12-01T10:00:00Z") {
		t.Errorf("since = %s", one)
	}
	both := buildReceivedRestriction(since, since.Add(time.Hour))
	if !strings.Contains(both, "<t:And>") || !strings.Contains(both, "IsLessThan") {
		t.Errorf("both = %s", both)
	}
}

func TestSendRaw(t *testing.T) {
	f := newFakeEWS(t)
	f.on("CreateItem", func(string) string {
		return soapOK(`<m:CreateItemResponse><m:ResponseMessages><m:CreateItemResponseMessage ResponseClass="Success"><m:ResponseCode>NoError</m:ResponseCode><m:Items/></m:CreateItemResponseMessage></m:ResponseMessages></m:CreateItemResponse>`)
	})
	s, err := OpenSender(context.Background(), f.config(), nil)
	if err != nil {
		t.Fatal(err)
	}
	raw := []byte("From: a@contoso.com\r\nTo: b@contoso.com\r\nSubject: hi\r\n\r\nbody\r\n")
	res, err := s.Send(context.Background(), send.Message{Raw: raw})
	if err != nil {
		t.Fatal(err)
	}
	if res.ServerResponse == "" {
		t.Error("no server response")
	}
	body := f.bodies()[0]
	if !strings.Contains(body, `MessageDisposition="SendOnly"`) {
		t.Errorf("disposition missing: %s", body)
	}
	if !strings.Contains(body, base64.StdEncoding.EncodeToString(raw)) {
		t.Error("MIME content missing")
	}
	if _, err := s.Send(context.Background(), send.Message{}); err == nil {
		t.Error("empty message must fail")
	}
}

func TestSendRawError(t *testing.T) {
	f := newFakeEWS(t)
	f.on("CreateItem", func(string) string {
		return soapOK(`<m:CreateItemResponse><m:ResponseMessages><m:CreateItemResponseMessage ResponseClass="Error"><m:MessageText>quota</m:MessageText><m:ResponseCode>ErrorQuotaExceeded</m:ResponseCode></m:CreateItemResponseMessage></m:ResponseMessages></m:CreateItemResponse>`)
	})
	cfg := f.config()
	cfg.SaveToSent = true
	s, err := OpenSender(context.Background(), cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.Send(context.Background(), send.Message{Raw: []byte("Subject: x\r\n\r\n")})
	if err == nil || !strings.Contains(err.Error(), "ErrorQuotaExceeded") {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(f.bodies()[0], "SendAndSaveCopy") {
		t.Error("SaveToSent ignored")
	}
}

// findPage renders a FindItem response page.
func findPage(offset int, last bool, items ...string) string {
	return soapOK(fmt.Sprintf(`<m:FindItemResponse><m:ResponseMessages><m:FindItemResponseMessage ResponseClass="Success"><m:ResponseCode>NoError</m:ResponseCode><m:RootFolder IndexedPagingOffset="%d" TotalItemsInView="3" IncludesLastItemInRange="%t"><t:Items>%s</t:Items></m:RootFolder></m:FindItemResponseMessage></m:ResponseMessages></m:FindItemResponse>`,
		offset, last, strings.Join(items, "")))
}

func item(kind, id, subject, received string) string {
	return fmt.Sprintf(`<t:%s><t:ItemId Id="%s" ChangeKey="ck"/><t:Subject>%s</t:Subject><t:DateTimeReceived>%s</t:DateTimeReceived></t:%s>`, kind, id, subject, received, kind)
}

func TestFetchRawPaging(t *testing.T) {
	f := newFakeEWS(t)
	f.on("FindItem", func(body string) string {
		if strings.Contains(body, `Offset="0"`) {
			return findPage(2, false,
				item("Message", "id1", "[TMF] a", "2026-12-01T10:00:00Z"),
				item("ReportItem", "id2", "Undeliverable: x", "2026-12-01T10:01:00Z"))
		}
		return findPage(3, true, item("Message", "id3", "[TMF] b", "2026-12-01T10:02:00Z"))
	})
	f.on("GetItem", func(body string) string {
		id := "id1"
		for _, c := range []string{"id1", "id2", "id3"} {
			if strings.Contains(body, `"`+c+`"`) {
				id = c
			}
		}
		mime := base64.StdEncoding.EncodeToString([]byte("Subject: " + id + "\r\n\r\nx"))
		return soapOK(`<m:GetItemResponse><m:ResponseMessages><m:GetItemResponseMessage ResponseClass="Success"><m:ResponseCode>NoError</m:ResponseCode><m:Items><t:Message><t:MimeContent CharacterSet="UTF-8">` + mime + `</t:MimeContent></t:Message></m:Items></m:GetItemResponseMessage></m:ResponseMessages></m:GetItemResponse>`)
	})
	f.on("DeleteItem", func(string) string {
		return soapOK(`<m:DeleteItemResponse><m:ResponseMessages><m:DeleteItemResponseMessage ResponseClass="Success"><m:ResponseCode>NoError</m:ResponseCode></m:DeleteItemResponseMessage></m:ResponseMessages></m:DeleteItemResponse>`)
	})

	sess, err := OpenFetchSession(context.Background(), f.config(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sess.Close() }()

	var keys []string
	err = sess.Fetch(context.Background(), fetch.Criteria{
		Folder:  "junkemail",
		Subject: "[tmf]",
		Since:   time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
		SkipKey: func(k string) bool { return k == "nope" },
	}, func(_ context.Context, m fetch.RawMessage) error {
		keys = append(keys, m.Key)
		if !strings.HasPrefix(string(m.Raw), "Subject: "+m.Key) {
			t.Errorf("raw for %s = %q", m.Key, m.Raw)
		}
		if m.Received.IsZero() {
			t.Errorf("no received time for %s", m.Key)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(keys, ",") != "id1,id3" {
		t.Fatalf("keys = %v", keys)
	}
	first := f.bodies()[0]
	if !strings.Contains(first, `<t:DistinguishedFolderId Id="junkemail"/>`) || !strings.Contains(first, "IsGreaterThanOrEqualTo") {
		t.Errorf("FindItem body: %s", first)
	}
	if err := sess.Delete(context.Background(), "id1"); err != nil {
		t.Fatal(err)
	}

	// Max and ErrStop end the fetch early.
	n := 0
	err = sess.Fetch(context.Background(), fetch.Criteria{Max: 1}, func(context.Context, fetch.RawMessage) error { n++; return nil })
	if err != nil || n != 1 {
		t.Fatalf("max: n=%d err=%v", n, err)
	}
	n = 0
	err = sess.Fetch(context.Background(), fetch.Criteria{}, func(context.Context, fetch.RawMessage) error { n++; return fetch.ErrStop })
	if err != nil || n != 1 {
		t.Fatalf("stop: n=%d err=%v", n, err)
	}
}

func TestFetchRawFindError(t *testing.T) {
	f := newFakeEWS(t)
	f.on("FindItem", func(string) string {
		return soapOK(`<m:FindItemResponse><m:ResponseMessages><m:FindItemResponseMessage ResponseClass="Error"><m:MessageText>The specified folder could not be found in the store.</m:MessageText><m:ResponseCode>ErrorFolderNotFound</m:ResponseCode></m:FindItemResponseMessage></m:ResponseMessages></m:FindItemResponse>`)
	})
	sess, err := OpenFetchSession(context.Background(), f.config(), nil)
	if err != nil {
		t.Fatal(err)
	}
	err = sess.Fetch(context.Background(), fetch.Criteria{Folder: "AAMkbogus"}, func(context.Context, fetch.RawMessage) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "ErrorFolderNotFound") {
		t.Fatalf("err = %v", err)
	}
}

func TestOpenFetchSessionVerifies(t *testing.T) {
	f := newFakeEWS(t)
	f.on("GetFolder", func(string) string {
		return soapOK(`<m:GetFolderResponse><m:ResponseMessages><m:GetFolderResponseMessage ResponseClass="Error"><m:MessageText>The specified object was not found in the store.</m:MessageText><m:ResponseCode>ErrorNonExistentMailbox</m:ResponseCode></m:GetFolderResponseMessage></m:ResponseMessages></m:GetFolderResponse>`)
	})
	if _, err := OpenFetchSession(context.Background(), f.config(), nil); err == nil || !strings.Contains(err.Error(), "ErrorNonExistentMailbox") {
		t.Fatalf("err = %v", err)
	}
	if _, err := OpenSender(context.Background(), f.config(), nil); err == nil {
		t.Fatal("sender opened despite failed logon")
	}
}
