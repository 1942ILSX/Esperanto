package web

import (
	"bytes"
	"encoding/json"
	"io"
	"net/netip"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/1942ILSX/Esperanto/internal/core"
)

func FuzzParseOrigin(f *testing.F) {
	seeds := []string{
		"https://example.com",
		"https://EXAMPLE.COM:443/",
		"https://esp.example.org:8443",
		"http://127.0.0.1:8080",
		"http://127.0.0.1:80/",
		"http://[::1]:9090",
		"http://example.com",
		"http://localhost:8080",
		"https://secretuser:secretpass@example.com",
		"https://example.com/path",
		"https://example.com?token=secret",
		"https://example.com#frag",
		"https://example.com/%2f",
		"https://example.com:0",
		"https://example.com:0443",
		"https://example.com:",
		"ftp://example.com",
		"",
		"://broken",
	}
	for _, s := range seeds {
		f.Add(s)
	}

	const wantErrMsg = "expected an HTTPS origin or HTTP on a loopback IP, without credentials, path, query or fragment"
	f.Fuzz(func(t *testing.T, raw string) {
		u, err := ParseOrigin(raw)
		if err != nil {
			if u != nil {
				t.Fatalf("ParseOrigin(%q) returned non-nil URL alongside error", raw)
			}
			if err.Error() != wantErrMsg {
				t.Fatalf("ParseOrigin(%q) returned non-constant error message: %q", raw, err.Error())
			}
			return
		}
		if u == nil {
			t.Fatalf("ParseOrigin(%q) returned nil URL with nil error", raw)
		}
		if u.User != nil || u.Path != "" || u.RawPath != "" || u.RawQuery != "" || u.Fragment != "" {
			t.Fatalf("ParseOrigin(%q) returned unexpected URL components: %#v", raw, u)
		}
		host := u.Hostname()
		if host == "" {
			t.Fatalf("ParseOrigin(%q) returned empty hostname", raw)
		}
		if u.Host != strings.ToLower(u.Host) || strings.HasSuffix(u.Host, ":") {
			t.Fatalf("ParseOrigin(%q) returned unnormalized host %q", raw, u.Host)
		}
		ip, ipErr := netip.ParseAddr(host)
		if u.Scheme != "https" && (u.Scheme != "http" || ipErr != nil || !ip.IsLoopback()) {
			t.Fatalf("ParseOrigin(%q) violated scheme/loopback invariant: scheme=%q host=%q", raw, u.Scheme, host)
		}
	})
}

func FuzzDecodeJSON(f *testing.F) {
	seeds := [][]byte{
		[]byte(`{"op":"brief"}`),
		[]byte(`  {"op":"post","body":"hello"}  ` + "\r\n"),
		[]byte(`null`),
		[]byte(`[]`),
		[]byte(`""`),
		[]byte(`123`),
		[]byte(`{"op":"brief"} {}`),
		[]byte(`{"op":"brief"} null`),
		[]byte(`{"op":"brief","unknown":1}`),
		[]byte("{\"op\":\"\xff\"}"),
		[]byte(``),
		[]byte(`   `),
		[]byte(`{"op":"post","body":"` + strings.Repeat("a", 300) + `"}`),
	}
	for _, s := range seeds {
		f.Add(s)
	}

	const fuzzLimit = 256
	f.Fuzz(func(t *testing.T, data []byte) {
		var req core.Request
		err := decode(bytes.NewReader(data), fuzzLimit, &req)
		if len(data) > fuzzLimit {
			if err == nil || err.Code != core.ErrTooLarge {
				t.Fatalf("expected ErrTooLarge for %d-byte payload (limit %d), got %+v", len(data), fuzzLimit, err)
			}
			return
		}
		if err != nil {
			return
		}
		if !utf8.Valid(data) {
			t.Fatalf("decode accepted invalid UTF-8: %q", data)
		}
		trimmed := bytes.Trim(data, " \t\r\n")
		if len(trimmed) == 0 || trimmed[0] != '{' {
			t.Fatalf("decode accepted non-object JSON: %q", data)
		}
		d := json.NewDecoder(bytes.NewReader(trimmed))
		d.DisallowUnknownFields()
		var check core.Request
		if derr := d.Decode(&check); derr != nil || d.InputOffset() != int64(len(trimmed)) {
			t.Fatalf("decode accepted malformed or trailing JSON: %q (err=%v offset=%d len=%d)", data, derr, d.InputOffset(), len(trimmed))
		}
		if eofErr := d.Decode(&struct{}{}); eofErr != io.EOF {
			t.Fatalf("decode accepted trailing token: %q (err=%v)", data, eofErr)
		}
		// Any trailing bytes appended to a valid object must be rejected.
		for _, suffix := range []string{" {}", " null", " x", " 0"} {
			withTrailing := append(append([]byte(nil), data...), suffix...)
			var req2 core.Request
			if terr := decode(bytes.NewReader(withTrailing), int64(len(withTrailing)), &req2); terr == nil {
				t.Fatalf("decode accepted trailing bytes %q on %q", suffix, data)
			}
		}
	})
}
