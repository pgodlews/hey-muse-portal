package muse

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// The edge answers 502, 503 or 504 while the VM is suspended. The session says so, the API is
// asked to wake the VM with the device token (not the VM's bearer), and only once however many
// rounds fail inside the half minute.
func TestASuspendedVMIsWokenThroughTheAPI(t *testing.T) {
	for _, status := range []int{http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout} {
		h := start(t, func(h *harness, _ *State, _ *Config) {
			h.fake.rejectUpgrades, h.fake.rejectStatus = 2, status
		})
		offline, _ := h.until(Offline)
		if !errors.Is(offline.Err, ErrAsleep) {
			t.Errorf("%d: offline for %v, want ErrAsleep", status, offline.Err)
		}
		h.until(Online)
		h.client.wake.wg.Wait()
		var wakes, refused []string
		for _, e := range h.fake.log() {
			if strings.HasPrefix(e, "wake ") {
				wakes = append(wakes, e)
			}
			if strings.HasPrefix(e, "upgrade ") && !strings.HasSuffix(e, "-> 0") {
				refused = append(refused, e)
			}
		}
		if len(refused) != 2 {
			t.Errorf("%d: refused upgrades = %q, want two", status, refused)
		}
		if !slices.Equal(wakes, []string{"wake Bearer access-0 vm 1"}) {
			t.Errorf("%d: wakes = %q, want one, for the chosen VM, with the device token", status, wakes)
		}
		h.cancel()
	}
}

// Any other refusal is not a sleeping VM, and nothing is woken for it.
func TestOtherRefusalsWakeNothing(t *testing.T) {
	for _, status := range []int{http.StatusInternalServerError, http.StatusNotFound, http.StatusForbidden} {
		h := start(t, func(h *harness, _ *State, _ *Config) {
			h.fake.rejectUpgrades, h.fake.rejectStatus = 1, status
		})
		offline, _ := h.until(Offline)
		if errors.Is(offline.Err, ErrAsleep) {
			t.Errorf("%d: taken for a sleeping VM: %v", status, offline.Err)
		}
		h.until(Online)
		h.client.wake.wg.Wait()
		for _, e := range h.fake.log() {
			if strings.HasPrefix(e, "wake ") {
				t.Errorf("%d: %q", status, e)
			}
		}
		h.cancel()
	}
}

func TestWakeRequest(t *testing.T) {
	var got *http.Request
	var body map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Clone(context.Background())
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()
	a := apiClient{http: &http.Client{Transport: http.DefaultTransport}, userAgent: "musegadget/test"}
	answer := a.wakeVM(context.Background(), srv.URL, "device-token", "vm-7")
	if answer.status != http.StatusTooManyRequests || !answer.hasRetryAfter || answer.retryAfter != 2*time.Minute {
		t.Errorf("answer = %+v", answer)
	}
	if got == nil || got.Method != http.MethodPost || got.URL.Path != "/vm/wake" {
		t.Fatalf("request = %+v", got)
	}
	for name, want := range map[string]string{
		"Authorization": "Bearer device-token", "X-API-Version": "1.0.0",
		"Content-Type": "application/json", "User-Agent": "musegadget/test",
	} {
		if got.Header.Get(name) != want {
			t.Errorf("%s = %q, want %q", name, got.Header.Get(name), want)
		}
	}
	if len(body) != 1 || body["vm_id"] != "vm-7" {
		t.Errorf("body = %v", body)
	}
}

// The wake carries the device token, so it goes nowhere but where it was sent: a redirect is
// followed only when it is a 307 or 308 to the same origin.
func TestWakeFollowsOnlySameOrigin307And308(t *testing.T) {
	var mu sync.Mutex
	var elsewhere []string
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		elsewhere = append(elsewhere, r.Header.Get("Authorization"))
		mu.Unlock()
	}))
	defer other.Close()
	var redirect func(w http.ResponseWriter, r *http.Request)
	here := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/vm/wake" {
			redirect(w, r)
			return
		}
		b, _ := io.ReadAll(r.Body)
		if r.Method != http.MethodPost || !strings.Contains(string(b), "vm-7") {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer here.Close()
	a := apiClient{http: &http.Client{Transport: http.DefaultTransport}}
	for _, c := range []struct {
		name   string
		to     string
		code   int
		status int
	}{
		{"same origin, 307", here.URL + "/vm/wake2", http.StatusTemporaryRedirect, http.StatusNoContent},
		{"same origin, 308", here.URL + "/vm/wake2", http.StatusPermanentRedirect, http.StatusNoContent},
		{"same origin, 302", here.URL + "/vm/wake2", http.StatusFound, http.StatusFound},
		{"another origin, 307", other.URL + "/vm/wake", http.StatusTemporaryRedirect, http.StatusTemporaryRedirect},
	} {
		redirect = func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, c.to, c.code) }
		if answer := a.wakeVM(context.Background(), here.URL, "device-token", "vm-7"); answer.status != c.status {
			t.Errorf("%s: status = %d, want %d", c.name, answer.status, c.status)
		}
	}
	if len(elsewhere) != 0 {
		t.Errorf("the other origin was asked, with %q", elsewhere)
	}
}

func TestRetryAfter(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		value, date string
		want        time.Duration
		ok          bool
	}{
		{"", "", 0, false},
		{"45", "", 45 * time.Second, true},
		{"0", "", 0, true},
		{"999999999999999999999", "", wakeLimitedMax, true},
		{"soon", "", 0, false},
		{"-5", "", 0, false},
		// Counted from the answer's own Date, whatever this clock says.
		{"Mon, 28 Dec 2026 09:02:00 GMT", "Mon, 28 Dec 2026 09:00:00 GMT", 2 * time.Minute, true},
		// Without a Date, from this clock.
		{"Mon, 28 Dec 2026 12:05:00 GMT", "", 5 * time.Minute, true},
		{"Mon, 28 Dec 2026 11:00:00 GMT", "", 0, true},
		{"Tue, 29 Dec 2026 12:00:00 GMT", "", wakeLimitedMax, true},
	} {
		h := http.Header{}
		if c.value != "" {
			h.Set("Retry-After", c.value)
		}
		if c.date != "" {
			h.Set("Date", c.date)
		}
		if got, ok := retryAfter(h, now); got != c.want || ok != c.ok {
			t.Errorf("Retry-After %q, Date %q: %v, %v, want %v, %v", c.value, c.date, got, ok, c.want, c.ok)
		}
	}
}

func TestWakePace(t *testing.T) {
	t0 := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	answer := func(status int) wakeAnswer { return wakeAnswer{status: status} }
	told := func(status int, d time.Duration) wakeAnswer {
		return wakeAnswer{status: status, retryAfter: d, hasRetryAfter: true}
	}
	// ask sends a wake at t if one is due, and takes its answer.
	ask := func(w *waker, vm string, t time.Time, a wakeAnswer) (sent, firstRefusal bool) {
		gen, ok := w.due(vm, t)
		if !ok {
			return false, false
		}
		return true, w.record(gen, vm, a, t)
	}
	steady := func() *waker { return &waker{stretch: func() float64 { return 0 }} }

	t.Run("at most one in thirty seconds, whichever VM", func(t *testing.T) {
		w := steady()
		if sent, _ := ask(w, "a", t0, answer(0)); !sent {
			t.Fatal("the first was not sent")
		}
		if sent, _ := ask(w, "b", t0.Add(29*time.Second), answer(0)); sent {
			t.Error("another VM's went 29 s later")
		}
		if sent, _ := ask(w, "a", t0.Add(30*time.Second), answer(0)); !sent {
			t.Error("none went 30 s later: no answer and a 5xx hold nothing off")
		}
		if sent, _ := ask(w, "a", t0.Add(60*time.Second), answer(500)); !sent {
			t.Error("none went after no answer")
		}
		if sent, _ := ask(w, "a", t0.Add(90*time.Second), answer(503)); !sent {
			t.Error("none went after a 500")
		}
		if sent, _ := ask(w, "a", t0.Add(120*time.Second), answer(200)); !sent {
			t.Error("none went after a 503 that did not say when")
		}
	})

	t.Run("a refusal holds that VM off for ten minutes and is reported once", func(t *testing.T) {
		for _, status := range []int{401, 403, 404} {
			w := steady()
			if sent, first := ask(w, "a", t0, answer(status)); !sent || !first {
				t.Fatalf("%d: sent %v, first %v", status, sent, first)
			}
			if sent, _ := ask(w, "a", t0.Add(10*time.Minute-time.Second), answer(status)); sent {
				t.Errorf("%d: asked again inside ten minutes", status)
			}
			if sent, _ := ask(w, "b", t0.Add(time.Minute), answer(200)); !sent {
				t.Errorf("%d: another VM was held off too", status)
			}
			if sent, first := ask(w, "a", t0.Add(10*time.Minute), answer(status)); !sent || first {
				t.Errorf("%d: after ten minutes sent %v, reported again %v", status, sent, first)
			}
		}
	})

	t.Run("a limited wake waits what it was told, within thirty seconds and an hour", func(t *testing.T) {
		for _, c := range []struct {
			a    wakeAnswer
			wait time.Duration
		}{
			{told(429, 5*time.Minute), 5 * time.Minute},
			{told(503, 5*time.Minute), 5 * time.Minute},
			{told(429, time.Second), 30 * time.Second},
			{told(429, 5*time.Hour), time.Hour},
		} {
			w := steady()
			ask(w, "a", t0, c.a)
			if sent, _ := ask(w, "a", t0.Add(c.wait-time.Second), answer(200)); sent {
				t.Errorf("%+v: asked again before %v", c.a, c.wait)
			}
			if sent, _ := ask(w, "a", t0.Add(c.wait), answer(200)); !sent {
				t.Errorf("%+v: not asked again after %v", c.a, c.wait)
			}
		}
	})

	t.Run("a 429 that does not say waits a minute, then twice as long each time, up to an hour", func(t *testing.T) {
		w := steady()
		at := t0
		for _, wait := range []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute,
			16 * time.Minute, 32 * time.Minute, time.Hour, time.Hour} {
			if sent, _ := ask(w, "a", at, answer(429)); !sent {
				t.Fatalf("not sent at +%v", at.Sub(t0))
			}
			if sent, _ := ask(w, "a", at.Add(wait-time.Second), answer(429)); sent {
				t.Fatalf("asked again before %v", wait)
			}
			at = at.Add(wait)
		}
		// No answer leaves the doubling where it is; an answer that is not a limit ends it.
		ask(w, "a", at, answer(0))
		at = at.Add(time.Minute)
		ask(w, "a", at, answer(429))
		if sent, _ := ask(w, "a", at.Add(time.Hour-time.Second), answer(429)); sent {
			t.Error("no answer started the waits over")
		}
		at = at.Add(time.Hour)
		ask(w, "a", at, answer(200))
		at = at.Add(time.Minute)
		ask(w, "a", at, answer(429))
		if sent, _ := ask(w, "a", at.Add(time.Minute), answer(200)); !sent {
			t.Error("a 200 did not start the waits over")
		}
	})

	t.Run("every wait runs up to a quarter longer", func(t *testing.T) {
		w := &waker{stretch: func() float64 { return 1 }}
		ask(w, "a", t0, answer(401))
		if sent, _ := ask(w, "a", t0.Add(12*time.Minute+29*time.Second), answer(200)); sent {
			t.Error("asked again before twelve and a half minutes")
		}
		if sent, _ := ask(w, "a", t0.Add(12*time.Minute+30*time.Second), answer(200)); !sent {
			t.Error("not asked again after twelve and a half minutes")
		}
	})

	t.Run("another owner starts afresh, and a late answer holds nothing off", func(t *testing.T) {
		w := steady()
		gen, _ := w.due("a", t0)
		w.reset()
		if w.record(gen, "a", answer(401), t0) {
			t.Error("an answer from before the reset was reported")
		}
		if sent, _ := ask(w, "a", t0.Add(time.Second), answer(200)); !sent {
			t.Error("the new owner was held off by the old one's wake")
		}
	})

	t.Run("holds for eight VMs, and a ninth waits rather than drop one", func(t *testing.T) {
		w := steady()
		at := t0
		for _, vm := range []string{"1", "2", "3", "4", "5", "6", "7", "8"} {
			if sent, _ := ask(w, vm, at, answer(401)); !sent {
				t.Fatalf("VM %s was not asked for", vm)
			}
			at = at.Add(30 * time.Second)
		}
		if sent, _ := ask(w, "9", at, answer(200)); sent {
			t.Error("a ninth VM was asked for while eight were held off")
		}
		// The first VM's ten minutes are over: it makes room.
		if sent, _ := ask(w, "9", t0.Add(10*time.Minute), answer(200)); !sent {
			t.Error("the ninth VM was not asked for once a hold had run out")
		}
	})
}
