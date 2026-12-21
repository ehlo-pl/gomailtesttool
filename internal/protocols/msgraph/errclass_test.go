package msgraph

import (
	"errors"
	"testing"

	"github.com/ehlo-pl/gomailtesttool/internal/common/errclass"
	"github.com/microsoftgraph/msgraph-sdk-go/models/odataerrors"
)

func TestEnrichGraphAPIErrorKind(t *testing.T) {
	for status, want := range map[int]errclass.Kind{
		401: errclass.Auth, 403: errclass.Access, 404: errclass.Unknown,
	} {
		base := odataerrors.NewODataError()
		base.ResponseStatusCode = status
		main, code, message := odataerrors.NewMainError(), "TestCode", "test message"
		main.SetCode(&code)
		main.SetMessage(&message)
		base.SetErrorEscaped(main)
		err := enrichGraphAPIError(base, nil, "test")
		if kind, _ := errclass.Classify(err); kind != want {
			t.Errorf("status %d: kind %q, want %q", status, kind, want)
		}
		var got *odataerrors.ODataError
		if !errors.As(err, &got) || got != base {
			t.Errorf("status %d: original error lost", status)
		}
	}
}
