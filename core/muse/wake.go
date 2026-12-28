// Ported from wake_vm and retry_after_s in linux/src/musegadget/muse_api.py and from the VM wake
// rules in linux/AGENTS.md of Meta's Muse Gadget SDK, Copyright (c) Meta Platforms, Inc. and
// affiliates, licensed under the Apache License, Version 2.0 (LICENSE in this directory).
// Modified: rewritten in Go.

package muse

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ErrAsleep is why the Portal is offline when the edge could not reach the VM (502, 503 or 504 on
// the upgrade). Muse suspends a VM nothing has used for some minutes, and a suspended VM has no
// route until something wakes it: the Muse app does, and the API's wake does where it lets a
// device ask.
var ErrAsleep = errors.New("muse: the Muse could not be reached and may be asleep")

const (
	wakePath    = "/vm/wake"
	wakeTimeout = 10 * time.Second
	// wakeEvery is the least time between two wakes, whichever VM they are for.
	wakeEvery = 30 * time.Second
	// wakeRefusedHold is how long a VM is not asked for again once the API refused (401, 403) or
	// has no wake (404).
	wakeRefusedHold = 10 * time.Minute
	// A limited wake (429, or a 503 that says when) waits what it was told, within these. A 429
	// that does not say waits wakeLimitedFirst, then twice as long each time.
	wakeLimitedMin   = 30 * time.Second
	wakeLimitedMax   = time.Hour
	wakeLimitedFirst = 60 * time.Second
	// maxWakeHolds is how many VMs are remembered, which is as many as a pairing lists.
	maxWakeHolds = 8
	// maxAPIRedirects is how many redirects a request to the API follows (withinTheAPI, wakeVM).
	maxAPIRedirects = 5
)

// unreachableStatus is whether the edge's answer to the upgrade means it could not reach the VM.
// Any other 5xx is the edge's own trouble, which no wake fixes.
func unreachableStatus(status int) bool {
	return status == http.StatusBadGateway || status == http.StatusServiceUnavailable || status == http.StatusGatewayTimeout
}

// wakeAnswer is what the API said to a wake. A status of 0 is no answer.
type wakeAnswer struct {
	status int
	// retryAfter is the Retry-After of a 429 or a 503, when it had one that could be read.
	retryAfter    time.Duration
	hasRetryAfter bool
}

// wakeVM asks the API to start a suspended VM, as the Muse app does before it connects. 200 also
// answers for a VM that is already up. No answer says anything about the device token: only
// fetch_vms decides whether that still works.
func (a *apiClient) wakeVM(ctx context.Context, root, accessToken, vmID string) wakeAnswer {
	ctx, cancel := context.WithTimeout(ctx, wakeTimeout)
	defer cancel()
	body, _ := json.Marshal(map[string]string{"vm_id": vmID})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, root+wakePath, bytes.NewReader(body))
	if err != nil {
		return wakeAnswer{}
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("X-API-Version", "1.0.0")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", a.userAgent)
	// The request carries the device token, so it follows a redirect only where the SDK does:
	// a 307 or 308, to the same origin, five at most. Any other is the answer.
	client := &http.Client{
		Transport: a.http.Transport,
		CheckRedirect: func(next *http.Request, via []*http.Request) error {
			last := via[len(via)-1]
			code := 0
			if next.Response != nil {
				code = next.Response.StatusCode
			}
			if len(via) > maxAPIRedirects || !sameOrigin(last.URL, next.URL) ||
				(code != http.StatusTemporaryRedirect && code != http.StatusPermanentRedirect) {
				return http.ErrUseLastResponse
			}
			return nil
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return wakeAnswer{}
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxAPIBody))
	out := wakeAnswer{status: resp.StatusCode}
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable {
		out.retryAfter, out.hasRetryAfter = retryAfter(resp.Header, time.Now())
	}
	return out
}

func sameOrigin(a, b *url.URL) bool {
	port := func(u *url.URL) string {
		if p := u.Port(); p != "" {
			return p
		}
		if u.Scheme == "https" {
			return "443"
		}
		return "80"
	}
	return a.Scheme == b.Scheme && strings.EqualFold(a.Hostname(), b.Hostname()) && port(a) == port(b)
}

// retryAfter reads a Retry-After: seconds, or an HTTP date counted from the answer's own Date and
// else from this clock. It is not taken at more than wakeLimitedMax.
func retryAfter(h http.Header, now time.Time) (time.Duration, bool) {
	v := strings.TrimSpace(h.Get("Retry-After"))
	if v == "" {
		return 0, false
	}
	if strings.Trim(v, "0123456789") == "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n > int64(wakeLimitedMax/time.Second) {
			return wakeLimitedMax, true
		}
		return time.Duration(n) * time.Second, true
	}
	at, err := http.ParseTime(v)
	if err != nil {
		return 0, false
	}
	base := now
	if sent, err := http.ParseTime(h.Get("Date")); err == nil {
		base = sent
	}
	return min(max(at.Sub(base), 0), wakeLimitedMax), true
}

// wakeHold is what is remembered about waking one VM.
type wakeHold struct {
	// until is when this VM may be asked for again.
	until time.Time
	// limited is the last wait a 429 that did not say how long was given, which the next doubles.
	limited time.Duration
	// refused is whether a refusal has been logged, which is done once.
	refused bool
}

// waker decides when the API is asked to wake a VM, and remembers what it answered. Everything it
// holds belongs to one pairing: reset starts afresh, and an answer that lands after a reset holds
// nothing off.
type waker struct {
	mu    sync.Mutex
	gen   int
	last  time.Time
	holds map[string]*wakeHold
	// stretch is how much longer a wait runs, from 0 to 1 of a quarter of it. Tests set it.
	stretch func() float64
	// wg waits for the wakes on their way, for the tests.
	wg sync.WaitGroup
}

func (w *waker) reset() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.gen++
	w.last = time.Time{}
	w.holds = nil
}

// due is whether a wake for this VM may go now. If so it counts as sent, and the answer is given
// to record with the generation returned here.
func (w *waker) due(vmID string, now time.Time) (int, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.last.IsZero() && now.Sub(w.last) < wakeEvery {
		return 0, false
	}
	if h := w.holds[vmID]; h != nil {
		if now.Before(h.until) {
			return 0, false
		}
	} else if !w.roomLocked(now) {
		// All the holds are live: a ninth VM waits rather than have one of them dropped.
		return 0, false
	}
	w.last = now
	return w.gen, true
}

// roomLocked is whether one more VM can be remembered, forgetting what no longer holds anything.
func (w *waker) roomLocked(now time.Time) bool {
	if len(w.holds) < maxWakeHolds {
		return true
	}
	for id, h := range w.holds {
		if !now.Before(h.until) && h.limited == 0 {
			delete(w.holds, id)
		}
	}
	return len(w.holds) < maxWakeHolds
}

// record takes the answer to a wake sent at generation gen. It returns whether this is a refusal
// that has not been reported yet.
func (w *waker) record(gen int, vmID string, a wakeAnswer, now time.Time) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if gen != w.gen {
		return false
	}
	h := w.holds[vmID]
	hold := func() *wakeHold {
		if h == nil && w.roomLocked(now) {
			if w.holds == nil {
				w.holds = map[string]*wakeHold{}
			}
			h = &wakeHold{}
			w.holds[vmID] = h
		}
		return h
	}
	switch {
	case a.status >= 200 && a.status < 300:
		delete(w.holds, vmID)
	case a.status == http.StatusUnauthorized || a.status == http.StatusForbidden || a.status == http.StatusNotFound:
		if hold() == nil {
			return false
		}
		first := !h.refused
		h.refused, h.limited = true, 0
		h.until = now.Add(w.longer(wakeRefusedHold))
		return first
	case a.status == http.StatusTooManyRequests || (a.status == http.StatusServiceUnavailable && a.hasRetryAfter):
		if hold() == nil {
			return false
		}
		wait := a.retryAfter
		if !a.hasRetryAfter {
			h.limited = min(max(2*h.limited, wakeLimitedFirst), wakeLimitedMax)
			wait = h.limited
		}
		h.until = now.Add(w.longer(min(max(wait, wakeLimitedMin), wakeLimitedMax)))
	}
	// No answer, or any other status, changes nothing: the next round may ask again.
	return false
}

// longer is d, up to a quarter longer at random, so that devices do not all ask at once.
func (w *waker) longer(d time.Duration) time.Duration {
	f := rand.Float64
	if w.stretch != nil {
		f = w.stretch
	}
	return d + time.Duration(f()*float64(d)/4)
}

// wakeVM asks the API to wake the VM the edge could not reach, when the rules in waker allow, and
// does not wait for the answer: the round's own backoff is what brings the next try.
func (c *Client) wakeVM(ctx context.Context, root, accessToken, vmID string) {
	if vmID == "" {
		return
	}
	gen, ok := c.wake.due(vmID, time.Now())
	if !ok {
		return
	}
	c.log.Info("muse: asking the API to wake the VM", "vm", vmID)
	c.wake.wg.Go(func() {
		a := c.api.wakeVM(ctx, root, accessToken, vmID)
		first := c.wake.record(gen, vmID, a, time.Now())
		switch {
		case a.status == 0:
			c.log.Warn("muse: the wake got no answer", "vm", vmID)
		case first:
			c.log.Warn("muse: the API did not let this device wake its Muse; opening the Muse app wakes it",
				"vm", vmID, "status", a.status)
		default:
			c.log.Info("muse: the wake was answered", "vm", vmID, "status", a.status)
		}
	})
}
