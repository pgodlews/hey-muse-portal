package muse

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/flynn/noise"
	"github.com/gorilla/websocket"
)

// These tests drive one session against a VM that does exactly what a test tells it to, down to
// the bytes: what a session makes of a handshake or a message that was changed on the way, and of
// anything at all that a VM (or whoever stands where the VM should be) can send it.

// wireVM is a WebSocket server whose next connection is handled by the function a test gives it.
type wireVM struct {
	url   string
	conns chan func(ws *websocket.Conn)
}

func newWireVM(tb testing.TB) *wireVM {
	vm := &wireVM{conns: make(chan func(ws *websocket.Conn), 1)}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer ws.Close()
		(<-vm.conns)(ws)
	}))
	tb.Cleanup(srv.Close)
	vm.url = "ws" + strings.TrimPrefix(srv.URL, "http") + noisePath
	return vm
}

// unreached says whether a session ended without ever reaching the VM, which a machine short of
// ports can make happen when a fuzzer opens connections by the thousand. It takes back the
// handler that was waiting for the connection, so the next one does not get it.
func (vm *wireVM) unreached(err error) bool {
	if err == nil || !strings.HasPrefix(err.Error(), "muse: connect:") {
		return false
	}
	select {
	case <-vm.conns:
	default:
	}
	return true
}

// wireSide is the VM's end of one connection once the Noise session is up.
type wireSide struct {
	ws   *websocket.Conn
	send *noise.CipherState
	recv *noise.CipherState

	mu         sync.Mutex
	chunks     assembler
	controlBuf []byte
	control    int64
	sub        int64
	chat       int64
	registerID string
	registered chan struct{} // closed when link.register has been read
	subscribed chan struct{} // closed when the chat subscription has been opened
	gone       chan struct{} // closed when the device's end has gone
	firstRaw   []byte        // the device's first message, still sealed
}

// offer is the VM's side of the handshake as far as its own message, message 2. change, if set, is
// applied to that message before it goes out; sent is what went out and real what it was.
func offer(ws *websocket.Conn, change func(msg2 []byte) []byte) (hs *noise.HandshakeState, real, sent []byte, err error) {
	suite := noise.NewCipherSuite(noise.DH25519, noise.CipherAESGCM, noise.HashSHA256)
	static, err := suite.GenerateKeypair(rand.Reader)
	if err != nil {
		return nil, nil, nil, err
	}
	hs, err = noise.NewHandshakeState(noise.Config{
		CipherSuite: suite, Random: rand.Reader, Pattern: noise.HandshakeXX, StaticKeypair: static,
	})
	if err != nil {
		return nil, nil, nil, err
	}
	_, msg1, err := ws.ReadMessage()
	if err != nil {
		return nil, nil, nil, err
	}
	if _, _, _, err := hs.ReadMessage(nil, msg1); err != nil {
		return nil, nil, nil, err
	}
	real, _, _, err = hs.WriteMessage(nil, nil)
	if err != nil {
		return nil, nil, nil, err
	}
	sent = real
	if change != nil {
		sent = change(append([]byte(nil), real...))
	}
	return hs, real, sent, ws.WriteMessage(websocket.BinaryMessage, sent)
}

// accept is the rest of the VM's side: the device's message 3, and the session it opens.
func accept(ws *websocket.Conn, hs *noise.HandshakeState) (*wireSide, error) {
	_, msg3, err := ws.ReadMessage()
	if err != nil {
		return nil, err
	}
	_, fromDevice, toDevice, err := hs.ReadMessage(nil, msg3)
	if err != nil {
		return nil, err
	}
	return &wireSide{
		ws: ws, send: toDevice, recv: fromDevice,
		registered: make(chan struct{}), subscribed: make(chan struct{}), gone: make(chan struct{}),
	}, nil
}

// respond is the VM's whole side of the handshake, with message 2 changed if change is set.
func respond(ws *websocket.Conn, change func(msg2 []byte) []byte) (*wireSide, error) {
	hs, _, _, err := offer(ws, change)
	if err != nil {
		return nil, err
	}
	return accept(ws, hs)
}

// read follows what the device sends until the connection ends, noting the streams it opens.
func (v *wireSide) read() {
	defer close(v.gone)
	for {
		_, data, err := v.ws.ReadMessage()
		if err != nil {
			return
		}
		v.mu.Lock()
		if v.firstRaw == nil {
			v.firstRaw = append([]byte(nil), data...)
		}
		v.mu.Unlock()
		plain, err := v.recv.Decrypt(nil, nil, data)
		if err != nil {
			return
		}
		envelope, err := v.chunks.add(plain)
		if err != nil {
			return
		}
		if envelope == nil {
			continue
		}
		f, err := decodeServiceRequest(envelope)
		if err != nil {
			return
		}
		v.mu.Lock()
		switch {
		case f.kind == frameRequest && f.path == controlPath:
			v.control = f.stream
		case f.kind == frameRequest && f.path == subscribePath:
			if v.sub == 0 {
				close(v.subscribed)
			}
			v.sub = f.stream
		case f.kind == frameRequest && f.path == chatPath:
			v.chat = f.stream
		case f.kind == frameBody && f.stream == v.control && v.registerID == "":
			v.controlBuf = append(v.controlBuf, f.data...)
			if len(v.controlBuf) >= 4 {
				if n := int(binary.LittleEndian.Uint32(v.controlBuf)); len(v.controlBuf) >= 4+n {
					var m struct {
						ID string `json:"id"`
					}
					_ = json.Unmarshal(v.controlBuf[4:4+n], &m)
					v.registerID = m.ID
					close(v.registered)
				}
			}
		}
		v.mu.Unlock()
	}
}

// seal is one Noise message for the device, not yet sent.
func (v *wireSide) seal(plain []byte) []byte {
	sealed, _ := v.send.Encrypt(nil, nil, plain)
	return sealed
}

func (v *wireSide) raw(sealed []byte) { _ = v.ws.WriteMessage(websocket.BinaryMessage, sealed) }

func (v *wireSide) envelope(envelope []byte) {
	pieces, err := chunk(envelope)
	if err != nil {
		return
	}
	for _, piece := range pieces {
		v.raw(v.seal(piece))
	}
}

func (v *wireSide) frame(f frame) { v.envelope(appendBytesField(nil, 1, encodeFrame(f))) }

// sealedFrame is a whole frame as one sealed message.
func (v *wireSide) sealedFrame(f frame) []byte {
	pieces, _ := chunk(appendBytesField(nil, 1, encodeFrame(f)))
	return v.seal(pieces[0])
}

func (v *wireSide) streams() (control, sub, chat int64, registerID string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.control, v.sub, v.chat, v.registerID
}

func controlBytes(message any) []byte {
	b, _ := encodeControl(message)
	return b
}

// wireSession is a session for the wire tests: short waits, and commands that count their runs.
func wireSession(url string, ran *atomic.Int32, tune func(p *sessionParams)) *session {
	t := defaultTiming
	t.handshake, t.write, t.ping, t.rxTimeout = 3*time.Second, 3*time.Second, time.Hour, 5*time.Second
	t.request, t.firstReply, t.turnCap = 300*time.Millisecond, 400*time.Millisecond, 600*time.Millisecond
	t.settle, t.final = 2*time.Millisecond, 10*time.Millisecond
	p := sessionParams{
		url:       url,
		bearer:    "bearer",
		userAgent: "test",
		nodeID:    "homelink-a1b2c3",
		register:  map[string]any{"node_id": "homelink-a1b2c3"},
		commands: map[string]Command{
			"echo": {Name: "echo", Handler: func(_ context.Context, args json.RawMessage) (any, error) {
				if ran != nil {
					ran.Add(1)
				}
				return map[string]int{"bytes": len(args)}, nil
			}},
			"boom": {Name: "boom", Handler: func(context.Context, json.RawMessage) (any, error) { panic("boom") }},
			"wait": {Name: "wait", Handler: func(ctx context.Context, _ json.RawMessage) (any, error) {
				<-ctx.Done()
				return nil, ctx.Err()
			}},
		},
		log:        slog.New(slog.NewTextHandler(io.Discard, nil)),
		t:          t,
		registered: func() {},
	}
	if tune != nil {
		tune(&p)
	}
	return newSession(p)
}

// runSession runs s to its end and returns how it ended, or fails the test if it does not end.
func runSession(t testing.TB, s *session) (outcome, error) {
	t.Helper()
	type result struct {
		out outcome
		err error
	}
	done := make(chan result, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		out, err := s.run(ctx)
		done <- result{out, err}
	}()
	select {
	case r := <-done:
		return r.out, r.err
	case <-time.After(20 * time.Second):
		t.Fatal("the session did not end")
		return 0, nil
	}
}

// Whatever is changed in the VM's handshake message, the device does not go on: no bit of it can
// be flipped, and nothing can be cut from it or added to it. (This is what the handshake checks.
// It does not check whose key the message carries: see TestHandshakeTakesAnyStaticKey.)
func TestHandshakeRefusesAChangedMessage(t *testing.T) {
	vm := newWireVM(t)
	var changes []func([]byte) []byte
	// Message 2 is the VM's ephemeral key (32 bytes), its sealed static key (48) and a sealed
	// empty payload (16).
	for bit := 0; bit < 96*8; bit += 7 {
		changes = append(changes, func(m []byte) []byte { m[bit/8] ^= 1 << (bit % 8); return m })
	}
	// The top bit of the ephemeral key is the one bit X25519 itself ignores.
	changes = append(changes, func(m []byte) []byte { m[31] ^= 0x80; return m })
	for _, n := range []int{0, 1, 31, 32, 79, 80, 95} {
		changes = append(changes, func(m []byte) []byte { return m[:n] })
	}
	changes = append(changes,
		func(m []byte) []byte { return append(m, 0) },
		func(m []byte) []byte { return append(m, m...) },
		// Keys of low order, which make the shared secret the same for everyone.
		func(m []byte) []byte { clear(m[:32]); return m },
		func(m []byte) []byte { clear(m[:32]); m[0] = 1; return m },
	)
	for i, change := range changes {
		vm.conns <- func(ws *websocket.Conn) { _, _ = respond(ws, change) }
		s := wireSession(vm.url, nil, nil)
		out, err := runSession(t, s)
		if s.sendCipher != nil || s.recvCipher != nil {
			t.Fatalf("change %d: the device took the handshake", i)
		}
		if out != outcomeClosed || err == nil || !strings.Contains(err.Error(), "Noise handshake") {
			t.Fatalf("change %d: ended with %v, %v", i, out, err)
		}
	}
}

// The handshake is Noise XX with nothing said about whose static key the far side must have, so
// any key at all is taken: the device completes it with a VM whose key was made a moment ago, and
// would with anyone's. What says the far side is the owner's VM is TLS on the connection the
// handshake runs over (noiseURL insists on wss and a host TLS can check), and only that. This test
// is here so that the fact is written down, and so that it fails, and is read again, if the
// session ever does begin to check the key.
func TestHandshakeTakesAnyStaticKey(t *testing.T) {
	vm := newWireVM(t)
	for range 2 {
		registered := make(chan struct{})
		vm.conns <- func(ws *websocket.Conn) {
			// respond makes a fresh static key every time.
			side, err := respond(ws, nil)
			if err != nil {
				t.Errorf("handshake: %v", err)
				return
			}
			go side.read()
			<-side.registered
			control, _, _, id := side.streams()
			side.frame(frame{stream: control, kind: frameBody, data: controlBytes(map[string]any{"type": "res", "id": id, "ok": true})})
			select {
			case <-registered:
			case <-side.gone:
			}
		}
		var once sync.Once
		s := wireSession(vm.url, nil, func(p *sessionParams) {
			p.registered = func() { once.Do(func() { close(registered) }) }
		})
		if _, err := runSession(t, s); err == nil || !strings.Contains(err.Error(), "connection closed") {
			t.Fatalf("ended with %v", err)
		}
		select {
		case <-registered:
		default:
			t.Fatal("the device did not register with a VM whose key it had never seen")
		}
	}
}

// After the handshake every message is numbered and sealed, each direction with its own key. One
// that was changed, sent twice, sent out of turn, cut short, or sent back to its sender ends the
// session, and nothing in it is acted on.
func TestSessionEndsOnAMessageThatIsNotTheNext(t *testing.T) {
	invoke := func(id string) frame {
		return frame{kind: frameBody, data: controlBytes(map[string]any{
			"type": "req", "id": id, "method": "link.invoke", "command": "echo", "params": map[string]any{},
		})}
	}
	// Each returns how many times the command it sent may run, at most.
	cases := map[string]func(v *wireSide, control int64) int32{
		"changed": func(v *wireSide, control int64) int32 {
			f := invoke("a")
			f.stream = control
			sealed := v.sealedFrame(f)
			sealed[len(sealed)/2] ^= 1
			v.raw(sealed)
			return 0
		},
		"cut short": func(v *wireSide, control int64) int32 {
			f := invoke("a")
			f.stream = control
			sealed := v.sealedFrame(f)
			v.raw(sealed[:len(sealed)-1])
			return 0
		},
		"empty": func(v *wireSide, control int64) int32 {
			v.raw(nil)
			return 0
		},
		"sent twice": func(v *wireSide, control int64) int32 {
			f := invoke("a")
			f.stream = control
			sealed := v.sealedFrame(f)
			v.raw(sealed)
			v.raw(sealed)
			return 1
		},
		"out of turn": func(v *wireSide, control int64) int32 {
			a, b := invoke("a"), invoke("b")
			a.stream, b.stream = control, control
			first, second := v.sealedFrame(a), v.sealedFrame(b)
			v.raw(second)
			v.raw(first)
			return 0
		},
		"one missing": func(v *wireSide, control int64) int32 {
			a, b := invoke("a"), invoke("b")
			a.stream, b.stream = control, control
			_ = v.sealedFrame(a)
			v.raw(v.sealedFrame(b))
			return 0
		},
		"sent back": func(v *wireSide, control int64) int32 {
			v.mu.Lock()
			own := v.firstRaw
			v.mu.Unlock()
			v.raw(own)
			return 0
		},
	}
	vm := newWireVM(t)
	for name, attack := range cases {
		var ran atomic.Int32
		var want atomic.Int32
		vm.conns <- func(ws *websocket.Conn) {
			side, err := respond(ws, nil)
			if err != nil {
				t.Errorf("%s: handshake: %v", name, err)
				return
			}
			go side.read()
			<-side.registered
			control, _, _, _ := side.streams()
			want.Store(attack(side, control))
			// The device hangs up; until it does, this end stays.
			<-side.gone
		}
		s := wireSession(vm.url, &ran, nil)
		out, err := runSession(t, s)
		if out != outcomeClosed || err == nil || !strings.Contains(err.Error(), "did not decrypt") {
			t.Errorf("%s: ended with %v, %v", name, out, err)
		}
		if got := ran.Load(); got > want.Load() {
			t.Errorf("%s: the command ran %d times, and may at most %d", name, got, want.Load())
		}
	}
}

// wireScript is what a fuzzed VM does after the handshake: a list of steps, each a kind, a length
// and that many bytes.
type wireScript []byte

func step(kind byte, payload []byte) []byte {
	return append([]byte{kind, byte(len(payload) >> 8), byte(len(payload))}, payload...)
}

const (
	stepPlain      = iota // payload, sealed: whatever the chunk reader makes of it
	stepEnvelope          // payload as an envelope, chunked properly
	stepControl           // payload as bytes of the control stream
	stepMessage           // payload as one control message, with its length in front
	stepRegistered        // Muse accepting the registration
	stepChat              // payload as bytes of the chat subscription
	stepFrame             // a frame made from the payload: stream, kind, status, end, data
	stepAck               // payload as the whole answer to the message that was posted
	stepUnsealed          // payload as it is, which cannot decrypt
	stepText              // payload as a WebSocket text message
	stepShuffled          // payload as an envelope whose chunks arrive last first
	stepEvent             // a chat event made from the payload
	stepKinds
)

var eventNames = []string{
	"message.user", "delta.message_start", "delta.text_append", "delta.message_done", "message.assistant",
	"agent.status", "task.status", clientInvoke,
}

func (v *wireSide) play(script wireScript, voiceOnly bool) {
	accepted := false
	for len(script) >= 3 {
		kind, n := script[0]%stepKinds, int(script[1])<<8|int(script[2])
		script = script[3:]
		n = min(n, len(script))
		payload := script[:n]
		script = script[n:]
		control, sub, chat, registerID := v.streams()
		if accepted && sub == 0 && (kind == stepChat || kind == stepEvent || kind == stepAck) {
			// The device asks as soon as it is registered: give its subscription a moment.
			select {
			case <-v.subscribed:
			case <-time.After(200 * time.Millisecond):
			}
			control, sub, chat, registerID = v.streams()
		}
		switch kind {
		case stepPlain:
			v.raw(v.seal(payload))
		case stepEnvelope:
			v.envelope(payload)
		case stepControl:
			v.frame(frame{stream: control, kind: frameBody, data: payload})
		case stepMessage:
			v.frame(frame{stream: control, kind: frameBody, data: append(binary.LittleEndian.AppendUint32(nil, uint32(len(payload))), payload...)})
		case stepRegistered:
			if !voiceOnly {
				v.frame(frame{stream: control, kind: frameBody, data: controlBytes(map[string]any{"type": "res", "id": registerID, "ok": true})})
				accepted = true
			}
		case stepChat:
			v.frame(frame{stream: sub, kind: frameBody, data: payload})
		case stepFrame:
			if len(payload) < 5 {
				continue
			}
			f := frame{
				stream:  int64(payload[0] % 6),
				kind:    frameKind(payload[1] % 5),
				status:  int(payload[2])<<8 | int(payload[3]),
				endBody: payload[4]&1 != 0,
				data:    payload[5:],
			}
			if f.kind == frameRequest {
				f.kind = frameResponse
			}
			if f.kind == frameReset {
				f.code, f.reason = f.status, strings.ToValidUTF8(string(f.data), "?")
			}
			v.frame(f)
		case stepAck:
			v.frame(frame{stream: chat, kind: frameResponse, status: http.StatusOK, data: payload, endBody: true})
		case stepUnsealed:
			v.raw(payload)
		case stepText:
			_ = v.ws.WriteMessage(websocket.TextMessage, []byte(strings.ToValidUTF8(string(payload), "?")))
		case stepShuffled:
			const size = 5
			total := max(1, (len(payload)+size-1)/size)
			if total > maxTotalChunks {
				continue
			}
			for i := total - 1; i >= 0; i-- {
				b := appendVarintField(nil, 1, 77)
				b = appendVarintField(b, 2, uint64(i))
				b = appendVarintField(b, 3, uint64(total))
				b = appendBytesField(b, 4, payload[i*size:min(len(payload), (i+1)*size)])
				v.raw(v.seal(b))
			}
		case stepEvent:
			if len(payload) < 3 {
				continue
			}
			ids := []string{"u1", "r1", "r2", ""}
			text := strings.ToValidUTF8(string(payload[3:]), "?")
			fields := map[string]any{
				"message_id": ids[payload[1]%4], "reply_to_message_id": ids[payload[2]%4],
				"text": text, "display_text": text, "status": text, "activity_code": text,
				"invoke_id": text, "command_id": "echo", "params_json": text,
			}
			if payload[2]&0x80 != 0 {
				fields["display_text_ready"] = false
			}
			line, _ := json.Marshal(map[string]any{"type": "event", "event": eventNames[payload[0]%byte(len(eventNames))], "payload": fields})
			v.frame(frame{stream: sub, kind: frameBody, data: append(line, '\n')})
		}
	}
}

// FuzzSessionFrames lets a VM that has completed the handshake send the device anything: sealed
// bytes that are not chunks, chunks that are not envelopes, frames on any stream, control messages,
// chat events, an answer to the message posted, bytes that do not decrypt. The device may end the
// session, and must do nothing worse: no panic, and no session or Ask left hanging.
func FuzzSessionFrames(f *testing.F) {
	invoke := controlBytes(map[string]any{"type": "req", "id": "i1", "method": "link.invoke", "command": "echo", "params": map[string]any{"a": 1}, "timeout_ms": 50})[4:]
	boom := controlBytes(map[string]any{"type": "req", "id": 7, "method": "link.invoke", "command": "boom"})[4:]
	wait := controlBytes(map[string]any{"type": "req", "id": "w", "method": "link.invoke", "command": "wait", "timeout_ms": 1e300})[4:]
	unpaired := controlBytes(map[string]any{"type": "evt", "event": "link.unpaired"})[4:]
	ack := []byte(`{"ok":true,"result":{"message_id":"u1"}}`)
	event := func(name, id, parent byte, text string) []byte {
		return step(stepEvent, append([]byte{name, id, parent}, text...))
	}
	join := func(steps ...[]byte) []byte {
		var out []byte
		for _, s := range steps {
			out = append(out, s...)
		}
		return out
	}
	f.Add(byte(0), []byte{})
	f.Add(byte(0), join(step(stepRegistered, nil), step(stepMessage, invoke), step(stepMessage, boom), step(stepMessage, wait)))
	f.Add(byte(0), join(step(stepRegistered, nil), step(stepMessage, unpaired)))
	f.Add(byte(0), join(step(stepRegistered, nil), step(stepChat, []byte("{\"type\":\"ack\"}\n")),
		event(0, 0, 3, "hello"), step(stepAck, ack), event(5, 0, 3, "working"), event(1, 1, 3, ""), event(2, 1, 1, "you said"),
		event(5, 0, 3, "online"), event(3, 1, 3, "completed"), event(4, 1, 3, "you said: hello")))
	f.Add(byte(0), join(step(stepRegistered, nil), event(7, 0, 0, `{"x":1}`), step(stepAck, []byte(`{"message_id":""}`))))
	f.Add(byte(0), join(step(stepControl, []byte{0xff, 0xff, 0xff, 0x7f}), step(stepControl, []byte{4, 0, 0, 0, 'n', 'u', 'l', 'l'})))
	f.Add(byte(0), join(step(stepFrame, []byte{1, 2, 1, 0x93, 0, 'x'}), step(stepFrame, []byte{1, 4, 0, 1, 0, 'g', 'o', 'n', 'e'})))
	f.Add(byte(0), join(step(stepRegistered, nil), step(stepFrame, []byte{2, 2, 1, 0x94, 1}), step(stepFrame, []byte{3, 4, 0, 0, 0})))
	f.Add(byte(0), join(step(stepPlain, []byte{0x08, 0x01, 0x18, 0x02, 0x22, 0x01, 'a'}), step(stepPlain, []byte{0x08, 0x01, 0x18, 0x03})))
	f.Add(byte(0), join(step(stepShuffled, appendBytesField(nil, 1, encodeFrame(frame{stream: 1, kind: frameBody, data: []byte("0123456789abcdef")}))), step(stepUnsealed, []byte("nope"))))
	f.Add(byte(0), join(step(stepText, []byte("hi")), step(stepEnvelope, []byte{0x0a, 0x00}), step(stepEnvelope, []byte{0x12, 0x00})))
	f.Add(byte(1), join(step(stepFrame, []byte{1, 2, 0, 200, 0, 'x'}), step(stepPlain, nil)))

	vm := newWireVM(f)
	f.Fuzz(func(t *testing.T, mode byte, script []byte) {
		voiceOnly := mode&1 != 0
		vm.conns <- func(ws *websocket.Conn) {
			side, err := respond(ws, nil)
			if err != nil {
				return
			}
			go side.read()
			if !voiceOnly {
				select {
				case <-side.registered:
				case <-time.After(5 * time.Second):
					return
				}
			}
			side.play(script, voiceOnly)
		}
		registered := make(chan struct{})
		var once sync.Once
		s := wireSession(vm.url, nil, func(p *sessionParams) {
			p.voiceOnly = voiceOnly
			p.registered = func() { once.Do(func() { close(registered) }) }
			p.up = func() {}
		})
		asked := make(chan struct{})
		go func() {
			defer close(asked)
			select {
			case <-registered:
			case <-s.ended:
				return
			}
			for range 3 {
				if _, err := s.ask(context.Background(), Text("hello"), func(ReplyEvent) {}); errors.Is(err, ErrOffline) {
					return
				}
			}
		}()
		_, err := runSession(t, s)
		select {
		case <-asked:
		case <-time.After(10 * time.Second):
			t.Fatal("an Ask outlived its session")
		}
		if vm.unreached(err) {
			time.Sleep(100 * time.Millisecond)
			t.Skip(err)
		}
	})
}

// FuzzHandshake lets the far side answer the device's first handshake message with anything: the
// real answer changed in some way, or other bytes altogether, and more after it. Unless what
// arrived is the real answer, byte for byte, the device must not take the handshake.
func FuzzHandshake(f *testing.F) {
	f.Add(byte(0), []byte{}, []byte{})
	f.Add(byte(0), make([]byte, 96), []byte("more"))
	f.Add(byte(1), []byte{0, 0, 0, 1}, []byte{})
	f.Add(byte(1), make([]byte, 96), []byte{})
	f.Add(byte(2), []byte{80}, []byte{})
	f.Add(byte(3), []byte{1, 2, 3}, make([]byte, 64))

	vm := newWireVM(f)
	f.Fuzz(func(t *testing.T, how byte, with, after []byte) {
		var same atomic.Bool
		vm.conns <- func(ws *websocket.Conn) {
			hs, real, sent, err := offer(ws, func(msg2 []byte) []byte {
				switch how % 4 {
				case 0: // other bytes altogether
					return with
				case 1: // some bits flipped
					for i := range min(len(msg2), len(with)) {
						msg2[i] ^= with[i]
					}
					return msg2
				case 2: // cut short
					if len(with) > 0 {
						return msg2[:min(int(with[0]), len(msg2))]
					}
					return msg2
				default: // with more on the end
					return append(msg2, with...)
				}
			})
			if err != nil {
				return
			}
			// Only the real message is worth waiting for an answer to. For any other this end
			// hangs up first, which is also what keeps a long fuzzing run from using up the ports.
			if string(sent) != string(real) {
				return
			}
			same.Store(true)
			if _, err := accept(ws, hs); err != nil {
				t.Errorf("the device did not finish a handshake that was not changed: %v", err)
			}
			if len(after) > 0 {
				_ = ws.WriteMessage(websocket.BinaryMessage, after)
			}
		}
		s := wireSession(vm.url, nil, nil)
		_, err := runSession(t, s)
		if vm.unreached(err) {
			time.Sleep(100 * time.Millisecond)
			t.Skip(err)
		}
		if s.sendCipher != nil && !same.Load() {
			t.Fatal("the device took a handshake message that was not the one sent")
		}
	})
}
