package heymuse

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pgodlews/hey-muse-portal/core/muse"
)

const madeUpPairing = `{
  "identity": {"mac": "02:00:00:a1:b2:c3"},
  "credentials": {
    "access_token": "made-up-access", "refresh_token": "made-up-refresh", "token_type": "device",
    "username": "Zoë", "api_url": "", "api_url_v2": "https://api.example", "noise_host": "noise.example",
    "access_token_saved_at": 7
  }
}
`

func TestImportPairing(t *testing.T) {
	whole := base64.StdEncoding.EncodeToString([]byte(madeUpPairing))
	for name, encoded := range map[string]string{
		"one line": whole,
		"wrapped":  whole[:76] + "\n" + whole[76:152] + "\r\n" + whole[152:] + "\n",
	} {
		dir := t.TempDir()
		if err := ImportPairing(dir, encoded); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		path := filepath.Join(dir, "muse.json")
		st, err := muse.FileStore{Path: path}.Load()
		if err != nil || st.Credentials == nil {
			t.Fatalf("%s: %+v, %v", name, st, err)
		}
		if st.Identity.MAC != "02:00:00:a1:b2:c3" || st.Credentials.RefreshToken != "made-up-refresh" ||
			st.Credentials.Username != "Zoë" || st.Credentials.APIURLV2 != "https://api.example" {
			t.Errorf("%s: kept %+v %+v", name, st.Identity, *st.Credentials)
		}
		if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("%s: mode %v, %v", name, fi.Mode(), err)
		}
		// The app's core reads it as it starts.
		a, err := NewApp(dir, "Portal", "test", newHost())
		if err != nil {
			t.Fatal(err)
		}
		if st, err := a.store.Load(); err != nil || st.Credentials == nil {
			t.Errorf("%s: the app found %+v, %v", name, st, err)
		}
	}
}

func TestImportPairingRefusesAndKeepsTheOldOne(t *testing.T) {
	encode := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	whole := encode(madeUpPairing)
	for name, encoded := range map[string]string{
		"nothing":          " \n",
		"not base64":       madeUpPairing,
		"cut mid-group":    whole[:len(whole)-9],
		"cut short":        whole[:len(whole)/8*4],
		"not JSON":         encode("made-up-refresh"),
		"unpaired":         encode(`{"identity":{"mac":"02:00:00:a1:b2:c3"}}`),
		"no refresh token": encode(strings.Replace(madeUpPairing, "made-up-refresh", "", 1)),
		"no identity":      encode(strings.Replace(madeUpPairing, "02:00:00:a1:b2:c3", "", 1)),
		"more after it":    encode(madeUpPairing + madeUpPairing),
	} {
		dir := t.TempDir()
		path := filepath.Join(dir, "muse.json")
		if err := os.WriteFile(path, []byte("the old one"), 0o600); err != nil {
			t.Fatal(err)
		}
		err := ImportPairing(dir, encoded)
		if err == nil {
			t.Errorf("%s: taken", name)
			continue
		}
		if strings.Contains(err.Error(), "made-up") {
			t.Errorf("%s: the error quotes a token: %v", name, err)
		}
		if b, _ := os.ReadFile(path); string(b) != "the old one" {
			t.Errorf("%s: the old pairing was touched", name)
		}
	}
}
