package mbcollection

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.senan.xyz/wrtag/addon"
	"go.senan.xyz/wrtag/musicbrainz"
	"go.senan.xyz/wrtag/tags"
	"go.senan.xyz/wrtag/tags/normtag"
	"golang.org/x/time/rate"
)

const (
	collectionID = "11111111-1111-1111-1111-111111111111"
	releaseID1   = "22222222-2222-2222-2222-222222222222"
	releaseID2   = "33333333-3333-3333-3333-333333333333"
)

func TestProcessReleaseAddsImmediately(t *testing.T) {
	t.Parallel()

	type request struct {
		method string
		path   string
	}
	var requests []request
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" {
			w.Header().Set("WWW-Authenticate", `Digest realm="musicbrainz.org", nonce="test-nonce", qop="auth"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		mu.Lock()
		requests = append(requests, request{method: r.Method, path: r.URL.Path})
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	addn, err := NewMusicBrainzCollectionAddon("")
	require.NoError(t, err)
	addn.Configure(addon.Services{
		MusicBrainz: &musicbrainz.UserClient{
			BaseURL:    srv.URL + "/ws/2/",
			HTTPClient: srv.Client(),
			Limiter:    rate.NewLimiter(rate.Inf, 0),
			Username:   "alice",
			Password:   "secret",
		},
		MusicBrainzCollection: collectionID,
	})

	path1 := newTaggedFile(t, releaseID1)
	path2 := newTaggedFile(t, releaseID2)
	require.NoError(t, addn.ProcessRelease(t.Context(), "", []string{path1}))
	require.NoError(t, addn.ProcessRelease(t.Context(), "", []string{path2}))
	require.NoError(t, addn.ProcessRelease(t.Context(), "", []string{newTaggedFile(t, "")}))

	mu.Lock()
	defer mu.Unlock()
	require.Len(t, requests, 2)
	assert.Equal(t, request{http.MethodPut, "/ws/2/collection/" + collectionID + "/releases/" + releaseID1}, requests[0])
	assert.Equal(t, request{http.MethodPut, "/ws/2/collection/" + collectionID + "/releases/" + releaseID2}, requests[1])
}

func TestProcessReleaseDiscoversDefaultCollection(t *testing.T) {
	t.Parallel()

	var requests []string
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" {
			w.Header().Set("WWW-Authenticate", `Digest realm="musicbrainz.org", nonce="test-nonce", qop="auth"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		mu.Lock()
		requests = append(requests, r.Method+" "+r.URL.Path)
		mu.Unlock()
		if r.Method == http.MethodGet {
			assert.Equal(t, "/ws/2/collection", r.URL.Path)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"collections": []map[string]any{
					{"id": "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa", "entity-type": "artist"},
					{"id": collectionID, "entity-type": "release"},
				},
			})
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	addn, err := NewMusicBrainzCollectionAddon("")
	require.NoError(t, err)
	addn.Configure(addon.Services{
		MusicBrainz: &musicbrainz.UserClient{
			BaseURL:    srv.URL + "/ws/2/",
			HTTPClient: srv.Client(),
			Limiter:    rate.NewLimiter(rate.Inf, 0),
			Username:   "alice",
			Password:   "secret",
		},
	})
	require.NoError(t, addn.ProcessRelease(t.Context(), "", []string{newTaggedFile(t, releaseID1)}))
	require.NoError(t, addn.ProcessRelease(t.Context(), "", []string{newTaggedFile(t, releaseID2)}))

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, []string{
		http.MethodGet + " /ws/2/collection",
		http.MethodPut + " /ws/2/collection/" + collectionID + "/releases/" + releaseID1,
		http.MethodPut + " /ws/2/collection/" + collectionID + "/releases/" + releaseID2,
	}, requests)
}

func TestProcessReleaseErrorsAndNotConfigured(t *testing.T) {
	t.Parallel()

	addn, err := NewMusicBrainzCollectionAddon("")
	require.NoError(t, err)
	require.NoError(t, addn.ProcessRelease(t.Context(), "", nil))
	require.NoError(t, addn.ProcessRelease(t.Context(), "", []string{newTaggedFile(t, "")}))
	require.NoError(t, addn.ProcessRelease(t.Context(), "", []string{newTaggedFile(t, "not-a-uuid")}))
	require.NoError(t, addn.ProcessRelease(t.Context(), "", []string{newTaggedFile(t, releaseID1)}))
	require.NoError(t, addn.ProcessRelease(t.Context(), "", []string{filepath.Join(t.TempDir(), "missing.flac")}))

	// network failures after import are warnings, not import failures
	addn.Configure(addon.Services{
		MusicBrainz: &musicbrainz.UserClient{
			BaseURL:  "http://127.0.0.1:1/ws/2/",
			Username: "alice",
			Password: "secret",
		},
		MusicBrainzCollection: collectionID,
	})
	require.NoError(t, addn.ProcessRelease(t.Context(), "", []string{newTaggedFile(t, releaseID1)}))

	_, err = NewMusicBrainzCollectionAddon("unexpected")
	require.Error(t, err)
}

func TestProcessReleaseNetworkNotSerialized(t *testing.T) {
	t.Parallel()

	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" {
			w.Header().Set("WWW-Authenticate", `Digest realm="musicbrainz.org", nonce="test-nonce", qop="auth"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		entered <- struct{}{}
		<-release
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	addn, err := NewMusicBrainzCollectionAddon("")
	require.NoError(t, err)
	addn.Configure(addon.Services{
		MusicBrainz: &musicbrainz.UserClient{
			BaseURL:    srv.URL + "/ws/2/",
			HTTPClient: srv.Client(),
			Limiter:    rate.NewLimiter(rate.Inf, 0),
			Username:   "alice",
			Password:   "secret",
		},
		MusicBrainzCollection: collectionID,
	})

	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, id := range []string{releaseID1, releaseID2} {
		path := newTaggedFile(t, id)
		wg.Go(func() {
			errs <- addn.ProcessRelease(t.Context(), "", []string{path})
		})
	}

	timeout := time.After(5 * time.Second)
	for range 2 {
		select {
		case <-entered:
		case <-timeout:
			close(release)
			t.Fatal("network requests were serialized by the addon mutex")
		}
	}
	close(release)
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
}

func newTaggedFile(t *testing.T, releaseID string) string {
	t.Helper()

	data, err := os.ReadFile("../../cmd/wrtag/testdata/empty.flac")
	require.NoError(t, err)

	path := filepath.Join(t.TempDir(), "track.flac")
	require.NoError(t, os.WriteFile(path, data, 0o644))
	if releaseID == "" {
		return path
	}

	tg := map[string][]string{}
	normtag.Set(tg, normtag.MusicBrainzReleaseID, releaseID)
	require.NoError(t, tags.WriteTags(path, tg, tags.Clear))
	return path
}
