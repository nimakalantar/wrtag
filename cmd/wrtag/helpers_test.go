package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"go.senan.xyz/wrtag/tags"
	"go.senan.xyz/wrtag/tags/normtag"
)

func newTestReleaseDir(t *testing.T, mbID string) string {
	t.Helper()

	dir := t.TempDir()
	data, err := os.ReadFile("testdata/empty.flac")
	require.NoError(t, err)

	path := filepath.Join(dir, "track.flac")
	require.NoError(t, os.WriteFile(path, data, 0o644))

	tg := map[string][]string{}
	normtag.Set(tg, normtag.MusicBrainzReleaseID, mbID)
	normtag.Set(tg, normtag.Title, "Track")
	normtag.Set(tg, normtag.Artist, "Artist")
	normtag.Set(tg, normtag.Album, "Release "+mbID[:4])
	normtag.Set(tg, normtag.TrackNumber, "1")
	require.NoError(t, tags.WriteTags(path, tg, tags.Clear))

	return dir
}
