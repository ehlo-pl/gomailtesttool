package gmail

import (
	"errors"
	"testing"

	"github.com/ehlo-pl/gomailtesttool/internal/common/errclass"
	"google.golang.org/api/googleapi"
)

func TestEnrichGmailAPIErrorKind(t *testing.T) {
	cases := []struct {
		err  error
		want errclass.Kind
	}{
		{&googleapi.Error{Code: 401}, errclass.Access},
		{&googleapi.Error{Code: 403}, errclass.Access},
		{&googleapi.Error{Code: 404}, errclass.Unknown},
		{errors.New(`oauth2: "unauthorized_client"`), errclass.Auth},
	}
	for _, c := range cases {
		if kind, _ := errclass.Classify(enrichGmailAPIError(c.err, "test")); kind != c.want {
			t.Errorf("%v: kind %q, want %q", c.err, kind, c.want)
		}
	}
}
