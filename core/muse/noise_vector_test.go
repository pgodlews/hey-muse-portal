package muse

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"

	"github.com/flynn/noise"
)

// TestNoiseMatchesAPublishedVector runs the handshake the session makes, Noise_XX_25519_AESGCM_SHA256,
// against a test vector another implementation published: the one for this protocol in cacophony's
// vectors (github.com/haskell-cryptography/cacophony, vectors/cacophony.txt, public domain). The
// fake VM in these tests is built on the same library as the session, so without this the two could
// agree with each other and with nobody else. It is the check to rerun when the library is updated.
func TestNoiseMatchesAPublishedVector(t *testing.T) {
	raw, err := os.ReadFile("testdata/noise_xx_25519_aesgcm_sha256.json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Protocol      string `json:"protocol_name"`
		InitPrologue  string `json:"init_prologue"`
		InitStatic    string `json:"init_static"`
		InitEphemeral string `json:"init_ephemeral"`
		RespPrologue  string `json:"resp_prologue"`
		RespStatic    string `json:"resp_static"`
		RespEphemeral string `json:"resp_ephemeral"`
		HandshakeHash string `json:"handshake_hash"`
		Messages      []struct {
			Payload    string `json:"payload"`
			Ciphertext string `json:"ciphertext"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	unhex := func(s string) []byte {
		b, err := hex.DecodeString(s)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}

	// The suite and the pattern are the ones session.handshake names.
	suite := noise.NewCipherSuite(noise.DH25519, noise.CipherAESGCM, noise.HashSHA256)
	if name := "Noise_" + noise.HandshakeXX.Name + "_" + string(suite.Name()); name != v.Protocol {
		t.Fatalf("the session speaks %s, the vector is for %s", name, v.Protocol)
	}
	side := func(initiator bool, static, ephemeral, prologue string) (*noise.HandshakeState, noise.DHKey) {
		// The library makes a key pair from the next 32 bytes of its random source, so a source
		// that is the private key yields that key.
		key, err := suite.GenerateKeypair(bytes.NewReader(unhex(static)))
		if err != nil {
			t.Fatal(err)
		}
		hs, err := noise.NewHandshakeState(noise.Config{
			CipherSuite:   suite,
			Random:        bytes.NewReader(unhex(ephemeral)),
			Pattern:       noise.HandshakeXX,
			Initiator:     initiator,
			Prologue:      unhex(prologue),
			StaticKeypair: key,
		})
		if err != nil {
			t.Fatal(err)
		}
		return hs, key
	}
	init, _ := side(true, v.InitStatic, v.InitEphemeral, v.InitPrologue)
	resp, respKey := side(false, v.RespStatic, v.RespEphemeral, v.RespPrologue)

	// The transport ciphers, once the handshake is over.
	var initSend, initRecv, respSend, respRecv *noise.CipherState
	for i, m := range v.Messages {
		payload, want := unhex(m.Payload), unhex(m.Ciphertext)
		fromInit := i%2 == 0
		var got, read []byte
		var err error
		switch {
		case i < 3 && fromInit:
			var c1, c2 *noise.CipherState
			got, c1, c2, err = init.WriteMessage(nil, payload)
			if err == nil {
				var r1, r2 *noise.CipherState
				read, r1, r2, err = resp.ReadMessage(nil, got)
				if i == 2 {
					// As session.handshake takes them: the first is the initiator's to send with.
					initSend, initRecv, respRecv, respSend = c1, c2, r1, r2
				}
			}
		case i < 3:
			got, _, _, err = resp.WriteMessage(nil, payload)
			if err == nil {
				read, _, _, err = init.ReadMessage(nil, got)
			}
		case fromInit:
			got, err = initSend.Encrypt(nil, nil, payload)
			if err == nil {
				read, err = respRecv.Decrypt(nil, nil, got)
			}
		default:
			got, err = respSend.Encrypt(nil, nil, payload)
			if err == nil {
				read, err = initRecv.Decrypt(nil, nil, got)
			}
		}
		if err != nil {
			t.Fatalf("message %d: %v", i, err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("message %d is\n%x, the vector has\n%x", i, got, want)
		}
		if !bytes.Equal(read, payload) {
			t.Errorf("message %d read back as %x", i, read)
		}
	}
	if len(v.Messages) < 5 {
		t.Fatalf("the vector has %d messages: none after the handshake in each direction", len(v.Messages))
	}
	if got := init.ChannelBinding(); !bytes.Equal(got, unhex(v.HandshakeHash)) {
		t.Errorf("handshake hash %x, the vector has %s", got, v.HandshakeHash)
	}
	if !bytes.Equal(init.PeerStatic(), respKey.Public) {
		t.Errorf("the initiator has %x for the responder's static key, which is %x", init.PeerStatic(), respKey.Public)
	}
}
