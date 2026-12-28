package heymuse

import (
	"errors"
	"time"
)

var errNotMP3 = errors.New("not_mp3: the file is not an MP3 that can be played")

// mp3Frame reads a Layer III frame header: how long the frame is, and how long it plays.
func mp3Frame(b []byte) (size int, plays time.Duration, ok bool) {
	if len(b) < 4 || b[0] != 0xff || b[1]&0xe0 != 0xe0 || b[1]&0x06 != 0x02 {
		return 0, 0, false
	}
	version := b[1] >> 3 & 3 // 0 is MPEG 2.5, 2 is MPEG 2, 3 is MPEG 1
	bitrate, rate := int(b[2]>>4), int(b[2]>>2&3)
	if version == 1 || bitrate == 0 || bitrate == 15 || rate == 3 {
		return 0, 0, false
	}
	hz := [3]int{44100, 48000, 32000}[rate]
	kbps := [15]int{0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320}[bitrate]
	samples := 1152
	if version != 3 {
		kbps = [15]int{0, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160}[bitrate]
		samples = 576
		hz /= 2
		if version == 0 {
			hz /= 2
		}
	}
	size = samples/8*kbps*1000/hz + int(b[2]>>1&1)
	return size, time.Duration(samples) * time.Second / time.Duration(hz), true
}

// cutMP3 finds the MP3's frames, so that what the player gets is known to be one and how long it is, and
// leaves out what comes after limit. A last frame cut short is dropped, and so is anything between frames.
func cutMP3(data []byte, limit time.Duration) (out []byte, length time.Duration, truncated bool, err error) {
	if len(data) >= 10 && string(data[:3]) == "ID3" {
		tag := 10 + int(data[6]&0x7f)<<21 + int(data[7]&0x7f)<<14 + int(data[8]&0x7f)<<7 + int(data[9]&0x7f)
		if data[5]&0x10 != 0 {
			tag += 10
		}
		if tag >= len(data) {
			return nil, 0, false, errNotMP3
		}
		data = data[tag:]
	}
	frames := 0
	for i := 0; i+4 <= len(data); {
		size, plays, ok := mp3Frame(data[i:])
		if !ok || i+size > len(data) {
			i++
			continue
		}
		// Two bytes that look like a header are common in anything; a frame is followed by another, or
		// by the end.
		if next := i + size; next+4 <= len(data) {
			if _, _, ok := mp3Frame(data[next:]); !ok && string(data[next:next+3]) != "TAG" {
				i++
				continue
			}
		}
		if length+plays > limit {
			truncated = true
			break
		}
		out = append(out, data[i:i+size]...)
		length += plays
		frames++
		i += size
	}
	if frames < 2 {
		return nil, 0, false, errNotMP3
	}
	return out, length, truncated, nil
}
