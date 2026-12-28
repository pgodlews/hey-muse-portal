package muse

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func countPrefix(events []string, prefix string) int {
	n := 0
	for _, e := range events {
		if strings.HasPrefix(e, prefix) {
			n++
		}
	}
	return n
}

func waitFor(t *testing.T, what func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); !what(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("it never happened")
		}
	}
}

// may_have_rotated in the SDK's muse_api.py.
func TestMayHaveRotated(t *testing.T) {
	for status, want := range map[int]bool{
		0: false, noAnswer: true, 301: false, 307: false, 400: false, 401: false, 429: false,
		500: true, 502: true, 503: false, 504: true,
	} {
		if got := mayHaveRotated(status); got != want {
			t.Errorf("%d: %v", status, got)
		}
	}
}

// What each way of failing is reported as.
func TestHowARefreshEnds(t *testing.T) {
	refresh := func(url string, client *http.Client) int {
		pair, status, err := (&apiClient{http: client}).refresh(context.Background(), url, "refresh-0", "node", "")
		if pair != nil || err == nil {
			t.Errorf("%s: %v, %v", url, pair, err)
		}
		return status
	}
	for fault, want := range map[string]int{
		"lost": noAnswer, "cut": noAnswer, "garbled": noAnswer, "empty": noAnswer,
		"400": 400, "429": 429, "500": 500, "503": 503,
	} {
		f := newFakeMuse(t)
		f.refreshFaults = []string{fault}
		if got := refresh(f.srv.URL, f.srv.Client()); got != want {
			t.Errorf("%s: status %d, want %d", fault, got, want)
		}
		if n := countPrefix(f.log(), "refresh "); n != 1 {
			t.Errorf("%s: sent %d times", fault, n)
		}
	}
	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()
	if got := refresh(gone.URL, gone.Client()); got != 0 {
		t.Errorf("nobody there: status %d", got)
	}
	f := newFakeMuse(t)
	if got := refresh(f.srv.URL, http.DefaultClient); got != 0 || len(f.log()) != 0 {
		t.Errorf("a certificate that is not trusted: status %d, %q", got, f.log())
	}
	moved := httptest.NewServer(http.RedirectHandler("http://127.0.0.1:1/elsewhere", http.StatusTemporaryRedirect))
	defer moved.Close()
	stay := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("no") }}
	if got := refresh(moved.URL, stay); got != http.StatusTemporaryRedirect {
		t.Errorf("a redirect not followed: status %d", got)
	}
}

// A refresh whose answer was lost has used up the API's slack, so its token is held back, while the
// access token, which still works, goes on being used.
func TestALostAnswerKeepsThePairing(t *testing.T) {
	for _, fault := range []string{"lost", "cut", "garbled", "empty", "500", "502", "504"} {
		h, _ := online(t, func(h *harness, st *State, _ *Config) {
			st.Credentials.AccessTokenSavedAt = time.Now().Add(-4 * time.Hour).Unix()
			h.fake.refreshFaults = []string{fault}
			h.fake.keepAccess = true
		}, func(c *Client) { c.t.tokenRetry = time.Hour })
		saved := h.store.current()
		if saved.Credentials == nil || saved.Credentials.RefreshToken != "hatch_refresh:refresh-0" {
			t.Fatalf("%s: credentials = %+v", fault, saved.Credentials)
		}
		if u := saved.Unanswered; u == nil || u.Token != tokenHash("hatch_refresh:refresh-0") || time.Since(time.UnixMilli(u.At)) > time.Minute {
			t.Errorf("%s: unanswered = %+v", fault, saved.Unanswered)
		}
	}
}

// Then the access token is rejected as well: the token still waits its time, and then goes once more,
// which the API takes.
func TestAForcedRefreshWaitsAfterALostAnswer(t *testing.T) {
	const wait = 300 * time.Millisecond
	begun := time.Now()
	h, _ := online(t, func(h *harness, st *State, _ *Config) {
		st.Credentials.AccessTokenSavedAt = time.Now().Add(-4 * time.Hour).Unix()
		h.fake.refreshFaults = []string{"lost"}
	}, func(c *Client) { c.t.tokenRetry = wait })
	// The fake rotated, so access-0 was rejected, which asks for a refresh at once.
	if took := time.Since(begun); took < wait {
		t.Errorf("online again after %v", took)
	}
	events := h.fake.log()
	if n := countPrefix(events, "refresh "); n != 2 {
		t.Errorf("%d refreshes: %q", n, events)
	}
	if n := countPrefix(events, "fetch "); n > 3 {
		t.Errorf("%d fetches: %q", n, events)
	}
	if saved := h.store.current(); saved.Credentials.RefreshToken != "refresh-2" || saved.Unanswered != nil {
		t.Errorf("saved = %+v", saved)
	}
}

// Killed while a refresh was under way: the next start knows, and holds the token back just the same.
func TestAnUnansweredRefreshIsRememberedAcrossARestart(t *testing.T) {
	stale := func(at time.Time, token string) func(*harness, *State, *Config) {
		return func(_ *harness, st *State, _ *Config) {
			st.Credentials.AccessTokenSavedAt = time.Now().Add(-4 * time.Hour).Unix()
			st.Unanswered = &UnansweredRefresh{Token: tokenHash(token), At: at.UnixMilli()}
		}
	}
	for name, tc := range map[string]struct {
		at    time.Time
		token string
		goes  int
	}{
		"just now":            {time.Now(), "hatch_refresh:refresh-0", 0},
		"a while ago":         {time.Now().Add(-2 * time.Hour), "hatch_refresh:refresh-0", 1},
		"by a clock put back": {time.Now().Add(2 * time.Hour), "hatch_refresh:refresh-0", 1},
		"another pairing's":   {time.Now(), "refresh-of-another", 1},
	} {
		h, _ := online(t, stale(tc.at, tc.token), func(c *Client) { c.t.tokenRetry = time.Hour })
		if n := countPrefix(h.fake.log(), "refresh "); n != tc.goes {
			t.Errorf("%s: %d refreshes", name, n)
		}
	}
}

// With these the API says that it did not use the token, or it was never sent, so nothing is held back.
func TestARefreshThatWasNotUsedIsNotHeldBack(t *testing.T) {
	for _, fault := range []string{"503", "429", "400", "302"} {
		h, _ := online(t, func(h *harness, st *State, _ *Config) {
			st.Credentials.AccessTokenSavedAt = time.Now().Add(-4 * time.Hour).Unix()
			h.fake.refreshFaults = []string{fault}
		}, func(c *Client) { c.t.tokenRetry = time.Hour })
		if saved := h.store.current(); saved.Unanswered != nil || saved.Credentials.AccessToken != "access-0" {
			t.Errorf("%s: saved = %+v", fault, saved)
		}
	}
}

// Only a try that knows the token was never used clears the mark an earlier one left.
func TestARefusalForAWhileKeepsAnEarlierMark(t *testing.T) {
	h, _ := online(t, func(h *harness, st *State, _ *Config) {
		st.Credentials.AccessTokenSavedAt = time.Now().Add(-4 * time.Hour).Unix()
		st.Unanswered = &UnansweredRefresh{Token: tokenHash(st.Credentials.RefreshToken), At: 1}
		h.fake.refreshFaults = []string{"503"}
	}, func(c *Client) { c.t.tokenRetry = time.Hour })
	if saved := h.store.current(); saved.Unanswered == nil {
		t.Error("the mark of the earlier refresh is gone")
	}
}

// A rotation that could not be recovered after a power cut does not start.
func TestNoRefreshWithoutSavingItFirst(t *testing.T) {
	h, _ := online(t, func(h *harness, st *State, _ *Config) {
		st.Credentials.AccessTokenSavedAt = time.Now().Add(-4 * time.Hour).Unix()
		h.store.failSaves = 1
	}, func(c *Client) { c.t.tokenRetry = time.Hour })
	want := []string{"save failed access-0", "fetch Bearer access-0", "upgrade Bearer vmtok-0 -> 0"}
	if events := h.fake.log(); !slices.Equal(events, want) {
		t.Errorf("events = %q", events)
	}
}

// Whatever else the API answers, only a 401 to the refresh token forgets the pairing.
func TestOnlyARefusedRefreshTokenUnpairs(t *testing.T) {
	h := start(t, func(h *harness, _ *State, _ *Config) {
		h.fake.access = "access-elsewhere"
		h.fake.refreshFaults = []string{"503", "429", "400", "302"}
	})
	h.until(Online)
	if n := countPrefix(h.fake.log(), "refresh "); n != 5 {
		t.Errorf("%d refreshes: %q", n, h.fake.log())
	}

	h = start(t, func(h *harness, st *State, _ *Config) {
		h.fake.access, h.fake.refresh = "access-elsewhere", "refresh-elsewhere"
		st.Unanswered = &UnansweredRefresh{Token: tokenHash(st.Credentials.RefreshToken), At: 1}
	})
	h.until(Unpaired)
	if err := receive(t, h.done, "Run"); !errors.Is(err, ErrUnpaired) {
		t.Errorf("Run returned %v", err)
	}
	h.done <- nil
	if !strings.Contains(h.logs.String(), "after an earlier refresh had no answer") {
		t.Error("the log does not say what probably happened")
	}
	if saved := h.store.current(); saved.Credentials != nil || saved.Unanswered != nil {
		t.Errorf("saved = %+v", saved)
	}
}

// Stopping the client in the middle of a refresh still keeps the pair that comes back in time.
func TestStoppingDuringARefreshKeepsTheNewPair(t *testing.T) {
	for _, inTime := range []bool{true, false} {
		hold := make(chan struct{})
		h := start(t, func(h *harness, st *State, _ *Config) {
			st.Credentials.AccessTokenSavedAt = time.Now().Add(-4 * time.Hour).Unix()
			h.fake.refreshHold = hold
		}, func(c *Client) {
			c.t.refreshStop = 5 * time.Second
			if !inTime {
				c.t.refreshStop = 50 * time.Millisecond
			}
		})
		waitFor(t, func() bool { return countPrefix(h.fake.log(), "refresh ") == 1 })
		h.cancel()
		if inTime {
			close(hold)
		}
		if err := receive(t, h.done, "Run"); !errors.Is(err, context.Canceled) {
			t.Errorf("Run returned %v", err)
		}
		h.done <- nil
		saved := h.store.current()
		if inTime && (saved.Credentials.RefreshToken != "refresh-1" || saved.Unanswered != nil) {
			t.Errorf("saved = %+v", saved)
		}
		if !inTime {
			if saved.Credentials.AccessToken != "access-0" || saved.Unanswered == nil {
				t.Errorf("given up on, saved = %+v", saved)
			}
			close(hold)
		}
	}
}
