package heymuse

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/pgodlews/hey-muse-portal/core/endpoint"
	"github.com/pgodlews/hey-muse-portal/core/muse"
	"github.com/pgodlews/hey-muse-portal/core/speech"
)

// activeTurn is the question that is open.
type activeTurn struct {
	id     int
	cancel context.CancelFunc
	done   chan struct{}
}

// AskVoice asks Muse what was said in pcm, 16 kHz 16-bit little-endian mono, and returns the turn's
// number. The answer arrives through the Host: OnHeard, then exactly one of OnAnswer, OnTurnFailed or
// OnTurnEnded, unless the turn is canceled first, which ends it with nothing more said.
//
// A turn still open is canceled first: its answer has been said, or nobody is waiting for it.
func (a *App) AskVoice(pcm []byte) int {
	samples := samplesOf(pcm)
	wav := wavFile(normalize(endpoint.Trim(samples)))
	in := muse.VoiceNote(wav)
	if a.MuseVoice() {
		in = in.Spoken()
	}
	return a.ask(in)
}

// AskText asks Muse a typed question, the same way as AskVoice.
func (a *App) AskText(text string) int {
	if a.MuseVoice() {
		return a.ask(muse.SpokenText(text))
	}
	return a.ask(muse.Text(text))
}

// SetMuseVoice has answers outside a call spoken in Muse's own voice (OnAnswerAudio) when Muse can
// give it, rather than only in words (OnAnswer) for the Portal's voice to say.
func (a *App) SetMuseVoice(on bool) {
	a.mu.Lock()
	a.museVoice = on
	a.mu.Unlock()
}

// MuseVoice says whether SetMuseVoice is on.
func (a *App) MuseVoice() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.museVoice
}

// CancelTurn ends the open turn, if there is one, with nothing more said.
func (a *App) CancelTurn() {
	a.mu.Lock()
	t := a.turn
	a.mu.Unlock()
	if t != nil {
		t.cancel()
		<-t.done
	}
}

func (a *App) ask(in muse.AskInput) int {
	// The open turn is ended and this one takes its place under one hold of the lock. Two asks at
	// once would otherwise both find no turn open, and the first one's turn would be left where
	// nothing could cancel it. A turn takes itself out of a.turn before its done closes.
	a.mu.Lock()
	for a.turn != nil {
		open := a.turn
		a.mu.Unlock()
		open.cancel()
		<-open.done
		a.mu.Lock()
	}
	a.turnID++
	id := a.turnID
	var c *muse.Client
	if a.client != nil && !a.client.stopping {
		c = a.client.c
	}
	paired := a.st.Credentials != nil
	pairingOpen := a.pair != nil
	ctx, cancel := context.WithCancel(context.Background())
	if a.ctx != nil {
		ctx, cancel = context.WithCancel(a.ctx)
	}
	t := &activeTurn{id: id, cancel: cancel, done: make(chan struct{})}
	a.turn = t
	a.mu.Unlock()

	go func() {
		defer close(t.done)
		defer cancel()
		defer func() {
			a.mu.Lock()
			if a.turn == t {
				a.turn, a.turnEnded = nil, time.Now()
			}
			a.mu.Unlock()
		}()
		switch {
		case pairingOpen:
			a.host.OnTurnFailed(id, "I'm pairing with the Muse app right now.")
			return
		case !paired:
			a.host.OnTurnFailed(id, "This Portal is not paired with Muse yet.")
			return
		case c == nil:
			a.host.OnTurnFailed(id, "I can't reach Muse right now.")
			return
		}
		a.answer(ctx, id, c, in)
	}()
	return id
}

// answer asks and reports. The first Settled is taken as the whole answer and handed over at once:
// Muse going on after a pause is rare, and an answer that waited for it would start late every time.
func (a *App) answer(ctx context.Context, id int, c *muse.Client, in muse.AskInput) {
	start := time.Now()
	var answered bool
	reply, err := c.Ask(ctx, in, func(e muse.ReplyEvent) {
		if ctx.Err() != nil || answered {
			return
		}
		switch e := e.(type) {
		case muse.Heard:
			a.host.OnHeard(id, strings.TrimSpace(e.Text))
		case muse.Settled:
			answered = true
			slog.Info("muse turn answered", "ms", time.Since(start).Milliseconds())
			a.deliver(ctx, id, c, speech.Spoken(e.Text), e.MessageIDs, in.IsSpoken())
		}
	})
	switch {
	case answered || ctx.Err() != nil:
	case err != nil:
		slog.Warn("muse turn failed", "err", err)
		a.host.OnTurnFailed(id, excuse(err))
	default:
		if text := speech.Spoken(reply.Text); text != "" {
			a.host.OnAnswer(id, text)
		} else {
			a.host.OnTurnEnded(id)
		}
	}
}

// deliver hands the answer over: in Muse's own voice when it was asked for and Muse gives it, and
// otherwise in words for the Portal's voice.
func (a *App) deliver(ctx context.Context, id int, c *muse.Client, text string, ids []string, spoken bool) {
	if spoken && len(ids) > 0 {
		fetch, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		start := time.Now()
		_, status, mp3, err := c.SpeakReply(fetch, ids[len(ids)-1])
		switch {
		case ctx.Err() != nil:
			return
		case err == nil && status/100 == 2 && len(mp3) > 0:
			slog.Info("muse voice fetched", "ms", time.Since(start).Milliseconds(), "bytes", len(mp3))
			a.host.OnAnswerAudio(id, text, mp3)
			return
		default:
			slog.Warn("muse voice unavailable, using the Portal's voice", "status", status, "err", err)
		}
	}
	a.host.OnAnswer(id, text)
}

// excuse is a failure in words to say: a tone alone does not tell somebody whether to say it again,
// wait, or go and pair the Portal.
func excuse(err error) string {
	switch {
	case errors.Is(err, muse.ErrOffline):
		return "I lost the connection to Muse. Try again in a moment."
	case errors.Is(err, muse.ErrBusy):
		return "Muse is still answering the last question."
	}
	return "Muse didn't answer that. Try again."
}
