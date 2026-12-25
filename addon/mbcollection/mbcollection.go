package mbcollection

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"

	"go.senan.xyz/wrtag/addon"
	"go.senan.xyz/wrtag/musicbrainz"
	"go.senan.xyz/wrtag/tags"
	"go.senan.xyz/wrtag/tags/normtag"
)

func init() {
	addon.Register("mbcollection", NewMusicBrainzCollectionAddon)
}

// Addon adds imported releases to the configured MusicBrainz collection.
type Addon struct {
	mu           sync.Mutex
	services     addon.Services
	collectionID string
}

func NewMusicBrainzCollectionAddon(conf string) (*Addon, error) {
	if strings.TrimSpace(conf) != "" {
		return nil, fmt.Errorf("unknown option %q", conf)
	}
	return &Addon{}, nil
}

func (a *Addon) Check() error {
	return nil
}

func (a *Addon) Configure(services addon.Services) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.services = services
	a.collectionID = ""
}

// ProcessRelease adds the imported release to the configured collection. It is
// best-effort: the import has already written files by the time addons run, so
// unexpected failures are logged as warnings and reported as success.
func (a *Addon) ProcessRelease(ctx context.Context, cover string, paths []string) error {
	if len(paths) == 0 {
		return nil
	}
	t, err := tags.ReadTags(paths[0])
	if err != nil {
		slog.WarnContext(ctx, "mbcollection read tags", "err", err, "path", paths[0])
		return nil
	}
	id := strings.ToLower(strings.TrimSpace(normtag.Get(t, normtag.MusicBrainzReleaseID)))
	if id == "" {
		return nil
	}
	if !musicbrainz.IsUUID(id) {
		slog.WarnContext(ctx, "mbcollection invalid release id", "release", id, "path", paths[0])
		return nil
	}

	a.mu.Lock()
	services := a.services
	collectionID := a.collectionID
	a.mu.Unlock()

	if services.MusicBrainz == nil {
		slog.WarnContext(ctx, "mbcollection addon not configured")
		return nil
	}
	if collectionID == "" {
		resolved, err := services.MusicBrainz.ResolveReleaseCollection(ctx, services.MusicBrainzCollection)
		if err != nil {
			slog.WarnContext(ctx, "resolve musicbrainz collection", "err", err)
			return nil
		}
		collectionID = resolved
		a.mu.Lock()
		if a.collectionID == "" {
			a.collectionID = collectionID
		}
		a.mu.Unlock()
	}
	if err := services.MusicBrainz.AddCollectionReleases(ctx, collectionID, []string{id}); err != nil {
		slog.WarnContext(ctx, "add release to musicbrainz collection", "err", err, "release", id)
		return nil
	}
	return nil
}

func (a *Addon) String() string {
	return "mbcollection"
}
