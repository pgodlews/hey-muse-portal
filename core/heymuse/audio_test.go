package heymuse

import (
	"context"
	"encoding/binary"
	"errors"
	"testing"

	"github.com/pgodlews/hey-muse-portal/core/muse"
)

// A question that never stops (or a television behind a short one) runs to Listen's limit. What
// was heard by then has to be something Muse can be sent: the limit used to be 60 seconds, three
// times the largest voice note, so such a turn ended in "the voice note is too long" with nothing
// asked.
func TestAQuestionThatRunsOnStillFitsAVoiceNote(t *testing.T) {
	e, err := NewEars(t.TempDir(), 0.5)
	if err != nil {
		t.Fatal(err)
	}
	e.Begin()
	block := make([]byte, 640)
	level := func(amplitude int) {
		for i := 0; i < len(block); i += 2 {
			binary.LittleEndian.PutUint16(block[i:], uint16(int16((i*7919)%(2*amplitude+1)-amplitude)))
		}
	}
	// Half a second of the room, then talk that does not pause.
	got, fed := Listening, 0
	for ; got == Listening && fed < 70*Rate; fed += len(block) / 2 {
		if level(4000); fed < Rate/2 {
			level(100)
		}
		got = e.Listen(block)
	}
	if got != Finished {
		t.Fatalf("Listen = %d after %d s", got, fed/Rate)
	}
	if fed < 15*Rate {
		t.Fatalf("stopped listening after %d s", fed/Rate)
	}
	// The app hands Utterance to AskVoice, which sends at most all of it.
	wav := wavFile(samplesOf(e.Utterance()))
	if len(wav) > muse.MaxVoiceNote {
		t.Fatalf("listened for %d s and kept a %d-byte voice note; the most Muse is sent is %d", fed/Rate, len(wav), muse.MaxVoiceNote)
	}
	c, err := muse.New(muse.Config{Store: muse.FileStore{Path: t.TempDir() + "/muse.json"}})
	if err != nil {
		t.Fatal(err)
	}
	// Nothing is connected, so Ask gets no further than its check of what is being asked.
	if _, err := c.Ask(context.Background(), muse.VoiceNote(wav), nil); !errors.Is(err, muse.ErrOffline) {
		t.Fatalf("Ask: %v", err)
	}
}
