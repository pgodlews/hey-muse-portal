// Reading a file over the device's session, in ranges. The rules follow download() in
// esp32/main/sound_play.c and face_head_header() in esp32/main/mg_face_core.c in Meta's Muse Gadget
// SDK, Copyright (c) Meta Platforms, Inc. and affiliates, licensed under the Apache License,
// Version 2.0. Modified: rewritten in Go.

package muse

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// fileChunk is how much of a file one request asks for.
const fileChunk = 256 << 10

var (
	// ErrFileNotFound is a file the VM does not have.
	ErrFileNotFound = errors.New("no such file on this VM")
	// ErrFileTooBig is a file over the limit it was read with.
	ErrFileTooBig = errors.New("the file is too big")
	// errFileChanged is a file replaced while it was being read: half of each is neither.
	errFileChanged = errors.New("the file changed during the download")
	errOtherPart   = errors.New("the VM sent another part of the file than was asked for")
	// errUnchanged answers a read that named the copy it already has.
	errUnchanged = errors.New("the file has not changed")
)

// ReadFile reads a file of the paired Muse's by its path on the VM, at most limit bytes.
func (c *Client) ReadFile(ctx context.Context, path string, limit int) ([]byte, error) {
	s, err := c.online()
	if err != nil {
		return nil, err
	}
	data, _, err := s.readRanges(ctx, serviceDaemon, filePath(path), limit, "")
	return data, err
}

// readRanges reads the whole file at url, at most limit bytes, and returns it with its ETag if it
// has a strong one. known, if not empty, is the ETag of a copy the caller has: when that is still
// the file, the error is errUnchanged. Every piece has to be the part that was asked for, of the file
// the first one came from. There is no If-Range: a miss would send the whole file for one piece.
func (s *session) readRanges(ctx context.Context, service int, url string, limit int, known string) (data []byte, etag string, err error) {
	total := -1
	for {
		// One byte past the limit is enough to know that the file is over it.
		want := min(fileChunk, limit+1-len(data))
		headers := []header{
			{"Range", fmt.Sprintf("bytes=%d-%d", len(data), len(data)+want-1)},
			{"x-request-id", uuid4()},
			{"x-app-id", appID},
		}
		if len(data) == 0 && known != "" {
			headers = append(headers, header{"If-None-Match", known})
		}
		r, err := s.fetch(ctx, frame{
			kind: frameRequest, service: service, verb: http.MethodGet, path: url, headers: headers, endBody: true,
		}, 30*time.Second)
		if err != nil {
			return nil, "", err
		}
		first := len(data) == 0
		tag := strongETag(r.header("ETag"))
		if !first && etag != "" && tag != "" && tag != etag {
			return nil, "", errFileChanged // another file's answer, whatever its status
		}
		start, end, size := contentRange(r.header("Content-Range"))
		switch {
		case first && known != "" && r.status == http.StatusNotModified:
			return nil, known, errUnchanged
		case r.status == http.StatusRequestedRangeNotSatisfiable:
			// Asked from the end on: an empty file, or the last piece ended exactly there.
			if total >= 0 || size >= 0 && size != len(data) {
				return nil, "", errFileChanged
			}
			return data, etag, nil
		case r.status == http.StatusNotFound:
			return nil, "", ErrFileNotFound
		case r.status == http.StatusOK && first:
			// The whole file, ranges or not.
			if n, err := strconv.Atoi(r.header("Content-Length")); err == nil && n != len(r.body) {
				return nil, "", errOtherPart
			}
			if len(r.body) > limit {
				return nil, "", ErrFileTooBig
			}
			return r.body, tag, nil
		case r.status != http.StatusPartialContent:
			return nil, "", fmt.Errorf("the VM answered HTTP %d", r.status)
		}

		if etag == "" {
			etag = tag
		} else if tag != etag {
			return nil, "", errFileChanged
		}
		if len(r.body) > want {
			return nil, "", errOtherPart
		}
		if total >= 0 || size >= 0 {
			if total >= 0 && size >= 0 && size != total {
				return nil, "", errFileChanged
			}
			if size < 0 || start != len(data) || size < len(data) {
				return nil, "", errOtherPart
			}
			if total = size; total > limit {
				return nil, "", ErrFileTooBig
			}
			if len(r.body) == 0 || len(r.body) != min(total-len(data), want) || end != len(data)+len(r.body)-1 {
				return nil, "", errOtherPart
			}
		}
		data = append(data, r.body...)
		if len(data) > limit {
			return nil, "", ErrFileTooBig
		}
		if len(r.body) == 0 || len(data) == total {
			return data, etag, nil
		}
	}
}

// fetch sends one request that carries its whole body and waits for the whole answer. One given up on
// is withdrawn, so the VM does not go on sending it.
func (s *session) fetch(ctx context.Context, f frame, limit time.Duration) (*request, error) {
	r := &request{done: make(chan struct{})}
	id, err := s.open(f, r)
	if err != nil {
		return nil, err
	}
	defer s.forget(id)
	if err := s.await(ctx, r, limit); err != nil {
		select {
		case <-s.ended:
		default:
			_ = s.write(frame{service: f.service, stream: id, kind: frameReset, code: resetCanceled, reason: "canceled"})
		}
		return nil, err
	}
	return r, nil
}

// header is a header of the answer, or "".
func (r *request) header(name string) string {
	for _, h := range r.headers {
		if strings.EqualFold(h.key, name) {
			return strings.TrimSpace(h.value)
		}
	}
	return ""
}

// strongETag is the ETag if it can tell two files apart byte for byte and is safe to send back.
func strongETag(v string) string {
	if len(v) < 2 || len(v) > 128 || v[0] != '"' || v[len(v)-1] != '"' {
		return ""
	}
	for _, c := range []byte(v[1 : len(v)-1]) {
		if c <= ' ' || c >= 0x7f || c == '"' || c == '\\' {
			return ""
		}
	}
	return v
}

// contentRange reads "bytes 0-9/100", or "bytes */100" as a 416 has it. What is not there, or makes no
// sense, is -1.
func contentRange(v string) (start, end, size int) {
	const none = -1
	unit, rest, ok := strings.Cut(v, " ")
	span, total, ok2 := strings.Cut(strings.TrimSpace(rest), "/")
	size, err := parseSize(total)
	if !ok || !ok2 || !strings.EqualFold(unit, "bytes") || err != nil {
		return none, none, none
	}
	if span == "*" {
		return none, none, size
	}
	from, to, _ := strings.Cut(span, "-")
	start, err1 := parseSize(from)
	end, err2 := parseSize(to)
	if err1 != nil || err2 != nil || end < start || end >= size {
		return none, none, none
	}
	return start, end, size
}

func parseSize(v string) (int, error) {
	n, err := strconv.ParseUint(v, 10, 32)
	if err != nil || n > math.MaxInt32 {
		return -1, errors.New("not a size")
	}
	return int(n), nil
}
