package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.senan.xyz/wrtag"
	"go.senan.xyz/wrtag/library"
	"go.senan.xyz/wrtag/musicbrainz"
	"go.senan.xyz/wrtag/tags"
	"go.senan.xyz/wrtag/tags/normtag"
	"golang.org/x/time/rate"
)

const (
	mbUpdateCollectionID = "11111111-1111-1111-1111-111111111111"
	localReleaseID1      = "22222222-2222-2222-2222-222222222222"
	localReleaseID2      = "33333333-3333-3333-3333-333333333333"
	staleReleaseID       = "44444444-4444-4444-4444-444444444444"
)

func TestRunMBUpdate(t *testing.T) {
	t.Parallel()

	var mu sync.Mutex
	collection := map[string]struct{}{
		localReleaseID1: {},
		staleReleaseID:  {},
	}
	var edits []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" {
			w.Header().Set("WWW-Authenticate", `Digest realm="musicbrainz.org", nonce="test-nonce", qop="auth"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}

		const releasesPrefix = "/ws/2/collection/" + mbUpdateCollectionID + "/releases"
		switch {
		case r.Method == http.MethodGet && r.URL.Path == releasesPrefix:
			mu.Lock()
			ids := make([]string, 0, len(collection))
			for id := range collection {
				ids = append(ids, id)
			}
			mu.Unlock()
			sort.Strings(ids)
			releases := make([]map[string]any, 0, len(ids))
			for _, id := range ids {
				releases = append(releases, map[string]any{"id": id})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"releases": releases,
				"count":    len(releases),
			})
		case (r.Method == http.MethodPut || r.Method == http.MethodDelete) && strings.HasPrefix(r.URL.Path, releasesPrefix+"/"):
			ids := strings.Split(strings.TrimPrefix(r.URL.Path, releasesPrefix+"/"), ";")
			mu.Lock()
			edits = append(edits, r.Method+" "+strings.Join(ids, ";"))
			for _, id := range ids {
				if r.Method == http.MethodPut {
					collection[id] = struct{}{}
				} else {
					delete(collection, id)
				}
			}
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cfg := &wrtag.Config{
		MusicBrainzUserClient: musicbrainz.UserClient{
			BaseURL:    srv.URL + "/ws/2/",
			HTTPClient: srv.Client(),
			Limiter:    rate.NewLimiter(rate.Inf, 0),
			Username:   "alice",
			Password:   "secret",
		},
		MusicBrainzCollection: mbUpdateCollectionID,
	}

	dirs := []string{
		newTestReleaseDir(t, localReleaseID1),
		newTestReleaseDir(t, localReleaseID2),
	}

	// dry run reports changes without editing
	require.NoError(t, runMBUpdate(t.Context(), cfg, dirs, true, true))
	mu.Lock()
	assert.Empty(t, edits)
	assert.Contains(t, collection, staleReleaseID)
	assert.NotContains(t, collection, localReleaseID2)
	mu.Unlock()

	// default only adds missing releases
	require.NoError(t, runMBUpdate(t.Context(), cfg, dirs, false, false))
	mu.Lock()
	assert.Equal(t, []string{http.MethodPut + " " + localReleaseID2}, edits)
	assert.Contains(t, collection, staleReleaseID)
	assert.Contains(t, collection, localReleaseID2)
	edits = nil
	mu.Unlock()

	// -remove removes collection releases no longer in the library
	require.NoError(t, runMBUpdate(t.Context(), cfg, dirs, true, false))
	mu.Lock()
	assert.Equal(t, []string{http.MethodDelete + " " + staleReleaseID}, edits)
	assert.NotContains(t, collection, staleReleaseID)
	mu.Unlock()

	// nothing left to do
	edits = nil
	require.NoError(t, runMBUpdate(t.Context(), cfg, dirs, true, false))
	mu.Lock()
	assert.Empty(t, edits)
	mu.Unlock()
}

func TestRunMBUpdateErrors(t *testing.T) {
	t.Parallel()

	dirs := []string{newTestReleaseDir(t, localReleaseID1)}

	cfg := &wrtag.Config{
		MusicBrainzUserClient: musicbrainz.UserClient{BaseURL: "http://127.0.0.1:1/ws/2/"},
		MusicBrainzCollection: "not-a-uuid",
	}
	require.Error(t, runMBUpdate(t.Context(), cfg, dirs, false, false))

	cfg.MusicBrainzCollection = mbUpdateCollectionID
	require.Error(t, runMBUpdate(t.Context(), cfg, dirs, false, false))
}

func TestFindReleaseDirsMultiDiscAndNested(t *testing.T) {
	t.Parallel()

	writeAudio := func(path, releaseID string, trackNumber int) {
		t.Helper()
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		data, err := os.ReadFile("testdata/empty.flac")
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(path, data, 0o644))
		if releaseID == "" {
			return
		}
		tg := map[string][]string{}
		normtag.Set(tg, normtag.MusicBrainzReleaseID, releaseID)
		normtag.Set(tg, normtag.Title, "Track")
		normtag.Set(tg, normtag.TrackNumber, strconv.Itoa(trackNumber))
		require.NoError(t, tags.WriteTags(path, tg, tags.Clear))
	}

	root := t.TempDir()
	album := filepath.Join(root, "album")
	writeAudio(filepath.Join(album, "disc1", "01.flac"), localReleaseID1, 1)
	writeAudio(filepath.Join(album, "disc2", "01.flac"), localReleaseID1, 2)

	// multi-disc parents are one release, and an explicit disc dir promotes to
	// the parent so the whole release is discovered
	dirs, err := library.Dirs("", []string{album})
	require.NoError(t, err)
	assert.Equal(t, []string{album}, dirs)
	dirs, err = library.Dirs("", []string{filepath.Join(album, "disc1")})
	require.NoError(t, err)
	assert.Equal(t, []string{album}, dirs)

	ids, err := collectLocalReleaseIDs(t.Context(), []string{album})
	require.NoError(t, err)
	assert.Equal(t, []string{localReleaseID1}, ids)

	// a release directory with direct audio plus an audio subdirectory is one
	// release; both files are read and the root track is not missed
	extra := filepath.Join(root, "extra")
	writeAudio(filepath.Join(extra, "01.flac"), localReleaseID1, 1)
	writeAudio(filepath.Join(extra, "bonus", "01.flac"), localReleaseID2, 2)
	dirs, err = library.Dirs("", []string{extra})
	require.NoError(t, err)
	assert.Equal(t, []string{extra}, dirs)
	ids, err = collectLocalReleaseIDs(t.Context(), []string{extra})
	require.NoError(t, err)
	assert.Equal(t, []string{localReleaseID1, localReleaseID2}, ids)

	// artist folders recurse to album release directories
	artist := filepath.Join(root, "artist")
	writeAudio(filepath.Join(artist, "album", "01.flac"), localReleaseID1, 1)
	dirs, err = library.Dirs("", []string{artist})
	require.NoError(t, err)
	assert.Equal(t, []string{filepath.Join(artist, "album")}, dirs)

	// untagged multi-disc folders are grouped by disc directory names
	discs := filepath.Join(root, "untagged")
	writeAudio(filepath.Join(discs, "cd1", "01.flac"), "", 1)
	writeAudio(filepath.Join(discs, "cd2", "02.flac"), "", 2)
	dirs, err = library.Dirs("", []string{discs})
	require.NoError(t, err)
	assert.Equal(t, []string{discs}, dirs)
}

func TestCollectLocalReleaseIDsSkipsInvalidAndMissing(t *testing.T) {
	t.Parallel()

	dirs := []string{
		newTestReleaseDir(t, localReleaseID1),
		newTestReleaseDir(t, "not-a-uuid"),
		t.TempDir(), // no tracks
	}

	ids, err := collectLocalReleaseIDs(t.Context(), dirs)
	require.NoError(t, err)
	assert.True(t, slices.Equal([]string{localReleaseID1}, ids))
}
