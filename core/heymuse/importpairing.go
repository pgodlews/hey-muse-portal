package heymuse

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"

	"github.com/pgodlews/hey-muse-portal/core/muse"
)

// ImportPairing keeps a pairing made elsewhere (hey-muse's musepair) in dir, where NewApp looks for
// it, replacing the one there. encoded is the muse.json that musepair wrote, in base64, with or
// without line breaks. No App may be running on dir. The errors are for the screen and never quote
// what was given, which holds tokens.
func ImportPairing(dir, encoded string) error {
	st, err := decodePairing(encoded)
	if err != nil {
		return err
	}
	if err := (muse.FileStore{Path: filepath.Join(dir, "muse.json")}).Save(st); err != nil {
		return errors.New("The pairing could not be saved.")
	}
	return nil
}

func decodePairing(encoded string) (muse.State, error) {
	encoded = strings.Join(strings.Fields(encoded), "")
	if encoded == "" {
		return muse.State{}, errors.New("No pairing was sent: is muse.json empty or missing?")
	}
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return muse.State{}, errors.New("The pairing did not arrive whole: it must be all of muse.json, in base64.")
	}
	var st muse.State
	if json.Unmarshal(raw, &st) != nil {
		return muse.State{}, errors.New("What was sent is not a muse.json.")
	}
	// What the client needs to connect; without it the app would come up unpaired, or not at all.
	if !st.Identity.Valid() || st.Credentials == nil || st.Credentials.RefreshToken == "" {
		return muse.State{}, errors.New("That muse.json holds no pairing.")
	}
	return st, nil
}
