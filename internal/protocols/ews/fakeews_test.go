package ews

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// fakeEWS is a TLS test server that answers EWS SOAP requests through a
// handler per operation (FindItem, GetItem, CreateItem, ...). It records
// every request body.
type fakeEWS struct {
	t        *testing.T
	srv      *httptest.Server
	mu       sync.Mutex
	requests []string
	handlers map[string]func(body string) string
}

// soapOK wraps a SOAP body in an envelope.
func soapOK(inner string) string {
	return `<?xml version="1.0" encoding="utf-8"?>
<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/">
<s:Body xmlns:m="http://schemas.microsoft.com/exchange/services/2006/messages" xmlns:t="http://schemas.microsoft.com/exchange/services/2006/types">` + inner + `</s:Body></s:Envelope>`
}

func newFakeEWS(t *testing.T) *fakeEWS {
	t.Helper()
	f := &fakeEWS{t: t, handlers: map[string]func(string) string{}}
	f.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body := string(b)
		f.mu.Lock()
		f.requests = append(f.requests, body)
		f.mu.Unlock()
		for op, h := range f.handlers {
			if strings.Contains(body, "<m:"+op) || strings.Contains(body, "<a:"+op) {
				w.Header().Set("Content-Type", "text/xml; charset=utf-8")
				_, _ = io.WriteString(w, h(body))
				return
			}
		}
		http.Error(w, "unexpected request", http.StatusInternalServerError)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeEWS) on(op string, h func(body string) string) { f.handlers[op] = h }

func (f *fakeEWS) bodies() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.requests...)
}

// config returns a Basic-auth config pointing at the fake server.
func (f *fakeEWS) config() *Config {
	host, portStr, _ := net.SplitHostPort(strings.TrimPrefix(f.srv.URL, "https://"))
	port, _ := strconv.Atoi(portStr)
	return &Config{
		Host:       host,
		Port:       port,
		Username:   "user@contoso.com",
		Password:   "secret",
		AuthMethod: "auto",
		SkipVerify: true,
		TLSVersion: "1.2",
	}
}
