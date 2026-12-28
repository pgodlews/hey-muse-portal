package muse

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"
)

// Somebody cuts Muse off half way through an answer and asks something else at once. The first
// answer goes on arriving, and its end comes while the second question is being answered. None of
// it belongs to the second answer: not its words, and not its message, which SpeakReply would
// otherwise be asked to say in place of the answer's own.
func TestTheEndOfAnInterruptedAnswerIsNotTakenIntoTheNext(t *testing.T) {
	h, vm := online(t, func(h *harness, _ *State, _ *Config) { h.fake.hold = make(chan struct{}) })
	// Long enough for the first answer's end to arrive well inside the second turn.
	h.client.t.final = 600 * time.Millisecond

	ctx, cancel := context.WithCancel(context.Background())
	_, err := h.client.Ask(ctx, Text("first"), func(e ReplyEvent) {
		if _, ok := e.(ReplyText); ok {
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("the first Ask returned %v", err)
	}
	h.fake.mu.Lock()
	hold := h.fake.hold
	h.fake.hold = nil
	h.fake.mu.Unlock()

	on, events := collect()
	var once sync.Once
	reply, err := h.client.Ask(context.Background(), Text("second"), func(e ReplyEvent) {
		on(e)
		// The second answer has begun, and now the first one ends.
		once.Do(func() {
			close(hold)
			receive(t, vm.released, "the rest of the first answer")
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	want := Reply{Text: "you said: second", MessageIDs: []string{"assistant-msg-u2"}}
	if !reflect.DeepEqual(reply, want) {
		t.Errorf("reply = %+v", reply)
	}
	for _, e := range events() {
		if s, ok := e.(Settled); ok && !reflect.DeepEqual(s.MessageIDs, want.MessageIDs) {
			t.Errorf("settled with the messages %q", s.MessageIDs)
		}
	}
}

// The same at the level of the events, with the stored message that carries an answer's whole
// text, which the reference clients read and which would bring the first answer's words with it.
func TestATurnLeavesEarlierAnswersAlone(t *testing.T) {
	tn := newTurn()
	tn.earlier = []string{"a1"}
	tn.add(event("message.user", map[string]any{"message_id": "u2", "display_text": "second"}))
	tn.acknowledged("u2")
	tn.add(event("delta.text_append", map[string]any{"message_id": "a1", "text": " and the end of it"}))
	tn.add(event("delta.message_done", map[string]any{"message_id": "a1", "reply_to_message_id": "", "status": "completed"}))
	tn.add(event("message.assistant", map[string]any{"message_id": "a1", "display_text": "the first answer and the end of it"}))
	if len(tn.messages) != 0 || tn.text() != "" || tn.whole() {
		t.Fatalf("took %d messages of an earlier answer: %q", len(tn.messages), tn.text())
	}
	// Its own answer is taken as before.
	tn.add(event("delta.message_start", map[string]any{"message_id": "a2", "reply_to_message_id": ""}))
	tn.add(event("delta.text_append", map[string]any{"message_id": "a2", "text": "the second answer"}))
	tn.add(event("delta.message_done", map[string]any{"message_id": "a2", "reply_to_message_id": "", "status": "completed"}))
	if tn.text() != "the second answer" || !tn.whole() {
		t.Fatalf("text = %q, whole = %v", tn.text(), tn.whole())
	}
}
