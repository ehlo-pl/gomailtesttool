package probe

import (
	"strings"
	"testing"
	"time"
)

const deliveredHybrid = "Received: from EX01.contoso.local (10.0.0.5) by ex02.contoso.local\r\n" +
	" (10.0.0.6) with Microsoft SMTP Server; Mon, 14 Dec 2026 10:00:05 +0000\r\n" +
	"X-MS-Exchange-Organization-AuthAs: Internal\r\n" +
	"X-MS-Exchange-Organization-AuthSource: AM0PR01MB1234.eurprd01.prod.exchangelabs.com\r\n" +
	"X-MS-Exchange-Organization-AuthMechanism: 04\r\n" +
	"X-MS-Exchange-Organization-SCL: -1\r\n" +
	"X-Custom: one\r\n" +
	"X-Custom: two\r\n" +
	"Subject: hi\r\n\r\nbody\r\nX-MS-Exchange-Organization-AuthAs: Anonymous\r\n"

func TestExchange(t *testing.T) {
	e := Exchange([]byte(deliveredHybrid))
	if !e.Internal() || e.AuthMechanism != "04" || !strings.HasPrefix(e.AuthSource, "AM0PR01") {
		t.Fatalf("info = %+v", e)
	}
	if !e.HasSCL || e.SCL != -1 {
		t.Errorf("scl = %d %v", e.SCL, e.HasSCL)
	}
	anon := Exchange([]byte("X-MS-Exchange-Organization-AuthAs: Anonymous\r\nSubject: x\r\n\r\n"))
	if anon.Internal() || anon.AuthAs != "Anonymous" || anon.HasSCL {
		t.Errorf("anon = %+v", anon)
	}
	if none := Exchange([]byte("not a message")); none.AuthAs != "" {
		t.Errorf("garbage = %+v", none)
	}
}

func TestHeader(t *testing.T) {
	if got := Header([]byte(deliveredHybrid), "x-custom"); strings.Join(got, ",") != "one,two" {
		t.Errorf("x-custom = %v", got)
	}
	got := Header([]byte(deliveredHybrid), "received")
	if len(got) != 1 || strings.Contains(got[0], "\n") {
		t.Errorf("received = %q", got)
	}
	if got := Header([]byte(deliveredHybrid), "x-missing"); len(got) != 0 {
		t.Errorf("missing = %v", got)
	}
}

func TestBuildAs(t *testing.T) {
	raw, _, err := BuildAs("hybridtest", "m1", strings.Repeat("a", 32), "op1@contoso.com", []string{"cl1@contoso.com"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "sent by hybridtest") {
		t.Error("tool name missing in body")
	}
	f, ok := Match(raw)
	if !ok || f.Flow != "m1" {
		t.Fatalf("match = %+v %v", f, ok)
	}
}
