// The paired Muse's identity and files: its name and avatar, read over the device's session. This
// follows esp32/main/avatar_sync.c, avatar_identity.c, avatar_clip_refs.c and vm_file_path.h in
// Meta's Muse Gadget SDK, Copyright (c) Meta Platforms, Inc. and affiliates, licensed under the
// Apache License, Version 2.0.

package muse

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

// AvatarClips are the phone app's animation families the identity may name, in the SDK's order.
var AvatarClips = []string{"idle", "waking", "working", "making_something", "waiting_for_subagents", "milestone_level_up"}

// The identity and the avatar's files are on the VM's Gadget API, which hands out the files as URLs of
// its own and never as paths (esp32/docs/avatar-sources.md in the SDK).
const (
	identityPath    = "/api/gadget/identity"
	avatarURLPrefix = identityPath + "/avatar?"
	maxAvatarURL    = 511
)

// MuseIdentity is who the paired Muse is, as far as a gadget is told.
type MuseIdentity struct {
	Name string
	// Revision changes whenever the identity or any avatar file does. Empty is not known.
	Revision string
	// Still is the URL of the avatar's still image, for ReadAvatar, and empty while there is none.
	Still string
	// Clips maps an animation family (AvatarClips) to the URL of its MP4.
	Clips map[string]string
	// Raw is the whole result, for finding out what else a Muse says about itself.
	Raw json.RawMessage
}

// MuseIdentity asks Muse who it is: its name and its avatar's files.
func (c *Client) MuseIdentity(ctx context.Context) (MuseIdentity, error) {
	s, err := c.online()
	if err != nil {
		return MuseIdentity{}, err
	}
	r, err := s.fetch(ctx, frame{
		kind: frameRequest, service: serviceGadget, verb: http.MethodGet, path: identityPath,
		headers: []header{{"x-request-id", uuid4()}, {"x-app-id", appID}}, endBody: true,
	}, 20*time.Second)
	if err != nil {
		return MuseIdentity{}, err
	}
	if r.status/100 != 2 {
		return MuseIdentity{}, fmt.Errorf("muse: identity: HTTP %d", r.status)
	}
	return parseIdentity(r.body)
}

// parseIdentity reads GET /api/gadget/identity's answer. What it says of the avatar may be missing, while
// there is none yet, and a clip that is not as expected is left out rather than failing the rest.
func parseIdentity(body []byte) (MuseIdentity, error) {
	var id MuseIdentity
	var whole struct {
		OK     bool            `json:"ok"`
		Result json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal(body, &whole); err != nil {
		return id, fmt.Errorf("muse: identity: %w", err)
	}
	var result map[string]json.RawMessage
	if json.Unmarshal(whole.Result, &result) != nil || result == nil || !whole.OK {
		return id, errors.New("muse: identity: not an identity")
	}
	id.Raw = whole.Result
	_ = json.Unmarshal(result["name"], &id.Name)
	var updated int64
	if json.Unmarshal(result["updated_ms"], &updated) == nil && updated > 0 {
		id.Revision = strconv.FormatInt(updated, 10)
	}
	var avatar map[string]json.RawMessage
	_ = json.Unmarshal(result["avatar"], &avatar)
	// The light files are made for the white the app shows the avatar on. A clip in the dark only is left
	// out, and the app shows the still or another clip there; for the still there is nothing else.
	if id.Still = avatarURL(avatar["image"], "light"); id.Still == "" {
		id.Still = avatarURL(avatar["image"], "dark")
	}
	var clips map[string]json.RawMessage
	_ = json.Unmarshal(avatar["video_variants"], &clips)
	id.Clips = map[string]string{}
	for name, urls := range clips {
		if url := avatarURL(urls, "light"); url != "" {
			id.Clips[name] = url
		}
	}
	return id, nil
}

// avatarURL is one of {"light": URL, "dark": URL}, if it is there and is one of the Gadget API's avatar
// files.
func avatarURL(raw json.RawMessage, appearance string) string {
	var urls map[string]json.RawMessage
	var url string
	if json.Unmarshal(raw, &urls) != nil || json.Unmarshal(urls[appearance], &url) != nil || !avatarURLOK(url) {
		return ""
	}
	return url
}

func avatarURLOK(url string) bool {
	if len(url) <= len(avatarURLPrefix) || len(url) > maxAvatarURL || !strings.HasPrefix(url, avatarURLPrefix) {
		return false
	}
	for _, c := range []byte(url) {
		if c <= ' ' || c >= 0x7f || c == '"' || c == '\\' || c == '#' {
			return false
		}
	}
	return true
}

// ReadAvatar reads one of the identity's avatar files by its URL, at most limit bytes, and returns it with
// its ETag. known is the ETag of the copy the caller has from the same URL, or empty: when that is still
// the file, unchanged is true and there is no data.
func (c *Client) ReadAvatar(ctx context.Context, url string, limit int, known string) (data []byte, etag string, unchanged bool, err error) {
	if !avatarURLOK(url) {
		return nil, "", false, errors.New("muse: not an avatar file")
	}
	s, err := c.online()
	if err != nil {
		return nil, "", false, err
	}
	data, etag, err = s.readRanges(ctx, serviceGadget, url, limit, strongETag(known))
	if errors.Is(err, errUnchanged) {
		return nil, etag, true, nil
	}
	return data, etag, false, err
}

// filePath is a VM path as an /fs/raw request, escaped as a path and never as a query.
func filePath(path string) string {
	path = strings.TrimLeft(path, "/")
	var b strings.Builder
	b.WriteString("/fs/raw/")
	for i := 0; i < len(path); i++ {
		c := path[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("-._~/", c) >= 0 {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// Schema describes JSON by its shape alone: every key with the type of its value, and strings only
// as a length and an extension, so nothing of the owner's leaks into a log.
func Schema(raw json.RawMessage) string {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return "?"
	}
	var b strings.Builder
	var walk func(prefix string, v any)
	walk = func(prefix string, v any) {
		switch t := v.(type) {
		case map[string]any:
			keys := make([]string, 0, len(t))
			for k := range t {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				walk(prefix+"."+k, t[k])
			}
		case []any:
			fmt.Fprintf(&b, "%s=array[%d] ", prefix, len(t))
			if len(t) > 0 {
				walk(prefix+"[0]", t[0])
			}
		case string:
			ext := ""
			if i := strings.LastIndexByte(t, '.'); i >= 0 && len(t)-i <= 6 && !strings.ContainsAny(t[i:], "/ ") {
				ext = t[i:]
			}
			fmt.Fprintf(&b, "%s=str%s ", prefix, ext)
		case nil:
			fmt.Fprintf(&b, "%s=null ", prefix)
		default:
			fmt.Fprintf(&b, "%s=%T ", prefix, t)
		}
	}
	walk("", v)
	return b.String()
}
