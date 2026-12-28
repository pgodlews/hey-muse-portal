package muse

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

// A refused control stream or registration ends the session, and what it was refused for paces the next
// try (_read_loop and _handle in the SDK's link_client.py).
func TestARefusedControlStreamIsTriedAgain(t *testing.T) {
	for name, tune := range map[string]func(f *fakeMuse, on bool){
		"HTTP 403":                  func(f *fakeMuse, on bool) { f.refuseControl = map[bool]int{true: 403}[on] },
		"HTTP 404":                  func(f *fakeMuse, on bool) { f.refuseControl = map[bool]int{true: 404}[on] },
		"HTTP 302":                  func(f *fakeMuse, on bool) { f.refuseControl = map[bool]int{true: 302}[on] },
		"rejected the registration": func(f *fakeMuse, on bool) { f.refuseRegister = on },
	} {
		h := start(t, func(h *harness, _ *State, _ *Config) { tune(h.fake, true) })
		offline, _ := h.until(Offline)
		if offline.Err == nil || !strings.Contains(offline.Err.Error(), name) {
			t.Errorf("%s: offline for %v", name, offline.Err)
		}
		h.fake.mu.Lock()
		tune(h.fake, false)
		h.fake.mu.Unlock()
		h.until(Online)
		h.cancel()
	}
}

const testIdentityBody = `{"ok":true,"result":{"name":"Fixture","updated_ms":1795625000123,"avatar":{
	"image":{"light":"/api/gadget/identity/avatar?variant=still&appearance=light","dark":"/api/gadget/identity/avatar?variant=still&appearance=dark"},
	"still_renditions":{"sizes":[128,256,512],"formats":["webp","jpeg"]},
	"video_variants":{
		"idle":{"light":"/api/gadget/identity/avatar?variant=idle&media=video&appearance=light"},
		"working":{"dark":"/api/gadget/identity/avatar?variant=working&media=video&appearance=dark"},
		"waking":null,"odd":7,"elsewhere":{"light":"/fs/raw/secret"}}}}}`

func answer(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) }
}

// The answer's shape is the fixture of the SDK's esp32/tests/avatar_model_harness.c and
// test_avatar_clips.py.
func TestMuseIdentityComesFromTheGadgetAPI(t *testing.T) {
	h, _ := online(t, func(h *harness, _ *State, _ *Config) {
		h.fake.gadget = map[string]http.HandlerFunc{"/api/gadget/identity": answer(testIdentityBody)}
	})
	id, err := h.client.MuseIdentity(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if id.Name != "Fixture" || id.Revision != "1795625000123" || !strings.HasSuffix(id.Still, "still&appearance=light") {
		t.Errorf("identity = %+v", id)
	}
	if len(id.Clips) != 1 || !strings.HasSuffix(id.Clips["idle"], "appearance=light") {
		t.Errorf("clips = %v", id.Clips)
	}
}

func TestADarkStillIsBetterThanNone(t *testing.T) {
	id, err := parseIdentity([]byte(`{"ok":true,"result":{"avatar":{"image":{"dark":"/api/gadget/identity/avatar?a=dark"}}}}`))
	if err != nil || id.Still != "/api/gadget/identity/avatar?a=dark" {
		t.Errorf("%+v, %v", id, err)
	}
}

func TestOddIdentities(t *testing.T) {
	for body, ok := range map[string]bool{
		`{"ok":true,"result":{"name":"A"}}`:                                                     true,
		`{"ok":true,"result":{"name":7,"updated_ms":"soon","avatar":null}}`:                     true,
		`{"ok":true,"result":{"avatar":{"image":null,"video_variants":[]}}}`:                    true,
		`{"ok":true,"result":{"avatar":{"image":{"light":"https://example.com/x"}}}}`:           true,
		`{"ok":true,"result":{"avatar":{"image":{"light":"/api/gadget/identity/avatar?a b"}}}}`: true,
		`{"ok":false,"result":{"name":"A"}}`:                                                    false,
		`{"ok":true,"result":null}`:                                                             false,
		`{"ok":true}`:                                                                           false,
		`[]`:                                                                                    false,
		`{"ok":true,`:                                                                           false,
	} {
		id, err := parseIdentity([]byte(body))
		if (err == nil) != ok || id.Still != "" || len(id.Clips) != 0 {
			t.Errorf("%s: %+v, %v", body, id, err)
		}
	}
}

// serve gives data as a VM does: in ranges, with an ETag.
func serve(data []byte, etag string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if etag != "" {
			w.Header().Set("ETag", etag)
		}
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
	}
}

func TestReadAvatar(t *testing.T) {
	const url = "/api/gadget/identity/avatar?variant=still"
	data := testWAV(2*fileChunk + 5)
	h, _ := online(t, func(h *harness, _ *State, _ *Config) {
		h.fake.gadget = map[string]http.HandlerFunc{url: serve(data, `"v1"`)}
	})
	ctx := context.Background()
	got, etag, unchanged, err := h.client.ReadAvatar(ctx, url, 1<<20, "")
	if err != nil || unchanged || etag != `"v1"` || !bytes.Equal(got, data) {
		t.Fatalf("%d bytes, %q, %v, %v", len(got), etag, unchanged, err)
	}
	before := len(h.fake.log())
	if got, etag, unchanged, err = h.client.ReadAvatar(ctx, url, 1<<20, `"v1"`); err != nil || !unchanged || etag != `"v1"` || got != nil {
		t.Errorf("a known copy: %d bytes, %q, %v, %v", len(got), etag, unchanged, err)
	}
	if n := len(h.fake.log()) - before; n != 1 {
		t.Errorf("a known copy took %d requests", n)
	}
	if got, _, unchanged, err = h.client.ReadAvatar(ctx, url, 1<<20, `"v0"`); err != nil || unchanged || !bytes.Equal(got, data) {
		t.Errorf("an old copy: %d bytes, %v, %v", len(got), unchanged, err)
	}
	if _, _, _, err := h.client.ReadAvatar(ctx, "/fs/raw/secret", 1<<20, ""); err == nil {
		t.Error("a file that is not the avatar's was asked for")
	}
}

func TestReadFile(t *testing.T) {
	data := testWAV(2 * fileChunk) // ends exactly where a piece does
	part := func(status int, contentRange, etag string, body []byte) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			if contentRange != "" {
				w.Header().Set("Content-Range", contentRange)
			}
			if etag != "" {
				w.Header().Set("ETag", etag)
			}
			w.WriteHeader(status)
			_, _ = w.Write(body)
		}
	}
	// then answers the first piece as a VM would, and the rest as given.
	then := func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.Header.Get("Range"), "bytes=0-") {
				serve(data, `"v1"`)(w, r)
			} else {
				next(w, r)
			}
		}
	}
	unsized := func(w http.ResponseWriter, r *http.Request) {
		rec := &bareRange{ResponseWriter: w}
		serve(data, "")(rec, r)
	}
	h, _ := online(t, nil)
	for name, tc := range map[string]struct {
		serve http.HandlerFunc
		limit int
		want  []byte
		err   error // nil with no want: any error
	}{
		"in ranges":               {serve: serve(data, ""), limit: 1 << 20, want: data},
		"exactly the limit":       {serve: serve(data, `"v1"`), limit: len(data), want: data},
		"over the limit":          {serve: serve(data, `"v1"`), limit: len(data) - 1, err: ErrFileTooBig},
		"far over the limit":      {serve: serve(data, ""), limit: 10, err: ErrFileTooBig},
		"empty":                   {serve: serve(nil, ""), limit: 10, want: []byte{}},
		"no sizes given":          {serve: unsized, limit: 1 << 20, want: data},
		"whole, ranges ignored":   {serve: part(200, "", "", data[:100]), limit: 100, want: data[:100]},
		"whole and too big":       {serve: part(200, "", "", data[:101]), limit: 100, err: ErrFileTooBig},
		"missing":                 {serve: part(404, "", "", nil), limit: 100, err: ErrFileNotFound},
		"refused":                 {serve: part(403, "", "", nil), limit: 100},
		"another range":           {serve: part(206, "bytes 5-9/10", "", data[:5]), limit: 100, err: errOtherPart},
		"shorter than it says":    {serve: part(206, "bytes 0-9/10", "", data[:5]), limit: 100, err: errOtherPart},
		"more than was asked for": {serve: part(206, "", "", data[:50]), limit: 10, err: errOtherPart},
		"another file half way":   {serve: then(serve(data, `"v2"`)), limit: 1 << 20, err: errFileChanged},
		"another size half way":   {serve: then(part(206, "bytes 262144-262145/262146", `"v1"`, data[:2])), limit: 1 << 20, err: errFileChanged},
		"gone half way":           {serve: then(part(416, "bytes */9", `"v1"`, nil)), limit: 1 << 20, err: errFileChanged},
		"a page half way":         {serve: then(part(200, "", `"v1"`, data)), limit: 1 << 20},
	} {
		h.fake.mu.Lock()
		h.fake.daemon = map[string]http.HandlerFunc{"/fs/raw/workspace/a%20file": tc.serve}
		h.fake.mu.Unlock()
		got, err := h.client.ReadFile(context.Background(), "/workspace/a file", tc.limit)
		switch {
		case tc.want != nil && (err != nil || !bytes.Equal(got, tc.want)):
			t.Errorf("%s: %d bytes, %v", name, len(got), err)
		case tc.want == nil && (err == nil || got != nil || tc.err != nil && !errors.Is(err, tc.err)):
			t.Errorf("%s: %d bytes, %v; want %v", name, len(got), err, tc.err)
		}
	}
}

// bareRange leaves out what says how much there is.
type bareRange struct{ http.ResponseWriter }

func (b *bareRange) WriteHeader(status int) {
	b.Header().Del("Content-Range")
	b.Header().Del("Content-Length")
	b.ResponseWriter.WriteHeader(status)
}
