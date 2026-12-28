package speech

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCheckBase(t *testing.T) {
	for _, base := range []string{
		"", "  ", DefaultBase, "https://speech.example/v1", "HTTPS://speech.example", "https://8.8.8.8/v1",
		" http://192.168.1.20:8000/v1 ", "http://10.0.0.5", "http://172.16.0.1", "http://172.31.255.255",
		"http://127.0.0.1:8880/v1", "http://169.254.3.4", "http://[::1]:8000/v1", "http://[fd12:3456::1]/v1",
		"http://[fe80::1%25wlan0]/v1", "http://[::ffff:192.168.1.2]/v1",
		"http://localhost:8000/v1", "http://nas/v1", "http://NAS", "http://my-server_2:5000", "http://nas./v1",
		"http://nas.local/v1", "http://Nas.Local:8000", "http://nas.local./v1", "http://a.b.local",
	} {
		if err := CheckBase(base); err != nil {
			t.Errorf("CheckBase(%q) = %v, want nil", base, err)
		}
	}
	for _, base := range []string{
		"http://api.openai.com/v1", "http://speech.example", "HTTP://speech.example/v1", "http://8.8.8.8/v1",
		"http://172.32.0.1", "http://192.169.0.1", "http://100.64.0.1", "http://0.0.0.0", "http://[2001:4860:4860::8888]/v1",
		"http://[::ffff:8.8.8.8]/v1", "http://[::]/v1",
		// Names that only look local.
		"http://192.168.1.20.evil.example/v1", "http://nas.local.evil.example", "http://evil-local.example",
		"http://192.168.1.20@evil.example/v1", "http://localhost:80@evil.example", "http://.local",
		// Addresses in forms a resolver may still read as an IPv4 address.
		"http://134744072/v1", "http://0x8080808/v1", "http://8.8.2056/v1", "http://010.8.8.8/v1",
		// An ideographic full stop becomes a dot when the name is looked up.
		"http://evil\u3002example/v1",
	} {
		if err := CheckBase(base); !errors.Is(err, errClearText) {
			t.Errorf("CheckBase(%q) = %v, want the clear-text refusal", base, err)
		}
	}
	for _, base := range []string{
		"api.openai.com/v1", "192.168.1.20:8000/v1", "nas", "http://", "https://", "https:///v1", "http:nas", "ftp://nas/v1",
		"ws://nas/v1", "https://user:hunter2@bad host/v1",
	} {
		if err := CheckBase(base); !errors.Is(err, errNotAnAddress) {
			t.Errorf("CheckBase(%q) = %v, want the bad-address refusal", base, err)
		}
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// An address saved before the check existed is refused before anything is sent.
func TestSpeakRefusesClearTextToTheInternet(t *testing.T) {
	hc := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		t.Errorf("a request went to %s", r.URL)
		return nil, errors.New("no")
	})}
	err := Client{Base: "http://speech.example/v1", Key: "k", HTTP: hc}.Speak(context.Background(), "x", func([]int16) error { return nil })
	if !errors.Is(err, errClearText) {
		t.Fatalf("error %v", err)
	}
}

// A redirect may not lead to what the address itself may not be: Go sends the key along to the same
// host whatever the scheme, and a 307 sends the text again.
func TestSpeakRefusesARedirectToClearText(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://speech.example/v1/audio/speech", http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	hc := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		if !strings.HasPrefix(srv.URL, "http://"+r.URL.Host) {
			t.Errorf("a request went to %s", r.URL)
			return nil, errors.New("no")
		}
		return http.DefaultTransport.RoundTrip(r)
	})}
	err := Client{Base: srv.URL, Key: "k", HTTP: hc}.Speak(context.Background(), "x", func([]int16) error { return nil })
	if !errors.Is(err, errClearText) {
		t.Fatalf("error %v", err)
	}
}
