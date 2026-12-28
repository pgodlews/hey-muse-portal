package muse

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// The API's address has to be https so that the tokens go nowhere in the clear (apiRoot). A
// redirect must not undo that: the standard client follows one to plain HTTP on the same host with
// the Authorization header still on it, and with the body of a refresh, the SDK token included.
func TestTokensDoNotFollowARedirectToPlainHTTP(t *testing.T) {
	var mu sync.Mutex
	var leaked []string
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		leaked = append(leaked, r.Method+" "+r.URL.Path+" Authorization="+r.Header.Get("Authorization")+" body="+string(body))
		mu.Unlock()
		// What something that did not know the caller would say, and what would unpair the device.
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer plain.Close()
	api := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, plain.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer api.Close()

	c, err := New(Config{Store: &memStore{f: &fakeMuse{}}, TLS: api.Client().Transport.(*http.Transport).TLSClientConfig})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// No answer at all (status 0) is a failure to try again, which is what this must be: a 401
	// would be taken for the token having been rejected.
	if _, status, err := c.api.fetchVMs(ctx, api.URL, "access-token"); err == nil || status != 0 {
		t.Errorf("fetch returned status %d, %v", status, err)
	}
	if pair, status, err := c.api.refresh(ctx, api.URL, "refresh-token", "homelink-a1b2c3", "sdk-token"); err == nil || status != 0 || pair != nil {
		t.Errorf("refresh returned status %d, %v", status, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(leaked) != 0 {
		t.Errorf("requests followed the redirect:\n%s", strings.Join(leaked, "\n"))
	}
}

func TestWhereTheAPIMayRedirect(t *testing.T) {
	for _, c := range []struct {
		from, to string
		hops     int
		ok       bool
	}{
		{"https://api.muse.ai/fetch_vms", "https://api.muse.ai/v2/fetch_vms", 1, true},
		{"https://api.muse.ai/fetch_vms", "https://API.muse.ai:443/fetch_vms", 1, true},
		{"https://api.muse.ai/fetch_vms", "http://api.muse.ai/fetch_vms", 1, false},
		{"https://api.muse.ai/fetch_vms", "http://api.muse.ai:443/fetch_vms", 1, false},
		{"https://api.muse.ai/fetch_vms", "https://api.muse.ai:8443/fetch_vms", 1, false},
		{"https://api.muse.ai/fetch_vms", "https://eu.api.muse.ai/fetch_vms", 1, false},
		{"https://api.muse.ai/fetch_vms", "https://muse.ai/fetch_vms", 1, false},
		{"https://api.muse.ai/fetch_vms", "https://api.muse.ai.example.com/fetch_vms", 1, false},
		{"https://api.muse.ai/fetch_vms", "https://example.com/fetch_vms", 1, false},
		{"https://api.muse.ai/fetch_vms", "https://api.muse.ai/fetch_vms", 10, false},
		// The tests' and the interop fake's plain addresses stay usable.
		{"http://127.0.0.1:8080/fetch_vms", "http://127.0.0.1:8080/v2/fetch_vms", 1, true},
		{"http://127.0.0.1:8080/fetch_vms", "http://127.0.0.2:8080/fetch_vms", 1, false},
	} {
		from, err := url.Parse(c.from)
		if err != nil {
			t.Fatal(err)
		}
		to, err := url.Parse(c.to)
		if err != nil {
			t.Fatal(err)
		}
		via := make([]*http.Request, c.hops)
		for i := range via {
			via[i] = &http.Request{URL: from}
		}
		if err := withinTheAPI(&http.Request{URL: to}, via); (err == nil) != c.ok {
			t.Errorf("%s -> %s after %d: %v", c.from, c.to, c.hops, err)
		}
	}
}

// A redirect within the API's own address is followed as before.
func TestARedirectWithinTheAPIIsFollowed(t *testing.T) {
	fake := newFakeMuse(t)
	api := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if rest, ok := strings.CutPrefix(r.URL.Path, "/moved"); ok {
			r.URL.Path = rest
			fake.handleFetch(w, r)
			return
		}
		http.Redirect(w, r, "/moved"+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer api.Close()
	c, err := New(Config{Store: &memStore{f: fake}, TLS: api.Client().Transport.(*http.Transport).TLSClientConfig})
	if err != nil {
		t.Fatal(err)
	}
	vms, status, err := c.api.fetchVMs(context.Background(), api.URL, "access-0")
	if err != nil || status != http.StatusOK || len(vms) != 2 {
		t.Fatalf("fetch through a redirect: %d VMs, status %d, %v", len(vms), status, err)
	}
}
