package heymuse

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/pgodlews/hey-muse-portal/core/muse"
)

// avatarManifest is what SyncAvatar keeps beside the files: the owner's own Muse, never published.
type avatarManifest struct {
	Name     string            `json:"name"`
	Revision string            `json:"revision"`
	Source   string            `json:"source"` // a hash of the files' URLs
	Still    string            `json:"still,omitempty"`
	Clips    map[string]string `json:"clips,omitempty"`
	// ETags name the copies kept, by file name, so one that did not change is not fetched again.
	ETags  map[string]string `json:"etags,omitempty"`
	Synced int64             `json:"synced"`
}

const (
	maxAvatarStill = 2 << 20
	maxAvatarClip  = 24 << 20
)

// SyncAvatar fetches the paired Muse's name and avatar into dir: its still image and the phone
// app's animation clips, kept until Muse says they changed. It returns the manifest as JSON (name,
// still and clips as file names in dir), or "" when Muse could not be asked. It blocks; call it
// off the main thread.
func (a *App) SyncAvatar(dir string) string {
	a.mu.Lock()
	r := a.client
	a.mu.Unlock()
	if r == nil || r.c == nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	id, err := r.c.MuseIdentity(ctx)
	if err != nil {
		slog.Warn("muse: no identity", "err", err)
		return ""
	}
	slog.Info("muse: identity shape", "schema", muse.Schema(id.Raw))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return ""
	}
	h := sha256.New()
	h.Write([]byte(id.Still))
	for _, k := range muse.AvatarClips {
		h.Write([]byte{0})
		h.Write([]byte(id.Clips[k]))
	}
	source := hex.EncodeToString(h.Sum(nil))[:16]

	manifestPath := filepath.Join(dir, "manifest.json")
	var old avatarManifest
	if b, err := os.ReadFile(manifestPath); err == nil {
		_ = json.Unmarshal(b, &old)
	}
	m := avatarManifest{Name: id.Name, Revision: id.Revision, Source: source, Clips: map[string]string{}, ETags: map[string]string{}, Synced: time.Now().Unix()}
	unchanged := old.Source == source && old.Revision == id.Revision && id.Revision != ""
	kept := map[string]bool{old.Still: true}
	for _, name := range old.Clips {
		kept[name] = true
	}
	have := func(name string) bool {
		st, err := os.Stat(filepath.Join(dir, name))
		return kept[name] && err == nil && st.Size() > 0
	}
	fetch := func(url, name string, limit int) string {
		known := ""
		if old.Source == source && have(name) {
			known = old.ETags[name]
			if unchanged {
				if known != "" {
					m.ETags[name] = known
				}
				return name
			}
		}
		start := time.Now()
		b, etag, same, err := r.c.ReadAvatar(ctx, url, limit, known)
		if same {
			m.ETags[name] = etag
			return name
		}
		if err != nil || len(b) == 0 {
			slog.Warn("muse: an avatar file did not come", "file", name, "err", err)
			// The copy there is stays, and with no revision kept the next sync asks again.
			m.Revision = ""
			if have(name) {
				return name
			}
			return ""
		}
		tmp := filepath.Join(dir, name+".tmp")
		if os.WriteFile(tmp, b, 0o600) != nil || os.Rename(tmp, filepath.Join(dir, name)) != nil {
			return ""
		}
		if etag != "" {
			m.ETags[name] = etag
		}
		slog.Info("muse: avatar file", "file", name, "bytes", len(b), "ms", time.Since(start).Milliseconds())
		return name
	}
	// The URLs do not say what kind of file they give. Android looks at the file itself.
	if id.Still != "" {
		m.Still = fetch(id.Still, "still.webp", maxAvatarStill)
	}
	for _, k := range muse.AvatarClips {
		if url := id.Clips[k]; url != "" {
			if name := fetch(url, k+".mp4", maxAvatarClip); name != "" {
				m.Clips[k] = name
			}
		}
	}
	// Only what is named in the identity is shown in the log: the rest is the owner's.
	slog.Info("muse: avatar synced", "has_name", id.Name != "", "still", m.Still != "", "clips", len(m.Clips),
		"named_clips", len(id.Clips), "unchanged", unchanged)
	b, _ := json.Marshal(m)
	_ = os.WriteFile(manifestPath, b, 0o600)
	a.setAgentName(id.Name)
	return string(b)
}
