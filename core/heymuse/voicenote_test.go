package heymuse

import (
	"context"
	"errors"
	"testing"

	"github.com/pgodlews/hey-muse-portal/core/muse"
)

// The longest question Listen lets through is one Muse can be asked. It used to be refused as too
// long from about 19 seconds on, after all of it had been said.
func TestTheLongestQuestionFitsAVoiceNote(t *testing.T) {
	c, err := muse.New(muse.Config{Store: muse.FileStore{Path: t.TempDir() + "/muse.json"}})
	if err != nil {
		t.Fatal(err)
	}
	// Nothing is connected, so Ask gets no further than its check of what is being asked.
	if _, err := c.Ask(context.Background(), muse.VoiceNote(wavFile(make([]int16, maxUtterance))), nil); !errors.Is(err, muse.ErrOffline) {
		t.Fatalf("Ask: %v", err)
	}
}
