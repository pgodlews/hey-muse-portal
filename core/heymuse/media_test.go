package heymuse

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"strings"
	"testing"
	"time"

	"github.com/pgodlews/hey-muse-portal/core/muse"
)

func TestAskedFor(t *testing.T) {
	const never = -1
	for name, tc := range map[string]struct {
		v    engagement
		want bool
	}{
		"in the open question":     {engagement{turnOpen: true, sinceTurn: never, sinceCall: never}, true},
		"just after the question":  {engagement{sinceTurn: time.Minute, sinceCall: never}, true},
		"long after the question":  {engagement{sinceTurn: time.Hour, sinceCall: never}, false},
		"in a call":                {engagement{callOpen: true, sinceTurn: never, sinceCall: never}, true},
		"just after a call":        {engagement{sinceTurn: never, sinceCall: time.Minute}, true},
		"long after a call":        {engagement{sinceTurn: never, sinceCall: time.Hour}, false},
		"with nobody there at all": {engagement{sinceTurn: never, sinceCall: never}, false},
	} {
		if got := askedFor(tc.v); got != tc.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func testJPEG(t *testing.T, w, h int) []byte {
	var b bytes.Buffer
	if err := jpeg.Encode(&b, image.NewGray(image.Rect(0, 0, w, h)), nil); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// testMP3 is n frames of 128 kbit/s at 44.1 kHz, 417 bytes and 26 ms each.
func testMP3(n int) []byte {
	frame := make([]byte, 417)
	copy(frame, []byte{0xff, 0xfb, 0x90, 0x00})
	return bytes.Repeat(frame, n)
}

func mediaApp(t *testing.T, file []byte, err error) (*App, *fakeHost, map[string]muse.Command) {
	h := newHost()
	a, aerr := NewApp(t.TempDir(), "Portal", "test", h)
	if aerr != nil {
		t.Fatal(aerr)
	}
	a.readFile = func(_ context.Context, _ string, limit int) ([]byte, error) {
		if err == nil && len(file) > limit {
			return nil, muse.ErrFileTooBig
		}
		return file, err
	}
	commands := map[string]muse.Command{}
	for _, c := range a.mediaCommands() {
		commands[c.Name] = c
	}
	return a, h, commands
}

// How Muse is told of the two commands: noise_control.cpp in the SDK.
func TestMediaCommandsAreDeclaredAsInTheSDK(t *testing.T) {
	_, _, commands := mediaApp(t, nil, nil)
	picture, sound := commands["display.show_image"], commands["sound.play"]
	if picture.Timeout != 90*time.Second || len(picture.Required) != 1 || picture.Required[0].Name != "path" ||
		len(picture.Optional) != 1 || picture.Optional[0].Name != "duration_ms" || picture.Optional[0].Type != muse.Integer {
		t.Errorf("display.show_image = %+v", picture)
	}
	if !strings.Contains(picture.Description, "2160x1440") {
		t.Errorf("the description does not name the screen: %s", picture.Description)
	}
	if sound.Timeout != time.Minute || len(sound.Required) != 1 || sound.Required[0].Name != "path" || len(sound.Optional) != 0 {
		t.Errorf("sound.play = %+v", sound)
	}
}

func TestShowImage(t *testing.T) {
	good := testJPEG(t, 640, 480)
	wide := testJPEG(t, 9000, 100)
	for name, tc := range map[string]struct {
		args    string
		file    []byte
		readErr error
		problem string
		shown   string // the host's event, or none
		err     string // how the error starts
	}{
		"as asked":           {args: `{"path":"workspace/a.jpg","duration_ms":8000}`, file: good, shown: "scale 1, 8000 ms"},
		"no duration":        {args: `{"path":"a.jpg"}`, file: good, shown: "scale 1, 5000 ms"},
		"until a tap":        {args: `{"path":"a.jpg","duration_ms":0}`, file: good, shown: "scale 1, 0 ms"},
		"too short":          {args: `{"path":"a.jpg","duration_ms":10}`, file: good, shown: "scale 1, 1000 ms"},
		"too long":           {args: `{"path":"a.jpg","duration_ms":1e12}`, file: good, shown: "scale 1, 60000 ms"},
		"larger than needed": {args: `{"path":"a.jpg"}`, file: wide, shown: "scale 4, 5000 ms"},
		"negative":           {args: `{"path":"a.jpg","duration_ms":-1}`, file: good, err: "invalid_params"},
		"not a number":       {args: `{"path":"a.jpg","duration_ms":"5"}`, file: good, err: "invalid_params"},
		"no path":            {args: `{}`, file: good, err: "invalid_params"},
		"odd path":           {args: `{"path":7}`, file: good, err: "invalid_params"},
		"only slashes":       {args: `{"path":"//"}`, file: good, err: "invalid_params"},
		"upwards":            {args: `{"path":"a/../../b"}`, file: good, err: "invalid_params"},
		"a line break":       {args: `{"path":"a\nb"}`, file: good, err: "invalid_params"},
		"a long path":        {args: `{"path":"` + strings.Repeat("a", 201) + `"}`, file: good, err: "invalid_params"},
		"may not":            {args: `{"path":"a.jpg"}`, file: good, problem: "busy: no", err: "busy: no"},
		"not there":          {args: `{"path":"a.jpg"}`, readErr: muse.ErrFileNotFound, err: "not_found"},
		"refused":            {args: `{"path":"a.jpg"}`, readErr: errors.New("HTTP 403"), err: "download_failed"},
		"empty":              {args: `{"path":"a.jpg"}`, file: []byte{}, err: "empty"},
		"too many bytes":     {args: `{"path":"a.jpg"}`, file: make([]byte, maxPicture+1), err: "too_large"},
		"not a picture":      {args: `{"path":"a.jpg"}`, file: []byte("<html>not found</html>"), err: "not_jpeg"},
		"cut in the header":  {args: `{"path":"a.jpg"}`, file: good[:50], err: "not_jpeg"},
		"cut in the picture": {args: `{"path":"a.jpg"}`, file: good[:len(good)-20], err: "not_jpeg"},
		"too many pixels":    {args: `{"path":"a.jpg"}`, file: enlarged(good, 15000, 15000), err: "too_large"},
	} {
		_, h, commands := mediaApp(t, tc.file, tc.readErr)
		h.problem = tc.problem
		got, err := commands["display.show_image"].Handler(context.Background(), json.RawMessage(tc.args))
		if tc.err != "" {
			if err == nil || !strings.HasPrefix(err.Error(), tc.err) || len(h.events) != 0 {
				t.Errorf("%s: %v, %v, %d events", name, got, err, len(h.events))
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if e := h.next(t); !strings.HasSuffix(e, tc.shown) {
			t.Errorf("%s: %s", name, e)
		}
		answer := got.(map[string]any)
		for _, key := range []string{"shown_for_ms", "width", "height", "scale", "bytes", "download_ms"} {
			if _, ok := answer[key]; !ok {
				t.Errorf("%s: the answer has no %s", name, key)
			}
		}
	}
}

// enlarged has a JPEG claim another size in its frame header.
func enlarged(b []byte, w, h int) []byte {
	out := bytes.Clone(b)
	i := bytes.Index(out, []byte{0xff, 0xc0})
	out[i+5], out[i+6], out[i+7], out[i+8] = byte(h>>8), byte(h), byte(w>>8), byte(w)
	return out
}

func TestAPictureOvertakenByANewerOneIsNotShown(t *testing.T) {
	a, h, commands := mediaApp(t, testJPEG(t, 10, 10), nil)
	read, arrived, release := a.readFile, make(chan struct{}), make(chan struct{})
	a.readFile = func(ctx context.Context, path string, limit int) ([]byte, error) {
		if path == "old.jpg" {
			close(arrived)
			<-release
		}
		return read(ctx, path, limit)
	}
	old := make(chan error)
	go func() {
		_, err := commands["display.show_image"].Handler(context.Background(), json.RawMessage(`{"path":"old.jpg"}`))
		old <- err
	}()
	<-arrived
	if _, err := commands["display.show_image"].Handler(context.Background(), json.RawMessage(`{"path":"new.jpg"}`)); err != nil {
		t.Error(err)
	}
	close(release)
	if err := <-old; err == nil || !strings.HasPrefix(err.Error(), "interrupted") {
		t.Errorf("the old one: %v", err)
	}
	if h.next(t); len(h.events) != 0 {
		t.Error("the old picture was shown over the new one")
	}
}

func TestPlaySound(t *testing.T) {
	id3 := append([]byte{'I', 'D', '3', 4, 0, 0, 0, 0, 0, 20}, make([]byte, 20)...)
	for name, tc := range map[string]struct {
		args    string
		file    []byte
		problem string
		bytes   int // what is played
		cut     bool
		err     string
	}{
		"as asked":         {file: testMP3(100), bytes: 41700},
		"with a tag":       {file: append(id3, testMP3(10)...), bytes: 4170},
		"cut short":        {file: testMP3(10)[:4000], bytes: 9 * 417},
		"over 30 seconds":  {file: testMP3(1200), bytes: 1148 * 417, cut: true},
		"may not":          {file: testMP3(10), problem: "busy: no", err: "busy: no"},
		"too big":          {file: testMP3(1300), err: "too_large"},
		"empty":            {file: []byte{}, err: "empty"},
		"not an MP3":       {file: bytes.Repeat([]byte("RIFF....WAVE"), 100), err: "not_mp3"},
		"only a tag":       {file: id3, err: "not_mp3"},
		"a tag that lies":  {file: append([]byte{'I', 'D', '3', 4, 0, 0, 127, 127, 127, 127}, testMP3(3)...), err: "not_mp3"},
		"no path":          {args: `{}`, file: testMP3(10), err: "bad_params"},
		"a path up":        {args: `{"path":"../x"}`, file: testMP3(10), err: "bad_params"},
		"a path too long":  {args: `{"path":"` + strings.Repeat("a", 256) + `"}`, file: testMP3(10), err: "bad_params"},
		"not even an args": {args: `[]`, file: testMP3(10), err: "bad_params"},
	} {
		_, h, commands := mediaApp(t, tc.file, nil)
		h.problem = tc.problem
		args := tc.args
		if args == "" {
			args = `{"path":"workspace/chime.mp3"}`
		}
		got, err := commands["sound.play"].Handler(context.Background(), json.RawMessage(args))
		if tc.err != "" {
			if err == nil || !strings.HasPrefix(err.Error(), tc.err) || len(h.events) != 0 {
				t.Errorf("%s: %v, %v", name, got, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if e := h.next(t); e != "sound: "+itoa(tc.bytes)+" bytes" {
			t.Errorf("%s: %s", name, e)
		}
		answer := got.(map[string]any)
		if answer["queued"] != true || answer["truncated"] != tc.cut || answer["bytes"] != len(tc.file) {
			t.Errorf("%s: %v", name, answer)
		}
		if ms := answer["duration_ms"].(int64); ms <= 0 || ms > 30000 {
			t.Errorf("%s: %d ms", name, ms)
		}
	}
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

func FuzzCutMP3(f *testing.F) {
	f.Add(testMP3(3))
	f.Add([]byte("ID3"))
	f.Fuzz(func(t *testing.T, data []byte) {
		out, length, _, err := cutMP3(data, time.Second)
		if err == nil && (len(out) > len(data) || length > time.Second || length <= 0) {
			t.Errorf("%d bytes of %d, %v", len(out), len(data), length)
		}
	})
}
