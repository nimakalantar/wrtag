package checks_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.senan.xyz/wrtag/checks"
	"go.senan.xyz/wrtag/tags"
	"go.senan.xyz/wrtag/tags/normtag"
)

func writeDuplicateTrack(t *testing.T, path string, tagValues map[string][]string) string {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	data, err := os.ReadFile("testdata/empty.flac")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, data, 0o644))
	if len(tagValues) > 0 {
		require.NoError(t, tags.WriteTags(path, tagValues, tags.Clear))
	}
	return path
}

func trackTags(albumID, recordingID string) map[string][]string {
	return map[string][]string{
		normtag.MusicBrainzReleaseID:   {albumID},
		normtag.MusicBrainzRecordingID: {recordingID},
	}
}

func TestDuplicatesCheckTrackMode(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	a := writeDuplicateTrack(t, filepath.Join(root, "albums", "Rel A", "01.flac"), trackTags("rel-1", "trk-1"))
	b := writeDuplicateTrack(t, filepath.Join(root, "albums", "Rel B", "01.flac"), trackTags("rel-1", "trk-1"))
	writeDuplicateTrack(t, filepath.Join(root, "albums", "Rel A", "02.flac"), trackTags("rel-1", "trk-2"))
	writeDuplicateTrack(t, filepath.Join(root, "albums", "Rel C", "01.flac"), trackTags("rel-2", "trk-1"))

	// Tracks missing either duplicate key are ignored, even when they share
	// the other key.
	writeDuplicateTrack(t, filepath.Join(root, "albums", "Rel D", "01.flac"), map[string][]string{
		normtag.MusicBrainzReleaseID: {"rel-1"},
	})
	writeDuplicateTrack(t, filepath.Join(root, "albums", "Rel E", "01.flac"), map[string][]string{
		normtag.MusicBrainzRecordingID: {"trk-1"},
	})
	writeDuplicateTrack(t, filepath.Join(root, "albums", "Rel F", "01.flac"), map[string][]string{})
	writeDuplicateTrack(t, filepath.Join(root, "albums", "Rel G", "01.flac"), map[string][]string{
		normtag.MusicBrainzReleaseID:   {""},
		normtag.MusicBrainzRecordingID: {""},
	})
	writeDuplicateTrack(t, filepath.Join(root, "albums", "Rel H", "01.flac"), map[string][]string{
		normtag.MusicBrainzReleaseID:   {"rel-1"},
		normtag.MusicBrainzRecordingID: {""},
	})
	writeDuplicateTrack(t, filepath.Join(root, "albums", "Rel I", "01.flac"), map[string][]string{
		normtag.MusicBrainzReleaseID:   {""},
		normtag.MusicBrainzRecordingID: {"trk-1"},
	})

	check := checks.NewDuplicatesCheck(checks.DuplicatesCheckConfig{})
	assert.Equal(t, "duplicates", check.Name())

	findings, err := checks.Run(context.Background(), []checks.Check{check}, root, nil)
	require.NoError(t, err)
	require.Len(t, findings, 1)
	assert.Equal(t, checks.Finding{
		Check:    "duplicates",
		Severity: checks.SeverityWarning,
		Path:     a,
		Message:  fmt.Sprintf("duplicate track: 2 copies: %s, %s", a, b),
		Data: map[string]any{
			"keys": map[string]string{
				normtag.MusicBrainzReleaseID:   "rel-1",
				normtag.MusicBrainzRecordingID: "trk-1",
			},
			"paths": []string{a, b},
			"count": 2,
		},
	}, findings[0])
}

func TestDuplicatesCheckExplicitDirsWithoutPathFormat(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	a := writeDuplicateTrack(t, filepath.Join(root, "Rel A", "01.flac"), trackTags("rel-1", "trk-1"))
	b := writeDuplicateTrack(t, filepath.Join(root, "Rel B", "01.flac"), trackTags("rel-1", "trk-1"))
	writeDuplicateTrack(t, filepath.Join(root, "Rel C", "01.flac"), trackTags("rel-2", "trk-2"))

	check := checks.NewDuplicatesCheck(checks.DuplicatesCheckConfig{})
	findings, err := checks.Run(context.Background(), []checks.Check{check}, "", []string{
		filepath.Dir(b),
		filepath.Dir(a),
		filepath.Join(root, "Rel C"),
	})
	require.NoError(t, err)
	require.Len(t, findings, 1)
	assert.Equal(t, a, findings[0].Path)
	assert.Equal(t, fmt.Sprintf("duplicate track: 2 copies: %s, %s", a, b), findings[0].Message)
}

func TestDuplicatesCheckAlbumMode(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	a1 := writeDuplicateTrack(t, filepath.Join(root, "albums", "Album A", "01.flac"), trackTags("rel-1", "trk-1"))
	a2 := writeDuplicateTrack(t, filepath.Join(root, "albums", "Album A", "02.flac"), trackTags("rel-1", "trk-2"))
	b1 := writeDuplicateTrack(t, filepath.Join(root, "albums", "Album B", "01.flac"), trackTags("rel-1", "trk-3"))
	writeDuplicateTrack(t, filepath.Join(root, "albums", "Album C", "01.flac"), trackTags("rel-2", "trk-1"))
	writeDuplicateTrack(t, filepath.Join(root, "albums", "Album D", "01.flac"), map[string][]string{
		normtag.MusicBrainzRecordingID: {"trk-9"},
	})

	// Track mode does not consider these duplicates because track IDs differ.
	trackCheck := checks.NewDuplicatesCheck(checks.DuplicatesCheckConfig{})
	findings, err := checks.Run(context.Background(), []checks.Check{trackCheck}, root, nil)
	require.NoError(t, err)
	assert.Empty(t, findings)

	albumCheck := checks.NewDuplicatesCheck(checks.DuplicatesCheckConfig{Album: true})
	findings, err = checks.Run(context.Background(), []checks.Check{albumCheck}, root, nil)
	require.NoError(t, err)
	require.Len(t, findings, 1)

	dirA, dirB := filepath.Dir(a1), filepath.Dir(b1)
	assert.Equal(t, checks.Finding{
		Check:    "duplicates",
		Severity: checks.SeverityWarning,
		Path:     dirA,
		Message:  fmt.Sprintf("duplicate album: 2 copies: %s, %s", dirA, dirB),
		Data: map[string]any{
			"keys": map[string]string{
				normtag.MusicBrainzReleaseID: "rel-1",
			},
			"dirs":  []string{dirA, dirB},
			"paths": []string{a1, a2, b1},
			"count": 2,
		},
	}, findings[0])
}

func TestDuplicatesCheckDeterministicOrder(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	a := writeDuplicateTrack(t, filepath.Join(root, "a", "rel", "01.flac"), trackTags("rel-1", "trk-1"))
	b := writeDuplicateTrack(t, filepath.Join(root, "b", "rel", "02.flac"), trackTags("rel-1", "trk-1"))
	c := writeDuplicateTrack(t, filepath.Join(root, "c", "rel", "01.flac"), trackTags("rel-2", "trk-2"))
	d := writeDuplicateTrack(t, filepath.Join(root, "d", "rel", "01.flac"), trackTags("rel-2", "trk-2"))

	check := checks.NewDuplicatesCheck(checks.DuplicatesCheckConfig{})
	dirs := []string{filepath.Dir(d), filepath.Dir(c), filepath.Dir(b), filepath.Dir(a)}
	first, err := check.CheckLibrary(context.Background(), dirs)
	require.NoError(t, err)
	require.Len(t, first, 2)

	expected := []checks.Finding{
		{
			Check:    "duplicates",
			Severity: checks.SeverityWarning,
			Path:     a,
			Message:  fmt.Sprintf("duplicate track: 2 copies: %s, %s", a, b),
			Data: map[string]any{
				"keys": map[string]string{
					normtag.MusicBrainzReleaseID:   "rel-1",
					normtag.MusicBrainzRecordingID: "trk-1",
				},
				"paths": []string{a, b},
				"count": 2,
			},
		},
		{
			Check:    "duplicates",
			Severity: checks.SeverityWarning,
			Path:     c,
			Message:  fmt.Sprintf("duplicate track: 2 copies: %s, %s", c, d),
			Data: map[string]any{
				"keys": map[string]string{
					normtag.MusicBrainzReleaseID:   "rel-2",
					normtag.MusicBrainzRecordingID: "trk-2",
				},
				"paths": []string{c, d},
				"count": 2,
			},
		},
	}
	assert.Equal(t, expected, first)

	for range 5 {
		got, err := check.CheckLibrary(context.Background(), dirs)
		require.NoError(t, err)
		assert.Equal(t, first, got)
	}
}

func TestDuplicatesCheckReadErrorTolerance(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	good := writeDuplicateTrack(t, filepath.Join(root, "albums", "Rel A", "01 Good.flac"), trackTags("rel-1", "trk-1"))
	badPath := filepath.Join(root, "albums", "Rel A", "02 Bad.flac")
	require.NoError(t, os.WriteFile(badPath, []byte("not a flac"), 0o644))
	other := writeDuplicateTrack(t, filepath.Join(root, "albums", "Rel B", "01.flac"), trackTags("rel-1", "trk-1"))

	check := checks.NewDuplicatesCheck(checks.DuplicatesCheckConfig{})
	findings, err := checks.Run(context.Background(), []checks.Check{check}, root, nil)
	require.NoError(t, err)

	var readFindings, duplicateFindings []checks.Finding
	for _, f := range findings {
		if f.Check == checks.NameRead {
			readFindings = append(readFindings, f)
		}
		if f.Check == checks.NameDuplicates {
			duplicateFindings = append(duplicateFindings, f)
		}
	}
	require.Len(t, readFindings, 1)
	assert.Equal(t, checks.NameRead, readFindings[0].Check)
	assert.Equal(t, checks.SeverityError, readFindings[0].Severity)
	assert.Equal(t, filepath.Dir(badPath), readFindings[0].Path)
	assert.Contains(t, readFindings[0].Message, badPath)

	require.Len(t, duplicateFindings, 1)
	assert.Equal(t, good, duplicateFindings[0].Path)
	assert.Equal(t, []string{good, other}, duplicateFindings[0].Data["paths"])
}

func TestDuplicatesCheckConcurrentWithOtherChecks(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	a := writeDuplicateTrack(t, filepath.Join(root, "Rel A", "01.flac"), trackTags("rel-1", "trk-1"))
	b := writeDuplicateTrack(t, filepath.Join(root, "Rel B", "01.flac"), trackTags("rel-1", "trk-1"))

	duplicates := checks.NewDuplicatesCheck(checks.DuplicatesCheckConfig{})
	tagsCheck := checks.NewTagsCheck(nil, nil)

	const runs = 8
	type result struct {
		findings []checks.Finding
		err      error
	}
	done := make(chan result, runs)
	var wg sync.WaitGroup
	for range runs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			findings, err := checks.Run(context.Background(), []checks.Check{duplicates, tagsCheck}, root, nil)
			done <- result{findings: findings, err: err}
		}()
	}
	wg.Wait()
	close(done)

	for res := range done {
		require.NoError(t, res.err)
		var duplicateFindings []checks.Finding
		for _, f := range res.findings {
			if f.Check == checks.NameDuplicates {
				duplicateFindings = append(duplicateFindings, f)
			}
		}
		require.Len(t, duplicateFindings, 1)
		assert.Equal(t, a, duplicateFindings[0].Path)
		paths, ok := duplicateFindings[0].Data["paths"].([]string)
		require.True(t, ok)
		assert.Equal(t, []string{a, b}, paths)
	}
}

func TestDuplicatesCheckContextCancellation(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	writeDuplicateTrack(t, filepath.Join(root, "Rel A", "01.flac"), trackTags("rel-1", "trk-1"))
	writeDuplicateTrack(t, filepath.Join(root, "Rel B", "01.flac"), trackTags("rel-1", "trk-1"))

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	check := checks.NewDuplicatesCheck(checks.DuplicatesCheckConfig{})
	findings, err := check.CheckLibrary(ctx, []string{filepath.Join(root, "Rel A"), filepath.Join(root, "Rel B")})
	require.ErrorIs(t, err, context.Canceled)
	assert.Empty(t, findings)
}

func TestDuplicatesCheckNoCopiesDoesNotReport(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	writeDuplicateTrack(t, filepath.Join(root, "Rel A", "01.flac"), trackTags("rel-1", "trk-1"))
	writeDuplicateTrack(t, filepath.Join(root, "Rel B", "01.flac"), trackTags("rel-2", "trk-1"))
	writeDuplicateTrack(t, filepath.Join(root, "Rel C", "01.flac"), trackTags("rel-3", "trk-1"))

	// The same recording on different releases is not a track duplicate.
	check := checks.NewDuplicatesCheck(checks.DuplicatesCheckConfig{})
	findings, err := checks.Run(context.Background(), []checks.Check{check}, root, nil)
	require.NoError(t, err)
	assert.Empty(t, findings)

	// Album mode likewise needs the same release ID in at least two dirs.
	albumCheck := checks.NewDuplicatesCheck(checks.DuplicatesCheckConfig{Album: true})
	findings, err = checks.Run(context.Background(), []checks.Check{albumCheck}, root, nil)
	require.NoError(t, err)
	assert.Empty(t, findings)
}

func TestDuplicatesCheckSameDirDistinctPaths(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	a := writeDuplicateTrack(t, filepath.Join(root, "Rel A", "01.flac"), trackTags("rel-1", "trk-1"))
	b := writeDuplicateTrack(t, filepath.Join(root, "Rel A", "02.flac"), trackTags("rel-1", "trk-1"))

	check := checks.NewDuplicatesCheck(checks.DuplicatesCheckConfig{})
	findings, err := checks.Run(context.Background(), []checks.Check{check}, root, nil)
	require.NoError(t, err)
	require.Len(t, findings, 1)
	assert.Equal(t, a, findings[0].Path)
	paths := findings[0].Data["paths"].([]string)
	assert.True(t, slices.Equal([]string{a, b}, paths))
	assert.True(t, strings.HasPrefix(findings[0].Message, "duplicate track: 2 copies: "))
}

func TestDuplicatesCheckDoesNotDuplicateRunnerReadFindings(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	releaseDir := filepath.Join(root, "release")
	require.NoError(t, os.MkdirAll(releaseDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(releaseDir, "02 Bad.flac"), []byte("not a flac"), 0o644))

	selected := []checks.Check{
		checks.NewDuplicatesCheck(checks.DuplicatesCheckConfig{}),
		checks.NewOrphanCheck(nil),
	}
	findings, err := checks.Run(context.Background(), selected, root, nil)
	require.NoError(t, err)

	var readFindings []checks.Finding
	for _, f := range findings {
		if f.Check == checks.NameRead {
			readFindings = append(readFindings, f)
		}
	}
	require.Len(t, readFindings, 1)
	assert.Equal(t, releaseDir, readFindings[0].Path)
}
