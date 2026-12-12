package routes

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestValidateAndCorrectifySearchTerm(t *testing.T) {
	cases := map[string]string{
		"hello world":             "hello world",
		"Mobiili-Blogs":           "Mobiili-Blogs",
		"äöåÄÖÅ 123":              "äöåÄÖÅ 123",
		`<script>x</scr` + "ipt>": "scriptxscript",
		"foo$bar":                 "foobar",
		"\"quoted\"":              "quoted",
		"":                        "",
	}
	for input, want := range cases {
		if got := ValidateAndCorrectifySearchTerm(input); got != want {
			t.Errorf("ValidateAndCorrectifySearchTerm(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestBuildSearchQuery(t *testing.T) {
	cases := map[string]string{
		"traffic,climate":   `"traffic" "climate"`,
		"traffic":           `"traffic"`,
		"traffic,":          `"traffic"`,
		",,":                "",
		"":                  "",
		"a b,c":             `"a b" "c"`,
		`ev!il,"<img oner"`: `"evil" "img oner"`,
	}
	for input, want := range cases {
		if got := BuildSearchQuery(input); got != want {
			t.Errorf("BuildSearchQuery(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestParsePage(t *testing.T) {
	cases := []struct {
		input      string
		wantPage   int
		wantStatus int
	}{
		{"0", 0, http.StatusOK},
		{"42", 42, http.StatusOK},
		{"998", 998, http.StatusOK},
		{"999", 0, http.StatusBadRequest},
		{"-1", 0, http.StatusBadRequest},
		{"abc", 0, http.StatusBadRequest},
		{"", 0, http.StatusOK}, // bare /fi and /fi/search mean page 0
		{"abc", 0, http.StatusBadRequest},
		{" 1", 0, http.StatusBadRequest},
	}
	for _, tc := range cases {
		page, status := parsePage(tc.input)
		if page != tc.wantPage || status != tc.wantStatus {
			t.Errorf("parsePage(%q) = (%d, %d), want (%d, %d)",
				tc.input, page, status, tc.wantPage, tc.wantStatus)
		}
	}
}

func TestFirstForwardedFor(t *testing.T) {
	cases := map[string]string{
		"":                             "",
		"203.0.113.7":                  "203.0.113.7",
		" 203.0.113.7 , 198.51.100.1 ": "203.0.113.7",
		"192.0.2.1, 203.0.113.9":       "192.0.2.1",
		"garbage, 203.0.113.5":         "203.0.113.5",
		"not-an-ip":                    "",
		"2001:db8::1, 192.0.2.2":       "2001:db8::1",
	}
	for in, want := range cases {
		if got := firstForwardedFor(in); got != want {
			t.Errorf("firstForwardedFor(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestTrustedClientIP(t *testing.T) {
	// Behind a private proxy the forwarding header is believed.
	r := httptest.NewRequest(http.MethodGet, "/fi", nil)
	r.RemoteAddr = "192.168.0.1:43210"
	r.Header.Set("X-Forwarded-For", "203.0.113.7")
	if got := TrustedClientIP(r); got != "203.0.113.7" {
		t.Errorf("proxy path = %q, want the forwarded client", got)
	}

	// Direct from the open internet the header is ignored (spoofable).
	r = httptest.NewRequest(http.MethodGet, "/fi", nil)
	r.RemoteAddr = "203.0.113.99:43210"
	r.Header.Set("X-Forwarded-For", "1.2.3.4")
	if got := TrustedClientIP(r); got != "203.0.113.99" {
		t.Errorf("direct path = %q, want the peer, not the forged header", got)
	}

	// X-Real-IP is used when X-Forwarded-For is absent.
	r = httptest.NewRequest(http.MethodGet, "/fi", nil)
	r.RemoteAddr = "127.0.0.1:1234"
	r.Header.Set("X-Real-IP", "198.51.100.4")
	if got := TrustedClientIP(r); got != "198.51.100.4" {
		t.Errorf("real-ip path = %q, want the header value", got)
	}

	// Private peer with no headers: the peer itself.
	r = httptest.NewRequest(http.MethodGet, "/fi", nil)
	r.RemoteAddr = "192.168.0.1:43210"
	if got := TrustedClientIP(r); got != "192.168.0.1" {
		t.Errorf("no-header path = %q, want the peer", got)
	}
}
