package checks_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.senan.xyz/wrtag/checks"
	"go.senan.xyz/wrtag/musicbrainz"
	"go.senan.xyz/wrtag/pathformat"
	"go.senan.xyz/wrtag/tags"
	"go.senan.xyz/wrtag/tags/normtag"
)

type fakeReleaseGetter struct {
	mu       sync.Mutex
	releases map[string]*musicbrainz.Release
	err      error
	calls    map[string]int
}

func (f *fakeReleaseGetter) GetRelease(_ context.Context, mbid string) (*musicbrainz.Release, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.calls == nil {
		f.calls = map[string]int{}
	}
	f.calls[mbid]++
	if f.err != nil {
		return nil, f.err
	}
	release, ok := f.releases[mbid]
	if !ok {
		return nil, errors.New("release not found")
	}
	return release, nil
}

func (f *fakeReleaseGetter) callCount(mbid string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[mbid]
}

func makeRelease(id, title string, trackTitles ...string) *musicbrainz.Release {
	release := &musicbrainz.Release{
		ID:    id,
		Title: title,
		Artists: []musicbrainz.ArtistCredit{{
			Name:   "Artist",
			Artist: musicbrainz.Artist{Name: "Artist"},
		}},
		Media: []musicbrainz.Media{{
			Format:     "CD",
			Position:   1,
			TrackCount: len(trackTitles),
		}},
	}
	for i, trackTitle := range trackTitles {
		var track musicbrainz.Track
		track.ID = id + "-track-" + string(rune('1'+i))
		track.Position = i + 1
		track.Title = trackTitle
		track.Recording.ID = id + "-recording-" + string(rune('1'+i))
		release.Media[0].Tracks = append(release.Media[0].Tracks, track)
	}
	return release
}

func parsePathFormat(t *testing.T, str string) *pathformat.Format {
	t.Helper()
	var pf pathformat.Format
	require.NoError(t, pf.Parse(str))
	return &pf
}

func TestPathCheck(t *testing.T) {
	t.Parallel()

	const mbid = "11111111-1111-1111-1111-111111111111"
	root := t.TempDir()
	releases := &fakeReleaseGetter{releases: map[string]*musicbrainz.Release{
		mbid: makeRelease(mbid, "Album", "One", "Two"),
	}}
	pf := parsePathFormat(t, filepath.Join(root, "albums", "{{ .Release.ID }}", "{{ pad0 2 .Track.Position }} {{ .Track.Title | safepath }}{{ .Ext }}"))

	check := checks.NewPathCheck(pf, releases)
	assert.Equal(t, "path", check.Name())

	trackTags := func(number string) map[string][]string {
		return map[string][]string{
			normtag.MusicBrainzReleaseID: {mbid},
			normtag.TrackNumber:          {number},
		}
	}

	t.Run("match", func(t *testing.T) {
		t.Parallel()
		expected1 := filepath.Join(root, "albums", mbid, "01 One.flac")
		expected2 := filepath.Join(root, "albums", mbid, "02 Two.flac")
		findings, err := check.Check(context.Background(), checks.Subject{
			Root: filepath.Join(root, "albums"),
			Dir:  filepath.Dir(expected1),
			Tracks: []checks.Track{
				{Path: expected1, Tags: trackTags("1")},
				{Path: expected2, Tags: trackTags("2")},
			},
		})
		require.NoError(t, err)
		assert.Empty(t, findings)
	})

	t.Run("mismatch", func(t *testing.T) {
		t.Parallel()
		check := checks.NewPathCheck(pf, releases)
		actual1 := filepath.Join(root, "albums", mbid, "01 Wrong.flac")
		expected1 := filepath.Join(root, "albums", mbid, "01 One.flac")
		findings, err := check.Check(context.Background(), checks.Subject{
			Root: filepath.Join(root, "albums"),
			Dir:  filepath.Dir(actual1),
			Tracks: []checks.Track{
				{Path: actual1, Tags: trackTags("1")},
				{Path: filepath.Join(root, "albums", mbid, "02 Two.flac"), Tags: trackTags("2")},
			},
		})
		require.NoError(t, err)
		require.Len(t, findings, 1)
		assert.Equal(t, checks.Finding{
			Check:    "path",
			Severity: checks.SeverityError,
			Path:     actual1,
			Message:  `expected path "` + expected1 + `"`,
			Data:     map[string]any{"expected": expected1, "actual": actual1},
		}, findings[0])
	})

	t.Run("network error not cached", func(t *testing.T) {
		t.Parallel()
		boom := errors.New("network down")
		releases := &fakeReleaseGetter{err: boom}
		check := checks.NewPathCheck(pf, releases)
		subject := checks.Subject{
			Dir:    filepath.Join(root, "albums", "wrong"),
			Tracks: []checks.Track{{Path: filepath.Join(root, "albums", "wrong", "01 One.flac"), Tags: trackTags("1")}},
		}

		for range 2 {
			findings, err := check.Check(context.Background(), subject)
			require.NoError(t, err)
			require.Len(t, findings, 1)
			assert.Equal(t, checks.SeverityError, findings[0].Severity)
			assert.Equal(t, subject.Dir, findings[0].Path)
			assert.Contains(t, findings[0].Message, "fetch release "+mbid)
			assert.Contains(t, findings[0].Message, "network down")
		}
		assert.Equal(t, 2, releases.callCount(mbid))
	})

	t.Run("inconsistent mbids", func(t *testing.T) {
		t.Parallel()
		releases := &fakeReleaseGetter{}
		check := checks.NewPathCheck(pf, releases)
		track := func(path, mbid string) checks.Track {
			return checks.Track{Path: path, Tags: map[string][]string{normtag.MusicBrainzReleaseID: {mbid}}}
		}
		findings, err := check.Check(context.Background(), checks.Subject{
			Dir: filepath.Join(root, "albums", "mixed"),
			Tracks: []checks.Track{
				track(filepath.Join(root, "albums", "mixed", "01 One.flac"), mbid),
				track(filepath.Join(root, "albums", "mixed", "02 Two.flac"), "22222222-2222-2222-2222-222222222222"),
			},
		})
		require.NoError(t, err)
		require.Len(t, findings, 1)
		assert.Equal(t, checks.SeverityError, findings[0].Severity)
		assert.Contains(t, findings[0].Message, "inconsistent musicbrainz release ids")
		assert.Zero(t, releases.callCount(mbid))
	})

	t.Run("missing mbid", func(t *testing.T) {
		t.Parallel()
		releases := &fakeReleaseGetter{}
		check := checks.NewPathCheck(pf, releases)
		findings, err := check.Check(context.Background(), checks.Subject{
			Dir:    filepath.Join(root, "albums", "wrong"),
			Tracks: []checks.Track{{Path: filepath.Join(root, "albums", "wrong", "01 One.flac"), Tags: map[string][]string{}}},
		})
		require.NoError(t, err)
		assert.Empty(t, findings)
		assert.Zero(t, releases.callCount(mbid))
	})

	t.Run("track count mismatch", func(t *testing.T) {
		t.Parallel()
		check := checks.NewPathCheck(pf, releases)
		findings, err := check.Check(context.Background(), checks.Subject{
			Dir:    filepath.Join(root, "albums", "wrong"),
			Tracks: []checks.Track{{Path: filepath.Join(root, "albums", "wrong", "01 One.flac"), Tags: trackTags("1")}},
		})
		require.NoError(t, err)
		require.Len(t, findings, 1)
		assert.Equal(t, checks.SeverityWarning, findings[0].Severity)
		assert.Contains(t, findings[0].Message, "track count mismatch")
	})
}

func TestFixtureLibraryAllFindings(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	root := filepath.Join(tmp, "albums")
	releaseDir := filepath.Join(root, "release")
	require.NoError(t, os.MkdirAll(releaseDir, 0o755))

	flac, err := os.ReadFile("testdata/empty.flac")
	require.NoError(t, err)
	trackPath := filepath.Join(releaseDir, "track.flac")
	require.NoError(t, os.WriteFile(trackPath, flac, 0o644))

	const mbid = "22222222-2222-2222-2222-222222222222"
	trackTags := map[string][]string{
		normtag.MusicBrainzReleaseID: {mbid},
		normtag.TrackNumber:          {"1"},
		"CUSTOM_TAG":                 {"x"},
	}
	require.NoError(t, tags.WriteTags(trackPath, trackTags, tags.Clear))
	orphanPath := filepath.Join(releaseDir, "stray.txt")
	require.NoError(t, os.WriteFile(orphanPath, []byte("stray"), 0o644))

	before, err := os.ReadFile(trackPath)
	require.NoError(t, err)

	pf := parsePathFormat(t, filepath.Join(root, "{{ .Release.ID }}", "{{ pad0 2 .Track.Position }} {{ .Track.Title | safepath }}{{ .Ext }}"))
	releases := &fakeReleaseGetter{releases: map[string]*musicbrainz.Release{
		mbid: makeRelease(mbid, "Album", "Title"),
	}}

	selected := []checks.Check{
		checks.NewTagsCheck(nil, nil),
		checks.NewOrphanCheck(map[string]struct{}{"*.log": {}}),
		checks.NewPathCheck(pf, releases),
	}

	findings, err := checks.Run(context.Background(), selected, root, nil)
	require.NoError(t, err)

	var got []string
	for _, f := range findings {
		got = append(got, f.Check+"|"+string(f.Severity)+"|"+filepath.Base(f.Path)+"|"+f.Message)
	}
	expectedPath := filepath.Join(root, mbid, "01 Title.flac")
	assert.Equal(t, []string{
		"orphan|warning|stray.txt|orphan file",
		"path|error|track.flac|expected path \"" + expectedPath + "\"",
		"tags|warning|track.flac|unrecognised tag CUSTOM_TAG",
		"tags|error|track.flac|missing required tag ARTIST",
		"tags|error|track.flac|missing required tag MUSICBRAINZ_TRACKID",
		"tags|error|track.flac|missing required tag TITLE",
	}, got)

	after, err := os.ReadFile(trackPath)
	require.NoError(t, err)
	assert.Equal(t, before, after, "lint checks must not mutate files")

}

func TestPathCheckSymlinkedRoot(t *testing.T) {
	t.Parallel()

	const mbid = "33333333-3333-3333-3333-333333333333"
	tmp := t.TempDir()
	realRoot := filepath.Join(tmp, "real")
	releaseDir := filepath.Join(realRoot, "albums", mbid)
	require.NoError(t, os.MkdirAll(releaseDir, 0o755))
	flac, err := os.ReadFile("testdata/empty.flac")
	require.NoError(t, err)
	filename := "01 One.flac"
	require.NoError(t, os.WriteFile(filepath.Join(releaseDir, filename), flac, 0o644))

	linkRoot := filepath.Join(tmp, "link")
	require.NoError(t, os.Symlink(realRoot, linkRoot))

	pf := parsePathFormat(t, filepath.Join(linkRoot, "albums", "{{ .Release.ID }}", "{{ pad0 2 .Track.Position }} {{ .Track.Title | safepath }}{{ .Ext }}"))
	releases := &fakeReleaseGetter{releases: map[string]*musicbrainz.Release{
		mbid: makeRelease(mbid, "Album", "One"),
	}}
	check := checks.NewPathCheck(pf, releases)

	// actual path uses the resolved root while the path format uses the symlink
	findings, err := check.Check(context.Background(), checks.Subject{
		Root: filepath.Join(linkRoot, "albums"),
		Dir:  filepath.Join(linkRoot, "albums", mbid),
		Tracks: []checks.Track{{
			Path: filepath.Join(releaseDir, filename),
			Tags: map[string][]string{
				normtag.MusicBrainzReleaseID: {mbid},
				normtag.TrackNumber:          {"1"},
			},
		}},
	})
	require.NoError(t, err)
	assert.Empty(t, findings)
}

func TestPathCheckRequiresPathFormat(t *testing.T) {
	t.Parallel()
	var pf pathformat.Format
	check := checks.NewPathCheck(&pf, &fakeReleaseGetter{})
	_, err := check.Check(context.Background(), checks.Subject{Dir: "/music/release"})
	require.ErrorContains(t, err, "no path format configured")
}

func TestPathCheckMultiDisc(t *testing.T) {
	t.Parallel()

	const mbid = "44444444-4444-4444-4444-444444444444"
	root := t.TempDir()

	// Media and tracks are deliberately out of position order to check that
	// path checking aligns by playback position rather than input order.
	release := &musicbrainz.Release{
		ID:    mbid,
		Title: "Album",
		Artists: []musicbrainz.ArtistCredit{{
			Name:   "Artist",
			Artist: musicbrainz.Artist{Name: "Artist"},
		}},
		Media: []musicbrainz.Media{
			{
				Format:     "CD",
				Position:   2,
				TrackCount: 2,
				Tracks: []musicbrainz.Track{
					{ID: "d2t2", Position: 2, Title: "Two Two"},
					{ID: "d2t1", Position: 1, Title: "Two One"},
				},
			},
			{
				Format:     "CD",
				Position:   1,
				TrackCount: 2,
				Tracks: []musicbrainz.Track{
					{ID: "d1t2", Position: 2, Title: "One Two"},
					{ID: "d1t1", Position: 1, Title: "One One"},
				},
			},
		},
	}

	pf := parsePathFormat(t, filepath.Join(
		root, "albums", "{{ .Release.ID }}",
		"d{{ pad0 2 .Media.Position }} {{ pad0 2 .Track.Position }} {{ .Track.Title | safepath }}{{ .Ext }}",
	))
	releases := &fakeReleaseGetter{releases: map[string]*musicbrainz.Release{mbid: release}}
	check := checks.NewPathCheck(pf, releases)
	dir := filepath.Join(root, "albums", mbid)
	path := func(name string) string { return filepath.Join(dir, name) }
	track := func(localPath string, disc, number int) checks.Track {
		return checks.Track{Path: localPath, Tags: map[string][]string{
			normtag.MusicBrainzReleaseID: {mbid},
			normtag.DiscNumber:           {strconv.Itoa(disc)},
			normtag.TrackNumber:          {strconv.Itoa(number)},
		}}
	}

	correct := []checks.Track{
		track(path("d02 02 Two Two.flac"), 2, 2),
		track(path("d01 02 One Two.flac"), 1, 2),
		track(path("d02 01 Two One.flac"), 2, 1),
		track(path("d01 01 One One.flac"), 1, 1),
	}
	findings, err := check.Check(context.Background(), checks.Subject{Dir: dir, Tracks: correct})
	require.NoError(t, err)
	assert.Empty(t, findings)

	// A disc 2 track placed in the disc 1 filename is reported against its
	// disc 2 expected path.
	wrongPath := path("d01 01 Two One.flac")
	expectedPath := path("d02 01 Two One.flac")
	wrong := []checks.Track{
		track(wrongPath, 2, 1),
		track(path("d02 02 Two Two.flac"), 2, 2),
		track(path("d01 02 One Two.flac"), 1, 2),
		track(path("d01 01 One One.flac"), 1, 1),
	}
	findings, err = check.Check(context.Background(), checks.Subject{Dir: dir, Tracks: wrong})
	require.NoError(t, err)
	require.Len(t, findings, 1)
	assert.Equal(t, checks.Finding{
		Check:    "path",
		Severity: checks.SeverityError,
		Path:     wrongPath,
		Message:  `expected path "` + expectedPath + `"`,
		Data:     map[string]any{"expected": expectedPath, "actual": wrongPath},
	}, findings[0])
}

type blockingReleaseGetter struct {
	mu      sync.Mutex
	calls   map[string]int
	started chan struct{}
	unblock chan struct{}
	release *musicbrainz.Release
	err     error
}

func (f *blockingReleaseGetter) GetRelease(_ context.Context, mbid string) (*musicbrainz.Release, error) {
	f.mu.Lock()
	if f.calls == nil {
		f.calls = map[string]int{}
	}
	f.calls[mbid]++
	first := f.calls[mbid] == 1
	f.mu.Unlock()

	if first {
		close(f.started)
		<-f.unblock
	}
	return f.release, f.err
}

func (f *blockingReleaseGetter) callCount(mbid string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[mbid]
}

func TestPathCheckDeduplicatesInFlightReleaseLookups(t *testing.T) {
	t.Parallel()

	const mbid = "55555555-5555-5555-5555-555555555555"
	root := t.TempDir()
	pf := parsePathFormat(t, filepath.Join(
		root, "albums", "{{ .Release.ID }}",
		"{{ pad0 2 .Track.Position }} {{ .Track.Title | safepath }}{{ .Ext }}",
	))
	getter := &blockingReleaseGetter{
		started: make(chan struct{}),
		unblock: make(chan struct{}),
		err:     errors.New("network down"),
	}
	check := checks.NewPathCheck(pf, getter)
	subject := checks.Subject{
		Dir: filepath.Join(root, "albums", "wrong"),
		Tracks: []checks.Track{{
			Path: filepath.Join(root, "albums", "wrong", "01 One.flac"),
			Tags: map[string][]string{
				normtag.MusicBrainzReleaseID: {mbid},
				normtag.TrackNumber:          {"1"},
			},
		}},
	}

	const workers = 8
	ready := make(chan struct{}, workers)
	results := make(chan []checks.Finding, workers)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ready <- struct{}{}
			findings, err := check.Check(context.Background(), subject)
			require.NoError(t, err)
			results <- findings
		}()
	}
	for range workers {
		<-ready
	}
	<-getter.started
	// Let the other workers join the in-flight call before releasing it.
	time.Sleep(50 * time.Millisecond)
	close(getter.unblock)
	wg.Wait()
	close(results)

	for findings := range results {
		require.Len(t, findings, 1)
		assert.Contains(t, findings[0].Message, "network down")
	}
	assert.Equal(t, 1, getter.callCount(mbid), "concurrent lookups should share one in-flight call")

	// The error is not cached, so a later lookup tries again.
	findings, err := check.Check(context.Background(), subject)
	require.NoError(t, err)
	require.Len(t, findings, 1)
	assert.Contains(t, findings[0].Message, "network down")
	assert.Equal(t, 2, getter.callCount(mbid))
}
