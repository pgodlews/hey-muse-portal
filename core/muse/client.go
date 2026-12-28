// Ported from linux/src/musegadget/service.py, and the command spec shape of executor.py, in Meta's
// Muse Gadget SDK, Copyright (c) Meta Platforms, Inc. and affiliates, licensed under the Apache
// License, Version 2.0 (LICENSE in this directory). Modified: rewritten in Go, with the state kept
// by the caller, rotated tokens held until they are saved, and the connection state reported as it
// changes.

package muse

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"
)

const defaultNoiseHost = "hatch.metaaivm.com"

// Client keeps a paired device connected to its Muse. Make one with New.
type Client struct {
	cfg       Config
	log       *slog.Logger
	api       apiClient
	userAgent string
	register  map[string]any
	commands  map[string]Command
	t         timing
	// allowPlaintext lets the tests point at a server without TLS. Nothing outside them sets it.
	allowPlaintext bool

	mu      sync.Mutex
	state   ConnState
	session *session
	running bool
	// voice is where a voice-only connection goes while the device's session is up (voice.go).
	voice *voiceTarget

	// The rest belongs to the goroutine in Run.

	// unsaved is a State with rotated tokens that Save has not accepted yet. The tokens in the
	// store are dead and these are the only live ones, so nothing else happens until they are
	// saved.
	unsaved     *State
	lastRefresh time.Time
	// rejected is whether the last round ended with the API rejecting the access token.
	rejected bool
	// knockedAt is when a refusing door was last asked again, which is not done again for a while.
	knockedAt time.Time
	// wake asks the API to start a VM the edge could not reach (wake.go). It locks for itself.
	wake waker
}

type paramSpec struct {
	Type        ParamType `json:"type"`
	Description string    `json:"description"`
}

// commandSpec is one entry of commands_v2 in link.register, as the SDK's executor writes it.
type commandSpec struct {
	Description string               `json:"description"`
	Required    map[string]paramSpec `json:"required"`
	Optional    map[string]paramSpec `json:"optional"`
	TimeoutMS   int64                `json:"timeout_ms,omitempty"`
}

func commandSpecs(commands []Command) (map[string]commandSpec, map[string]Command, error) {
	specs := map[string]commandSpec{}
	byName := map[string]Command{}
	for _, c := range commands {
		switch {
		case c.Name == "" || c.Handler == nil:
			return nil, nil, fmt.Errorf("muse: command %q needs a name and a handler", c.Name)
		case c.Name == "device.ota":
			// The server pushes ESP32 firmware to whatever advertises it.
			return nil, nil, errors.New("muse: device.ota must never be advertised")
		}
		if _, dup := byName[c.Name]; dup {
			return nil, nil, fmt.Errorf("muse: command %q is listed twice", c.Name)
		}
		spec := commandSpec{
			Description: c.Description,
			Required:    map[string]paramSpec{},
			Optional:    map[string]paramSpec{},
			TimeoutMS:   c.Timeout.Milliseconds(),
		}
		for _, group := range []struct {
			params []Param
			into   map[string]paramSpec
		}{{c.Required, spec.Required}, {c.Optional, spec.Optional}} {
			for _, p := range group.params {
				_, required := spec.Required[p.Name]
				_, optional := spec.Optional[p.Name]
				if p.Name == "" || p.Type == "" || required || optional {
					return nil, nil, fmt.Errorf("muse: command %q has a bad parameter %q", c.Name, p.Name)
				}
				group.into[p.Name] = paramSpec{Type: p.Type, Description: p.Description}
			}
		}
		specs[c.Name], byName[c.Name] = spec, c
	}
	return specs, byName, nil
}

// New checks the configuration and returns a Client that is not yet running.
func New(cfg Config) (*Client, error) {
	if cfg.Store == nil {
		return nil, errors.New("muse: a Store is required")
	}
	specs, commands, err := commandSpecs(cfg.Commands)
	if err != nil {
		return nil, err
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if cfg.DisplayName == "" {
		cfg.DisplayName, _ = os.Hostname()
	}
	if cfg.Version == "" {
		cfg.Version = "0"
	}
	// A transport of its own, not a clone of the default: the daemon replaces the default with one
	// that can stop checking certificates (feature/diag), and the tokens sent here never go unchecked.
	transport := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          4,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ExpectContinueTimeout: time.Second,
		TLSClientConfig:       cfg.TLS.Clone(),
	}
	userAgent := fmt.Sprintf("musegadget/%s (%s %s) %s", cfg.Version, runtime.GOOS, runtime.GOARCH, runtime.Version())
	return &Client{
		cfg:       cfg,
		log:       cfg.Logger,
		api:       apiClient{http: &http.Client{Transport: transport, CheckRedirect: withinTheAPI}, userAgent: userAgent},
		userAgent: userAgent,
		commands:  commands,
		// The VM knows these values from the SDK's Linux client. The family must never be
		// "link": the server pushes ESP32 firmware updates to every link device.
		register: map[string]any{
			"display_name":        cfg.DisplayName,
			"platform":            "linux",
			"version":             cfg.Version,
			"device_family":       "homehub",
			"model_id":            "linux",
			"is_wakeup_supported": false,
			"commands_v2":         specs,
		},
		t: defaultTiming,
	}, nil
}

// withinTheAPI stops a request to the API from following a redirect out of the API. Every such
// request carries a token, and the standard client would send the Authorization header on to the
// same host over plain HTTP, and the body of a refresh, the SDK token in it, on to any host a 307
// names. On another host the header is dropped, so the request could not succeed anyway, and the
// 401 a stranger answers with would be read as the pairing having been revoked. So a redirect is
// followed only as the SDK's clients follow one: within the address the request was made to (the
// same scheme, host and port), five times at most, and a request with a body, which is a refresh,
// only through a 307 or 308, which send it again as it was. One that is not followed is the answer:
// a request that failed, to be tried again, and never a token that was rejected.
func withinTheAPI(req *http.Request, via []*http.Request) error {
	first := via[0]
	code := 0
	if req.Response != nil {
		code = req.Response.StatusCode
	}
	switch {
	case !sameOrigin(first.URL, req.URL):
		return errors.New("muse: the API redirected to another address")
	case len(via) > maxAPIRedirects:
		return errors.New("muse: the API redirected too many times")
	case first.Method != "" && first.Method != http.MethodGet &&
		code != http.StatusTemporaryRedirect && code != http.StatusPermanentRedirect:
		return errors.New("muse: the API redirected a request that cannot be sent again as it was")
	}
	return nil
}

// State is the connection state right now.
func (c *Client) State() ConnState {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.state
}

func (c *Client) setState(next ConnState) {
	c.mu.Lock()
	changed := c.state != next
	c.state = next
	c.mu.Unlock()
	if changed && c.cfg.OnState != nil {
		c.cfg.OnState(next)
	}
}

// Ask says one thing to Muse and waits for the whole answer. on, which may be nil, hears the
// answer arrive: Heard for a voice note, ReplyText as the text grows, Settled when it looks
// complete. It runs on the calling goroutine, so once Ask has returned, for a canceled ctx or
// anything else, it is never called again.
//
// One Ask can be open at a time. Canceling ctx stops the waiting, but a message Muse has already
// taken stays said.
func (c *Client) Ask(ctx context.Context, in AskInput, on func(ReplyEvent)) (Reply, error) {
	switch in.kind {
	case askText:
		if strings.TrimSpace(in.text) == "" {
			return Reply{}, errors.New("muse: nothing to ask")
		}
		if len(in.text) > maxAskText {
			return Reply{}, errors.New("muse: the message is too long")
		}
	case askVoice:
		if len(in.wav) < 12 || string(in.wav[:4]) != "RIFF" || string(in.wav[8:12]) != "WAVE" {
			return Reply{}, errors.New("muse: the voice note is not a WAV file")
		}
		if len(in.wav) > maxVoiceNote {
			return Reply{}, errors.New("muse: the voice note is too long")
		}
	default:
		return Reply{}, errors.New("muse: an ask is made with Text or VoiceNote")
	}
	if on == nil {
		on = func(ReplyEvent) {}
	}
	c.mu.Lock()
	s := c.session
	c.mu.Unlock()
	if s == nil {
		return Reply{}, ErrOffline
	}
	return s.ask(ctx, in, on)
}

// backoff spaces the reconnects: doubling from the base to the cap, and never under the floor.
type backoff struct {
	t        timing
	failures int
	floor    time.Duration
}

func (b *backoff) next() time.Duration {
	d := b.t.backoffMax
	if b.failures < 16 {
		d = min(b.t.backoffBase<<b.failures, b.t.backoffMax)
	}
	b.failures++
	return max(d, b.floor)
}

func (b *backoff) reset() { b.failures, b.floor = 0, 0 }

func sleep(ctx context.Context, d time.Duration) {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}

// Run keeps the device connected until ctx ends, and returns its error, or until the device turns
// out to be unpaired, and returns ErrUnpaired. Each round fetches the VMs with the device token,
// which also yields a fresh bearer, connects to the default one and serves until the connection
// ends. Failures back off, and a session that stayed up a while clears the backoff. The device
// token is rotated before it expires, and at once if the API rejects it.
func (c *Client) Run(ctx context.Context) error {
	c.mu.Lock()
	if c.running {
		c.mu.Unlock()
		return errors.New("muse: already running")
	}
	c.running = true
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.running = false
		c.mu.Unlock()
	}()

	pace := backoff{t: c.t}
	for {
		if err := ctx.Err(); err != nil {
			c.setState(ConnState{Phase: Offline})
			return err
		}
		wait, err := c.round(ctx, &pace)
		if errors.Is(err, ErrUnpaired) {
			return err
		}
		if err != nil && ctx.Err() == nil {
			c.log.Warn("muse: offline", "err", err, "retry_in", wait.Round(time.Millisecond))
			c.setState(ConnState{Phase: Offline, Err: err})
		}
		sleep(ctx, wait)
	}
}

// round is one try at being connected, from the stored State to the end of a session. It returns
// how long to wait before the next and what went wrong, or ErrUnpaired when there is to be no next.
func (c *Client) round(ctx context.Context, pace *backoff) (time.Duration, error) {
	st, err := c.load()
	if err != nil {
		return pace.next(), err
	}
	if st.Credentials == nil {
		c.setState(ConnState{Phase: Unpaired})
		return 0, ErrUnpaired
	}
	c.setState(ConnState{Phase: Connecting})

	root, err := apiRoot(st.Credentials, c.allowPlaintext)
	if err != nil {
		return c.t.backoffMax, err
	}
	if st, err = c.refresh(ctx, root, st, false); err != nil {
		return c.refreshFailed(st, err, pace)
	}
	vms, status, err := c.api.fetchVMs(ctx, root, st.Credentials.AccessToken)
	if status == http.StatusUnauthorized {
		c.log.Warn("muse: device token rejected by the API; refreshing")
		if _, err := c.refresh(ctx, root, st, true); err != nil {
			return c.refreshFailed(st, err, pace)
		}
		// The new token is tried on the next round, at once the first time. A server that rejects
		// every token it hands out must not have the device rotate them in a tight loop.
		if c.rejected {
			return pace.next(), nil
		}
		c.rejected = true
		return 0, nil
	}
	c.rejected = false
	if err == nil && len(vms) == 0 {
		err = errors.New("muse: no VM is leased to this device")
	}
	if err != nil {
		return pace.next(), err
	}
	chosen := vms[0]
	for _, v := range vms {
		if v.isDefault {
			chosen = v
			break
		}
	}

	out, lasted, err := c.serve(ctx, chosen, st)
	if lasted >= c.t.healthy {
		pace.reset()
	}
	switch out {
	case outcomeStopped:
		return 0, nil
	case outcomeUnpaired:
		c.log.Warn("muse: Muse removed this device")
		return 0, c.unpair(st)
	case outcomeAuthRejected, outcomeForbidden:
		// Either way the next round fetches the VMs again, and with them a new bearer.
		pace.floor = c.t.authFloor
	case outcomeUnreachable:
		// A suspended VM has no route until something wakes it, and fetch_vms does not. A VM
		// listed without an id is not asked for: its name is not what the API knows it by.
		c.wakeVM(ctx, root, st.Credentials.AccessToken, chosen.id)
	}
	return pace.next(), err
}

// knocks is how many times this round may ask a refusing door again: as many as the API said, once,
// and then not at all until knockRest has passed. A door that stays shut through a whole spell of
// asking is shut for a reason asking does not change, and after that the rounds' own backoff is the
// pace, one try each.
func (c *Client) knocks(v vm) int {
	if !c.knockedAt.IsZero() && time.Since(c.knockedAt) < c.t.knockRest {
		return 0
	}
	return v.knocks
}

func (c *Client) refreshFailed(st State, err error, pace *backoff) (time.Duration, error) {
	switch {
	case errors.Is(err, ErrUnpaired):
		return 0, c.unpair(st)
	case errors.Is(err, errRefreshFailed):
		return c.t.tokenRetry, err
	}
	return pace.next(), err
}

// load reads the State, once any rotated tokens still waiting to be saved have been.
func (c *Client) load() (State, error) {
	if c.unsaved != nil {
		if err := c.cfg.Store.Save(*c.unsaved); err != nil {
			return State{}, fmt.Errorf("muse: could not save the rotated tokens: %w", err)
		}
		c.unsaved = nil
		c.log.Info("muse: rotated tokens saved")
	}
	st, err := c.cfg.Store.Load()
	if err != nil {
		return State{}, fmt.Errorf("muse: could not load the state: %w", err)
	}
	if st.Credentials != nil && !st.Identity.Valid() {
		return State{}, errors.New("muse: the state has credentials but no identity")
	}
	return st, nil
}

// unpair forgets the credentials, keeping the identity so the device pairs again as itself.
func (c *Client) unpair(st State) error {
	c.unsaved = nil
	c.wake.reset()
	if err := c.cfg.Store.Save(State{Identity: st.Identity}); err != nil {
		// Nothing is lost: the dead credentials are found dead again on the next start.
		c.log.Error("muse: could not save the unpaired state", "err", err)
	}
	c.setState(ConnState{Phase: Unpaired})
	return ErrUnpaired
}

func (c *Client) serve(ctx context.Context, v vm, st State) (outcome, time.Duration, error) {
	host := st.Credentials.NoiseHost
	if host == "" {
		host = defaultNoiseHost
	}
	vmID := v.id
	if vmID == "" {
		vmID = v.name
	}
	url, err := noiseURL(host, vmID, c.allowPlaintext)
	if err != nil {
		return outcomeClosed, 0, err
	}
	register := map[string]any{"node_id": st.Identity.NodeID()}
	for key, value := range c.register {
		register[key] = value
	}
	s := newSession(sessionParams{
		url:        url,
		bearer:     v.authToken,
		userAgent:  c.userAgent,
		tls:        c.cfg.TLS,
		nodeID:     st.Identity.NodeID(),
		register:   register,
		commands:   c.commands,
		log:        c.log,
		t:          c.t,
		registered: func() { c.setState(ConnState{Phase: Online}) },
		knockEvery: v.knockEvery,
		knocks:     c.knocks(v),
	})
	c.log.Info("muse: connecting", "vm", vmID)
	c.mu.Lock()
	c.session = s
	c.voice = &voiceTarget{host: host, vmID: vmID, bearer: v.authToken, nodeID: st.Identity.NodeID()}
	c.mu.Unlock()
	out, err := s.run(ctx)
	if s.knocked > 0 {
		c.knockedAt = time.Now()
	}
	c.mu.Lock()
	c.session = nil
	c.voice = nil
	c.mu.Unlock()

	var lasted time.Duration
	if !s.registeredAt.IsZero() {
		lasted = time.Since(s.registeredAt)
	}
	c.log.Info("muse: session ended", "registered_for", lasted.Round(time.Second), "err", err)
	return out, lasted, err
}

// errRefreshFailed marks a refresh that was needed and did not happen, so the old token should
// not be tried again for a while.
var errRefreshFailed = errors.New("muse: token refresh failed")

// refresh returns the State to connect with, rotating the tokens first if they are due. force is
// for when the API has just rejected the access token.
//
// The API takes each refresh token once, and the one just before it, but never two behind. So a
// rotation whose answer was lost has used up the only slack there is, and a second one ends the
// pairing. Hence the rules, which are the SDK's (_maybe_refresh and rotate_tokens in service.py):
//
//   - That a refresh token is being presented is saved before it is, and a rotation that cannot save
//     that does not start.
//   - The new pair goes to the Store before anything else, and only a State that Save has accepted is
//     returned. If Save fails the pair waits in c.unsaved, and load keeps trying it before every round.
//   - After a rotation that may have reached the API and brought no tokens back, the same token is not
//     presented again for a while, not even when the access token is rejected.
//   - Only a 401 to the refresh token ends the pairing. Nothing else says that it is over.
func (c *Client) refresh(ctx context.Context, root string, st State, force bool) (State, error) {
	age := time.Since(time.Unix(st.Credentials.AccessTokenSavedAt, 0))
	// A negative age is a clock that has not been set, which says nothing about the token.
	if !force && age < c.t.refreshAge && age >= 0 {
		return st, nil
	}
	if !force && !c.lastRefresh.IsZero() && time.Since(c.lastRefresh) < c.t.tokenRetry {
		return st, nil
	}
	if err := ctx.Err(); err != nil {
		return st, err
	}
	token := tokenHash(st.Credentials.RefreshToken)
	unanswered := st.Unanswered != nil && st.Unanswered.Token == token
	if unanswered {
		if since := time.Since(time.UnixMilli(st.Unanswered.At)); since >= 0 && since < c.t.tokenRetry {
			if force {
				return st, fmt.Errorf("%w: the last one had no answer, and it is too soon to send its token again", errRefreshFailed)
			}
			return st, nil
		}
	}
	c.lastRefresh = time.Now()
	presented := st
	presented.Unanswered = &UnansweredRefresh{Token: token, At: c.lastRefresh.UnixMilli()}
	if err := c.cfg.Store.Save(presented); err != nil {
		if force {
			return st, fmt.Errorf("%w: not started, as the state could not be saved: %w", errRefreshFailed, err)
		}
		c.log.Warn("muse: token refresh not started, as the state could not be saved", "err", err)
		return st, nil
	}
	refreshing, done := finishing(ctx, c.t.refreshStop)
	defer done()
	pair, status, err := c.api.refresh(refreshing, root, st.Credentials.RefreshToken, st.Identity.NodeID(), c.cfg.SDKToken)
	if pair != nil {
		creds := *st.Credentials
		creds.AccessToken, creds.RefreshToken = pair.AccessToken, pair.RefreshToken
		creds.AccessTokenSavedAt = time.Now().Unix()
		next := State{Identity: st.Identity, Credentials: &creds}
		if err := c.cfg.Store.Save(next); err != nil {
			c.unsaved = &next
			return st, fmt.Errorf("muse: could not save the rotated tokens: %w", err)
		}
		c.log.Info("muse: device token rotated")
		return next, nil
	}
	switch {
	case status == http.StatusUnauthorized:
		if unanswered {
			c.log.Error("muse: the refresh token was refused after an earlier refresh had no answer; the device has to be paired again")
		} else {
			c.log.Error("muse: pairing revoked; the device has to be paired again")
		}
		return st, ErrUnpaired
	case mayHaveRotated(status):
		st = presented
	case !unanswered:
		// Only this try presented the token, and the API did not use it.
		st.Unanswered = nil
		if err := c.cfg.Store.Save(st); err != nil {
			c.log.Warn("muse: could not save that the refresh token is unused", "err", err)
		}
	}
	if force {
		return st, fmt.Errorf("%w: %w", errRefreshFailed, err)
	}
	// Not rejected yet, so the current token is used while it still works.
	c.log.Warn("muse: token refresh failed; keeping the current token", "err", err)
	return st, nil
}

// finishing is ctx given a little longer: a rotation under way when the client is stopped is not cut
// off at once, as its answer is the pair the API now wants.
func finishing(ctx context.Context, longer time.Duration) (context.Context, context.CancelFunc) {
	out, cancel := context.WithCancel(context.WithoutCancel(ctx))
	stop := context.AfterFunc(ctx, func() { time.AfterFunc(longer, cancel) })
	return out, func() { stop(); cancel() }
}

// tokenHash names a refresh token without being one.
func tokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}
