package heymuse

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// overlapHost counts the turns that are being told their outcome at the same moment.
type overlapHost struct {
	*fakeHost
	open, most atomic.Int32
}

func (h *overlapHost) OnStatus(string) {}

func (h *overlapHost) OnTurnFailed(int, string) {
	n := h.open.Add(1)
	for m := h.most.Load(); n > m && !h.most.CompareAndSwap(m, n); m = h.most.Load() {
	}
	time.Sleep(200 * time.Microsecond)
	h.open.Add(-1)
}

// The app asks from a thread of its own each time, so two asks can arrive together. Each ends the
// turn that is open before opening its own, and that has to hold then too: both used to find no
// turn open, and the first one's turn was then left where nothing could cancel it.
func TestAsksAtOnceLeaveOneTurnOpen(t *testing.T) {
	h := &overlapHost{fakeHost: newHost()}
	a, err := NewApp(t.TempDir(), "Portal", "test", h)
	if err != nil {
		t.Fatal(err)
	}
	a.Start()
	defer a.Stop()
	for range 200 {
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() { a.AskText("hello") })
		}
		wg.Wait()
	}
	a.CancelTurn()
	if most := h.most.Load(); most != 1 {
		t.Fatalf("%d turns were open at once", most)
	}
}
