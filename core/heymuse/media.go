// Muse shows a picture or plays a sound on the Portal: display.show_image and sound.play, with the
// names, parameters, limits and answers of esp32/main/session_image_core.c, sound_play.c and
// noise_control.cpp in Meta's Muse Gadget SDK, Copyright (c) Meta Platforms, Inc. and affiliates,
// licensed under the Apache License, Version 2.0. Modified: rewritten in Go, and the descriptions
// say what a Portal can show.

package heymuse

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image/jpeg"
	"log/slog"
	"strings"
	"time"

	"github.com/pgodlews/hey-muse-portal/core/muse"
)

const (
	maxPicture        = 4 << 20 // JPEG_MAX_BYTES
	maxPicturePixels  = 40_000_000
	maxPictureSide    = 16_000
	maxPicturePath    = 200
	pictureTimeout    = 90 * time.Second
	defaultPictureMs  = 5_000
	minPictureMs      = 1_000
	maxPictureMs      = 60_000
	maxSound          = 512 << 10 // SOUND_MAX_BYTES
	maxSoundPath      = 255
	maxSoundLength    = 30 * time.Second
	soundTimeout      = 60 * time.Second
	mediaDownloadTime = 45 * time.Second
)

// askedForWindow is how long after a turn or a call what Muse does still counts as asked for: it says it
// is making a picture, and the picture comes a minute later.
const askedForWindow = 3 * time.Minute

// engagement is who is talking to Muse at the Portal when a command arrives.
type engagement struct {
	// turnOpen and callOpen are whether a question or a call is on, and the two times are how long ago the
	// last one ended, or negative when there has been none.
	turnOpen, callOpen   bool
	sinceTurn, sinceCall time.Duration
}

// askedFor is whether a command is part of what somebody at the Portal has just asked for. Muse does not
// say: a command for a question asked here comes on the control stream like one from the Muse app or one
// Muse sends by itself (seen on a Portal in December 2026). So it goes by whether anybody has just been
// talking to Muse here, and everything else counts as Muse's own doing.
func askedFor(e engagement) bool {
	recent := func(d time.Duration) bool { return d >= 0 && d <= askedForWindow }
	return e.turnOpen || e.callOpen || recent(e.sinceTurn) || recent(e.sinceCall)
}

func (a *App) askedFor() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	since := func(t time.Time) time.Duration {
		if t.IsZero() {
			return -1
		}
		return time.Since(t)
	}
	return askedFor(engagement{
		turnOpen: a.turn != nil, callOpen: a.call != nil,
		sinceTurn: since(a.turnEnded), sinceCall: since(a.callEnded),
	})
}

// mediaCommands are the two commands, as the SDK declares them.
func (a *App) mediaCommands() []muse.Command {
	w, h := a.host.ScreenWidth(), a.host.ScreenHeight()
	return []muse.Command{
		{
			Name: "display.show_image",
			Description: fmt.Sprintf("Show a picture on this gadget's screen for duration_ms, then go back to what it was "+
				"showing. This is how to show any picture here, including one you make for the user: make or find it "+
				"first (generate one if they ask for a new or random picture), save it on this VM as a JPEG of at most "+
				"%dx%d pixels, quality about 80 and under 4 MB, and pass its path. The screen is %dx%d: a picture of "+
				"another shape is shown whole, with black beside it. The gadget downloads the file over its own "+
				"connection and replies once the picture is on screen, with its size and how long the download took; an "+
				"error says what to fix.", w, h, w, h),
			Required: []muse.Param{{Name: "path", Type: muse.String,
				Description: "Path of the JPEG on this VM, relative to the home folder, e.g. workspace/picture.jpg."}},
			Optional: []muse.Param{{Name: "duration_ms", Type: muse.Integer,
				Description: "How long to show it, in ms: 1000 to 60000, default 5000; 0 keeps it until a tap."}},
			Timeout: pictureTimeout,
			Handler: logged("display.show_image", a.showImage),
		},
		{
			Name:        "sound.play",
			Description: "Plays an MP3 saved on this VM on the speaker (max 512 KB, cut at 30 s). Success means queued.",
			Required:    []muse.Param{{Name: "path", Type: muse.String, Description: "e.g. workspace/chime.mp3"}},
			Timeout:     soundTimeout,
			Handler:     logged("sound.play", a.playSound),
		},
	}
}

// showImage answers once the picture is on the screen.
func (a *App) showImage(ctx context.Context, raw json.RawMessage) (any, error) {
	asked := a.askedFor()
	path, ms, err := pictureParams(raw)
	if err != nil {
		return nil, err
	}
	if why := a.host.PictureProblem(asked); why != "" {
		return nil, errors.New(why)
	}
	a.mu.Lock()
	a.pictures++
	n := a.pictures
	a.mu.Unlock()
	data, took, err := a.download(ctx, path, maxPicture)
	if err != nil {
		return nil, err
	}
	w, h, err := checkJPEG(data)
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	newest := n == a.pictures
	a.mu.Unlock()
	if !newest {
		return nil, errors.New("interrupted: a newer picture was sent while this one was downloading")
	}
	scale := pictureScale(w, h, a.host.ScreenWidth(), a.host.ScreenHeight())
	if why := a.host.ShowPicture(data, scale, ms, asked); why != "" {
		return nil, errors.New(why)
	}
	slog.Info("muse: picture shown", "asked", asked, "bytes", len(data), "size", fmt.Sprintf("%dx%d", w, h), "scale", scale,
		"for_ms", ms, "download_ms", took.Milliseconds())
	return map[string]any{
		"shown_for_ms": ms, "width": w, "height": h, "scale": scale, "bytes": len(data), "download_ms": took.Milliseconds(),
	}, nil
}

// playSound answers once the sound is queued: it starts at once, or after what Muse is saying.
func (a *App) playSound(ctx context.Context, raw json.RawMessage) (any, error) {
	asked := a.askedFor()
	path, err := soundParams(raw)
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	busy := a.sounding
	a.sounding = true
	a.mu.Unlock()
	if busy {
		return nil, errors.New("busy: another sound is being fetched; try again after it")
	}
	defer func() {
		a.mu.Lock()
		a.sounding = false
		a.mu.Unlock()
	}()
	if why := a.host.SoundProblem(asked); why != "" {
		return nil, errors.New(why)
	}
	data, took, err := a.download(ctx, path, maxSound)
	if err != nil {
		return nil, err
	}
	sound, length, truncated, err := cutMP3(data, maxSoundLength)
	if err != nil {
		return nil, err
	}
	if why := a.host.PlaySound(sound, asked); why != "" {
		return nil, errors.New(why)
	}
	slog.Info("muse: sound queued", "asked", asked, "bytes", len(data), "ms", length.Milliseconds(), "truncated", truncated,
		"download_ms", took.Milliseconds())
	return map[string]any{
		"queued": true, "duration_ms": length.Milliseconds(), "truncated": truncated, "bytes": len(data),
	}, nil
}

// logged has what went wrong with a command in the log as well as in the answer to Muse.
func logged(name string, run muse.Handler) muse.Handler {
	return func(ctx context.Context, raw json.RawMessage) (any, error) {
		out, err := run(ctx, raw)
		if err != nil {
			slog.Warn("muse: a command was not carried out", "command", name, "why", err)
		}
		return out, err
	}
}

func pictureParams(raw json.RawMessage) (path string, ms int, err error) {
	var in struct {
		Path     json.RawMessage `json:"path"`
		Duration json.RawMessage `json:"duration_ms"`
	}
	_ = json.Unmarshal(raw, &in)
	_ = json.Unmarshal(in.Path, &path)
	if path == "" {
		return "", 0, errors.New("invalid_params: path is required: the JPEG's path on this VM, e.g. workspace/picture.jpg")
	}
	if err := checkPath(path, maxPicturePath); err != nil {
		return "", 0, fmt.Errorf("invalid_params: %w", err)
	}
	if len(in.Duration) == 0 || string(in.Duration) == "null" {
		return path, defaultPictureMs, nil
	}
	var d float64
	if json.Unmarshal(in.Duration, &d) != nil {
		return "", 0, errors.New("invalid_params: duration_ms must be a number of milliseconds")
	}
	switch {
	case d < 0:
		return "", 0, errors.New("invalid_params: duration_ms must be 0 (until dismissed) or 1000 to 60000")
	case d == 0:
		return path, 0, nil
	}
	return path, int(min(max(d, minPictureMs), maxPictureMs)), nil
}

func soundParams(raw json.RawMessage) (string, error) {
	var in struct {
		Path json.RawMessage `json:"path"`
	}
	var path string
	_ = json.Unmarshal(raw, &in)
	_ = json.Unmarshal(in.Path, &path)
	if path == "" {
		return "", errors.New("bad_params: path is required: the MP3's path on this VM, e.g. workspace/chime.mp3")
	}
	if err := checkPath(path, maxSoundPath); err != nil {
		return "", fmt.Errorf("bad_params: %w", err)
	}
	return path, nil
}

func checkPath(path string, limit int) error {
	if len(path) > limit {
		return fmt.Errorf("path is too long (at most %d characters)", limit)
	}
	for _, c := range []byte(path) {
		if c < ' ' || c == 0x7f {
			return errors.New("path has a control character")
		}
	}
	for part := range strings.SplitSeq(path, "/") {
		if part == ".." {
			return errors.New("path must not go up with ..")
		}
	}
	if strings.Trim(path, "/") == "" {
		return errors.New("path names no file")
	}
	return nil
}

// download reads one of the VM's files, and says what is wrong in words Muse can act on.
func (a *App) download(ctx context.Context, path string, limit int) ([]byte, time.Duration, error) {
	fetch, cancel := context.WithTimeout(ctx, mediaDownloadTime)
	defer cancel()
	start := time.Now()
	data, err := a.readFile(fetch, path, limit)
	switch {
	case ctx.Err() != nil:
		return nil, 0, errors.New("interrupted: the connection ended")
	case fetch.Err() != nil:
		return nil, 0, errors.New("timed_out: the download took too long; send a smaller file")
	case errors.Is(err, muse.ErrFileNotFound):
		return nil, 0, errors.New("not_found: there is no file at that path on this VM")
	case errors.Is(err, muse.ErrFileTooBig):
		return nil, 0, fmt.Errorf("too_large: the file is over %d KB; send a smaller one", limit>>10)
	case err != nil:
		return nil, 0, fmt.Errorf("download_failed: %w", err)
	case len(data) == 0:
		return nil, 0, errors.New("empty: the file has nothing in it")
	}
	return data, time.Since(start), nil
}

// checkJPEG is the size of a JPEG that is all there. Android draws one cut short with the rest gray.
func checkJPEG(data []byte) (width, height int, err error) {
	c, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return 0, 0, errors.New("not_jpeg: the file is not a valid JPEG")
	}
	if c.Width < 1 || c.Height < 1 || c.Width > maxPictureSide || c.Height > maxPictureSide || c.Width*c.Height > maxPicturePixels {
		return 0, 0, fmt.Errorf("too_large: the picture is %dx%d pixels; resize it to the screen", c.Width, c.Height)
	}
	// The last scan has to be followed by the end marker. Neither can occur inside a scan's own data, and
	// a thumbnail's markers come before the picture's.
	scan, end := bytes.LastIndex(data, []byte{0xff, 0xda}), bytes.LastIndex(data, []byte{0xff, 0xd9})
	if scan < 0 || end < scan {
		return 0, 0, errors.New("not_jpeg: the JPEG is cut short")
	}
	return c.Width, c.Height, nil
}

// pictureScale is what to divide the picture's size by as it is decoded, a power of two, so that it is no
// smaller than the screen needs and never needs more than about four screens of memory.
func pictureScale(w, h, screenW, screenH int) int {
	scale := 1
	for screenW > 0 && screenH > 0 && (w/(scale*2) >= screenW || h/(scale*2) >= screenH) {
		scale *= 2
	}
	return scale
}

func (a *App) readVMFile(ctx context.Context, path string, limit int) ([]byte, error) {
	a.mu.Lock()
	r := a.client
	a.mu.Unlock()
	if r == nil {
		return nil, muse.ErrOffline
	}
	return r.c.ReadFile(ctx, path, limit)
}
