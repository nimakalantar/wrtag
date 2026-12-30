package wrtag

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.senan.xyz/wrtag/musicbrainz"
	"go.senan.xyz/wrtag/pathformat"
	"go.senan.xyz/wrtag/tags"
	"go.senan.xyz/wrtag/tags/normtag"
	"golang.org/x/time/rate"
)

// ⚠️ Note, core wrtag functionality is tested from ./cmd/wrtag/

func TestDiffer(t *testing.T) {
	t.Parallel()

	var score float64
	diff := Differ(&score)

	diff(1, "x", "aaaaa", "aaaaa")
	diff(1, "x", "aaaaa", "aaaaX")
	assert.InEpsilon(t, 90.0, score, 0) // 9 of 10 chars the same
}

func TestDiffWeightsLowerBound(t *testing.T) {
	t.Parallel()

	var score float64
	diff := Differ(&score)

	// all the same, but label/catalogue num mismatch
	diff(0, "label", "Columbia", "uh some other label")
	diff(0, "catalogue num", "Columbia", "not the same catalogue num")

	diff(1, "track 1", "The Day I Met God", "The Day I Met God")
	diff(1, "track 2", "Catholic Day", "Catholic Day")
	diff(1, "track 3", "Nine Plan Failed", "Nine Plan Failed")
	diff(1, "track 4", "Family of Noise", "Family of Noise")
	diff(1, "track 5", "Digital Tenderness", "Digital Tenderness")

	// but that's fine since we gave those 0 weight
	assert.InEpsilon(t, 100.0, score, 0)
}

func TestDiffWeightsUpperBound(t *testing.T) {
	t.Parallel()

	var score float64
	diff := Differ(&score)

	// all the same, but label/catalogue num mismatch
	diff(2, "label", "Columbia", "uh some other label")
	diff(2, "catalogue num", "Columbia", "not the same catalogue num")

	diff(1, "track 1", "The Day I Met God", "The Day I Met God")
	diff(1, "track 2", "Catholic Day", "Catholic Day")
	diff(1, "track 3", "Nine Plan Failed", "Nine Plan Failed")
	diff(1, "track 4", "Family of Noise", "Family of Noise")
	diff(1, "track 5", "Digital Tenderness", "Digital Tenderness")

	// bad score since we really care about label / catalogue num
	assert.InDelta(t, 32.0, score, 1)
}

func TestDiffNorm(t *testing.T) {
	t.Parallel()

	var score float64
	diff := Differ(&score)

	diff(1, "label", "Columbia", "COLUMBIA")
	diff(1, "catalogue num", "CLO LP 3", "CLOLP3")

	require.InEpsilon(t, 100.0, score, 0) // we don't care about case or spaces
}

func TestDiffIgnoreMissing(t *testing.T) {
	t.Parallel()

	var score float64
	diff := Differ(&score)

	diff(1, "label", "", "COLUMBIA")
	diff(1, "catalogue num", "CLO LP 3", "CLOLP3")

	assert.InEpsilon(t, 100.0, score, 0)
}

// https://github.com/sentriz/wrtag/issues/99
func TestNegativeScore(t *testing.T) {
	t.Parallel()

	var score float64
	diff := Differ(&score)

	diff(1, "release", "Moon Boots", "Moon Boots")
	diff(1, "artist", "Bird Bear Hare and Fish", "BBHF")
	diff(1, "label", "", "SME Records")
	diff(1, "catalogue num", "", "SECL-2324")
	diff(1, "upc", "", "4547366368383")
	diff(1, "media format", "", "CD")

	diff(1, "track 1", "Bird Bear Hare and Fish – ウクライナ", "BBHF – ウクライナ")
	diff(1, "track 2", "Bird Bear Hare and Fish – ライカ", "BBHF – ライカ")
	diff(1, "track 3", "Bird Bear Hare and Fish – ダッシュボード", "BBHF – ダッシュボード")
	diff(1, "track 4", "Bird Bear Hare and Fish – レプリカント", "BBHF – レプリカント")
	diff(1, "track 5", "Bird Bear Hare and Fish – Hearts", "BBHF – Hearts")
	diff(1, "track 6", "Bird Bear Hare and Fish – 夏の光", "BBHF – 夏の光")
	diff(1, "track 7", "Bird Bear Hare and Fish – ページ", "BBHF – ページ")
	diff(1, "track 8", "Bird Bear Hare and Fish – Wake Up", "BBHF – Wake Up")
	diff(1, "track 9", "Bird Bear Hare and Fish – Different", "BBHF – Different")
	diff(1, "track 10", "Bird Bear Hare and Fish – 骨の音", "BBHF – 骨の音")
	diff(1, "track 11", "Bird Bear Hare and Fish – 次の火", "BBHF – 次の火")
	diff(1, "track 12", "Bird Bear Hare and Fish – Work", "BBHF – Work")

	assert.InEpsilon(t, 37, score, 1)
}

func TestDiffNormText(t *testing.T) {
	t.Parallel()

	assert.Empty(t, diffNormText(""))
	assert.Empty(t, diffNormText(" "))
	assert.Equal(t, "123", diffNormText(" 1!2!3 "))
	assert.Equal(t, "séan", diffNormText("SÉan"))
	assert.Equal(t, "hello世界", diffNormText("~~ 【 Hello, 世界。 】~~ 😉"))
}

func TestIsNonFatalError(t *testing.T) {
	t.Parallel()

	assert.True(t, IsNonFatalError(ErrScoreTooLow))
	assert.True(t, IsNonFatalError(ErrTrackCountMismatch))
	assert.False(t, IsNonFatalError(ErrNoTracks))
	assert.False(t, IsNonFatalError(ErrNotSortable))
	assert.False(t, IsNonFatalError(ErrSelfCopy))
}

func TestNewDirContext(t *testing.T) {
	t.Parallel()

	dc := NewDirContext()
	assert.NotNil(t, dc.knownDestPaths)
	assert.Empty(t, dc.knownDestPaths)
}

func TestMoveCanModifyDest(t *testing.T) {
	t.Parallel()

	move := NewMove(false)
	assert.True(t, move.CanModifyDest())

	dryRunMove := NewMove(true)
	assert.False(t, dryRunMove.CanModifyDest())
}

func TestCopyCanModifyDest(t *testing.T) {
	t.Parallel()

	cpy := NewCopy(false)
	assert.True(t, cpy.CanModifyDest())

	dryRunCopy := NewCopy(true)
	assert.False(t, dryRunCopy.CanModifyDest())
}

func TestReflinkCanModifyDest(t *testing.T) {
	t.Parallel()

	reflink := NewReflink(false)
	assert.True(t, reflink.CanModifyDest())

	dryRunReflink := NewReflink(true)
	assert.False(t, dryRunReflink.CanModifyDest())
}

func TestWriteReleaseUsesEnglishArtistAliases(t *testing.T) {
	t.Parallel()

	toyBox := musicbrainz.Artist{
		ID:       "toybox-id",
		Name:     "といぼっくす",
		SortName: "といぼっくす",
		Aliases: []musicbrainz.Alias{
			{Name: "The Toy Box", Locale: "en", Primary: true},
		},
	}
	jamesBrown := musicbrainz.Artist{
		ID:       "james-brown-id",
		Name:     "James Brown",
		SortName: "Brown, James",
		Aliases: []musicbrainz.Alias{
			{Name: "James Joseph Brown", Locale: "en", Primary: true},
		},
	}
	fallback := musicbrainz.Artist{
		ID:       "fallback-id",
		Name:     "二度寝",
		SortName: "二度寝",
		Aliases: []musicbrainz.Alias{
			{Name: "Nidone", Locale: "en"},
		},
	}
	credits := []musicbrainz.ArtistCredit{
		{Name: "といぼっくす", JoinPhrase: " & ", Artist: toyBox},
		{Name: "James Brown", JoinPhrase: " feat. ", Artist: jamesBrown},
		{Name: "二度寝", Artist: fallback},
	}

	track := musicbrainz.Track{
		ID:       "track-id",
		Title:    "Track",
		Position: 1,
		Artists:  credits,
	}
	track.Recording.ID = "recording-id"

	release := &musicbrainz.Release{
		ID:      "release-id",
		Title:   "Acoustic YMO",
		Artists: credits,
		LabelInfo: []musicbrainz.LabelInfo{{
			Label:         musicbrainz.Label{Name: "Label"},
			CatalogNumber: "CAT",
		}},
		Media: []musicbrainz.Media{{
			Position:   1,
			TrackCount: 1,
			Format:     "CD",
			Tracks:     []musicbrainz.Track{track},
		}},
	}

	dest := map[string][]string{}
	WriteRelease(dest, release, musicbrainz.AnyLabelInfo(release), nil, &release.Media[0], &track)

	const expectedCredit = "The Toy Box & James Brown feat. Nidone"
	for _, tag := range []string{
		normtag.AlbumArtist,
		normtag.Artist,
		normtag.AlbumArtistCredit,
		normtag.ArtistCredit,
	} {
		assert.Equal(t, expectedCredit, normtag.Get(dest, tag), tag)
	}

	expectedNames := []string{"The Toy Box", "James Brown", "Nidone"}
	for _, tag := range []string{
		normtag.AlbumArtists,
		normtag.Artists,
		normtag.AlbumArtistsCredit,
		normtag.ArtistsCredit,
	} {
		assert.Equal(t, expectedNames, normtag.Values(dest, tag), tag)
	}

	assert.Equal(t, "release-id", normtag.Get(dest, normtag.MusicBrainzReleaseID))
	assert.Equal(t, "track-id", normtag.Get(dest, normtag.MusicBrainzTrackID))
	assert.Equal(t, "recording-id", normtag.Get(dest, normtag.MusicBrainzRecordingID))
	expectedIDs := []string{"toybox-id", "james-brown-id", "fallback-id"}
	assert.Equal(t, expectedIDs, normtag.Values(dest, normtag.MusicBrainzAlbumArtistID))
	assert.Equal(t, expectedIDs, normtag.Values(dest, normtag.MusicBrainzArtistID))
}

func TestDiffReleaseUsesEnglishArtistAliases(t *testing.T) {
	t.Parallel()

	artist := musicbrainz.Artist{
		Name: "といぼっくす",
		Aliases: []musicbrainz.Alias{
			{Name: "The Toy Box", Locale: "en", Primary: true},
		},
	}
	credits := []musicbrainz.ArtistCredit{{Name: "といぼっくす", Artist: artist}}
	release := &musicbrainz.Release{
		Title:   "Acoustic YMO",
		Artists: credits,
		Barcode: "123",
		LabelInfo: []musicbrainz.LabelInfo{{
			Label:         musicbrainz.Label{Name: "Label"},
			CatalogNumber: "CAT",
		}},
		Media: []musicbrainz.Media{{Format: "CD"}},
	}
	track := musicbrainz.Track{Title: "Track", Artists: credits}
	tagFiles := []map[string][]string{{
		normtag.Album:        {"Acoustic YMO"},
		normtag.AlbumArtist:  {"The Toy Box"},
		normtag.Label:        {"Label"},
		normtag.CatalogueNum: {"CAT"},
		normtag.Barcode:      {"123"},
		normtag.MediaFormat:  {"CD"},
		normtag.Artist:       {"The Toy Box"},
		normtag.Title:        {"Track"},
	}}

	score, diffs := DiffRelease(nil, release, []musicbrainz.Track{track}, tagFiles)
	assert.InDelta(t, 100, score, 0)

	var foundArtist, foundTrack bool
	for _, d := range diffs {
		switch d.Field {
		case "artist":
			foundArtist = true
			assert.True(t, d.Equal)
		case "track 1":
			foundTrack = true
			assert.True(t, d.Equal)
		}
	}
	assert.True(t, foundArtist)
	assert.True(t, foundTrack)
}

func TestReleaseConsensusValue(t *testing.T) {
	t.Parallel()

	tagFilesWith := func(field string, values ...string) []map[string][]string {
		tagFiles := make([]map[string][]string, 0, len(values))
		for _, value := range values {
			tagFile := map[string][]string{}
			if value != "" {
				normtag.Set(tagFile, field, value)
			}
			tagFiles = append(tagFiles, tagFile)
		}
		return tagFiles
	}

	for _, test := range []struct {
		name   string
		field  string
		values []string
		want   string
	}{
		{
			name:   "album majority wins",
			field:  normtag.Album,
			values: []string{"13 CDs", "13 CDs", "13 CDs", "13 CDs (disc 5)"},
			want:   "13 CDs",
		},
		{
			name:   "album majority wins with deviant first track",
			field:  normtag.Album,
			values: []string{"13 CDs (disc 5)", "13 CDs", "13 CDs", "13 CDs"},
			want:   "13 CDs",
		},
		{
			name:   "album disc variants normalize to base",
			field:  normtag.Album,
			values: []string{"13 CDs (disc 1)", "13 CDs (disc 2)", "13 CDs (disc 3)"},
			want:   "13 CDs",
		},
		{
			name:   "album disc variants and base normalize",
			field:  normtag.Album,
			values: []string{"13 CDs (disc 2)", "13 CDs", "Other"},
			want:   "13 CDs",
		},
		{
			name:   "uniform album with disc suffix unchanged",
			field:  normtag.Album,
			values: []string{"A LA SALA (disc 1)", "A LA SALA (disc 1)"},
			want:   "A LA SALA (disc 1)",
		},
		{
			name:   "album tie falls back to first non-empty",
			field:  normtag.Album,
			values: []string{"Debut Album", "Other Album"},
			want:   "Debut Album",
		},
		{
			name:   "album tie with repeated values falls back to first",
			field:  normtag.Album,
			values: []string{"Album B", "Album A", "Album B", "Album A"},
			want:   "Album B",
		},
		{
			name:   "normal album unchanged",
			field:  normtag.Album,
			values: []string{"A LA SALA", "A LA SALA", "A LA SALA"},
			want:   "A LA SALA",
		},
		{
			name:   "empty album values skipped",
			field:  normtag.Album,
			values: []string{"", "A LA SALA", "A LA SALA"},
			want:   "A LA SALA",
		},
		{
			name:   "album empty first track falls back to next non-empty",
			field:  normtag.Album,
			values: []string{"", "Album B", "Album A"},
			want:   "Album B",
		},
		{
			name:   "label majority wins",
			field:  normtag.Label,
			values: []string{"Wrong Label", "Right Label", "Right Label"},
			want:   "Right Label",
		},
		{
			name:   "label tie falls back to first non-empty",
			field:  normtag.Label,
			values: []string{"Label B", "Label A"},
			want:   "Label B",
		},
		{
			name:   "all empty",
			field:  normtag.Label,
			values: []string{"", "", ""},
			want:   "",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, test.want, releaseConsensusValue(test.field, tagFilesWith(test.field, test.values...)))
		})
	}
}

func TestReleaseConsensusTagsCompilation(t *testing.T) {
	t.Parallel()

	var tagFiles []map[string][]string
	for i, artist := range []string{"Artist A", "Artist B", "Artist A"} {
		tagFile := map[string][]string{}
		normtag.Set(tagFile, normtag.Album, "Compilation")
		normtag.Set(tagFile, normtag.AlbumArtist, "Various Artists")
		normtag.Set(tagFile, normtag.Artist, artist)
		normtag.Set(tagFile, normtag.Title, fmt.Sprintf("Track %d", i+1))
		tagFiles = append(tagFiles, tagFile)
	}

	consensus := releaseConsensusTags(tagFiles)
	assert.Equal(t, "Compilation", normtag.Get(consensus, normtag.Album))
	assert.Equal(t, "Various Artists", normtag.Get(consensus, normtag.AlbumArtist))
	assert.Equal(t, "Artist A", normtag.Get(consensus, normtag.Artist))
}

func testReleaseForDiff(title string, trackArtists ...string) *musicbrainz.Release {
	var release musicbrainz.Release
	release.ID = "release-id"
	release.Title = title
	release.Barcode = "1234567890123"
	release.Artists = []musicbrainz.ArtistCredit{
		{Artist: musicbrainz.Artist{ID: "artist-id", Name: "Album Artist"}},
	}
	release.LabelInfo = []musicbrainz.LabelInfo{
		{
			Label:         musicbrainz.Label{Name: "Right Label"},
			CatalogNumber: "CAT 1",
		},
	}
	release.Media = []musicbrainz.Media{{Format: "CD", Position: 1, TrackCount: len(trackArtists)}}
	for i, artist := range trackArtists {
		var track musicbrainz.Track
		track.ID = fmt.Sprintf("track-%d", i+1)
		track.Position = i + 1
		track.Title = fmt.Sprintf("Track %d", i+1)
		track.Artists = []musicbrainz.ArtistCredit{
			{Artist: musicbrainz.Artist{ID: fmt.Sprintf("track-artist-%d", i+1), Name: artist}},
		}
		release.Media[0].Tracks = append(release.Media[0].Tracks, track)
	}
	return &release
}

func testReleaseDiffTagFile(album, albumArtist, label, catalogueNum, barcode, mediaFormat, artist, title string) map[string][]string {
	tagFile := map[string][]string{}
	normtag.Set(tagFile, normtag.Album, album)
	normtag.Set(tagFile, normtag.AlbumArtist, albumArtist)
	normtag.Set(tagFile, normtag.Label, label)
	normtag.Set(tagFile, normtag.CatalogueNum, catalogueNum)
	normtag.Set(tagFile, normtag.Barcode, barcode)
	normtag.Set(tagFile, normtag.MediaFormat, mediaFormat)
	normtag.Set(tagFile, normtag.Artist, artist)
	normtag.Set(tagFile, normtag.Title, title)
	return tagFile
}

func testReleaseTracks(release *musicbrainz.Release) []musicbrainz.Track {
	trackMedia := musicbrainz.ReleaseTracks(release.Media)
	tracks := make([]musicbrainz.Track, 0, len(trackMedia))
	for _, rt := range trackMedia {
		tracks = append(tracks, rt.Track)
	}
	return tracks
}

func findDiff(t *testing.T, diffs []Diff, field string) Diff {
	t.Helper()
	for _, diff := range diffs {
		if diff.Field == field {
			return diff
		}
	}
	t.Fatalf("no diff for field %q", field)
	return Diff{}
}

func TestDiffReleaseConsensusReleaseTags(t *testing.T) {
	t.Parallel()

	release := testReleaseForDiff("13 CDs", "Album Artist", "Album Artist", "Album Artist", "Album Artist")

	tagFiles := []map[string][]string{
		testReleaseDiffTagFile("13 CDs (disc 5)", "Wrong Artist", "Wrong Label", "WRONG", "0000000000000", "Vinyl", "Album Artist", "Track 1"),
		testReleaseDiffTagFile("13 CDs", "Album Artist", "Right Label", "CAT 1", "1234567890123", "CD", "Album Artist", "Track 2"),
		testReleaseDiffTagFile("13 CDs", "Album Artist", "Right Label", "CAT 1", "1234567890123", "CD", "Album Artist", "Track 3"),
		testReleaseDiffTagFile("13 CDs", "Album Artist", "Right Label", "CAT 1", "1234567890123", "CD", "Album Artist", "Track 4"),
	}

	score, diffs := DiffRelease(nil, release, testReleaseTracks(release), tagFiles)
	assert.InDelta(t, 100.0, score, 0.01)
	for _, field := range []string{"release", "artist", "label", "catalogue num", "barcode", "media format"} {
		assert.True(t, findDiff(t, diffs, field).Equal, "field %q should match", field)
	}
}

func TestDiffReleaseCompilation(t *testing.T) {
	t.Parallel()

	release := testReleaseForDiff("Now That's What I Call Music", "Artist A", "Artist B", "Artist A")
	var tagFiles []map[string][]string
	for i, artist := range []string{"Artist A", "Artist B", "Artist A"} {
		tagFiles = append(tagFiles, testReleaseDiffTagFile(
			release.Title, "Album Artist", "Right Label", "CAT 1", "1234567890123", "CD",
			artist, fmt.Sprintf("Track %d", i+1),
		))
	}

	score, diffs := DiffRelease(nil, release, testReleaseTracks(release), tagFiles)
	assert.InDelta(t, 100.0, score, 0.01)
	assert.True(t, findDiff(t, diffs, "release").Equal)
	assert.True(t, findDiff(t, diffs, "artist").Equal)
	for i := range 3 {
		assert.True(t, findDiff(t, diffs, fmt.Sprintf("track %d", i+1)).Equal)
	}
}

func TestProcessDirUsesConsensusReleaseTagsForQuery(t *testing.T) {
	t.Parallel()

	const (
		releaseID      = "00000000-0000-0000-0000-000000000001"
		releaseGroupID = "00000000-0000-0000-0000-000000000002"
		artistID       = "00000000-0000-0000-0000-000000000003"
	)

	trackTags := []struct {
		file        string
		album       string
		albumArtist string
		label       string
		catalogue   string
		barcode     string
	}{
		{"01.flac", "13 CDs (disc 5)", "Wrong Artist", "Wrong Label", "WRONG", "0000000000000"},
		{"02.flac", "13 CDs", "Album Artist", "Right Label", "CAT 1", "1234567890123"},
		{"03.flac", "13 CDs", "Album Artist", "Right Label", "CAT 1", "1234567890123"},
		{"04.flac", "13 CDs", "Album Artist", "Right Label", "CAT 1", "1234567890123"},
	}

	srcDir := t.TempDir()
	flacData, err := os.ReadFile("tags/testdata/empty.flac")
	require.NoError(t, err)
	for i, tt := range trackTags {
		path := filepath.Join(srcDir, tt.file)
		require.NoError(t, os.WriteFile(path, flacData, 0o644))

		tagMap := map[string][]string{}
		normtag.Set(tagMap, normtag.MusicBrainzReleaseID, releaseID)
		normtag.Set(tagMap, normtag.MusicBrainzReleaseGroupID, releaseGroupID)
		normtag.Set(tagMap, normtag.MusicBrainzArtistID, artistID)
		normtag.Set(tagMap, normtag.Album, tt.album)
		normtag.Set(tagMap, normtag.AlbumArtist, tt.albumArtist)
		normtag.Set(tagMap, normtag.Label, tt.label)
		normtag.Set(tagMap, normtag.CatalogueNum, tt.catalogue)
		normtag.Set(tagMap, normtag.Barcode, tt.barcode)
		normtag.Set(tagMap, normtag.MediaFormat, "CD")
		normtag.Set(tagMap, normtag.Artist, "Album Artist")
		normtag.Set(tagMap, normtag.Title, fmt.Sprintf("Track %d", i+1))
		normtag.Set(tagMap, normtag.TrackNumber, strconv.Itoa(i+1))
		normtag.Set(tagMap, normtag.DiscNumber, "1")
		require.NoError(t, tags.WriteTags(path, tagMap, 0))
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/release/"+releaseID {
			http.NotFound(w, r)
			return
		}

		credits := []map[string]any{
			{"name": "Album Artist", "artist": map[string]any{"id": artistID, "name": "Album Artist"}},
		}
		tracks := make([]map[string]any, 0, len(trackTags))
		for i := range trackTags {
			tracks = append(tracks, map[string]any{
				"id":            fmt.Sprintf("track-%d", i+1),
				"position":      i + 1,
				"number":        strconv.Itoa(i + 1),
				"title":         fmt.Sprintf("Track %d", i+1),
				"artist-credit": credits,
				"recording": map[string]any{
					"id":            fmt.Sprintf("recording-%d", i+1),
					"title":         fmt.Sprintf("Track %d", i+1),
					"artist-credit": credits,
				},
			})
		}

		resp := map[string]any{
			"id":            releaseID,
			"title":         "13 CDs",
			"artist-credit": credits,
			"barcode":       "1234567890123",
			"label-info": []map[string]any{
				{"label": map[string]any{"name": "Right Label"}, "catalog-number": "CAT 1"},
			},
			"release-group": map[string]any{"id": releaseGroupID, "title": "13 CDs"},
			"media": []map[string]any{
				{
					"format":      "CD",
					"position":    1,
					"track-count": len(tracks),
					"tracks":      tracks,
				},
			},
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer server.Close()

	var pathFormat pathformat.Format
	require.NoError(t, pathFormat.Parse("albums/{{ .Release.Title | safepath }}/{{ .Track.Position }}{{ .Ext }}"))

	cfg := &Config{
		MusicBrainzClient: musicbrainz.MBClient{
			BaseURL:    server.URL,
			HTTPClient: server.Client(),
			Limiter:    rate.NewLimiter(rate.Inf, 1),
		},
		PathFormat: pathFormat,
		MinScore:   101,
	}

	res, err := ProcessDir(context.Background(), cfg, NewMove(true), srcDir, HighScore, "")
	require.ErrorIs(t, err, ErrScoreTooLow)
	require.NotNil(t, res)

	assert.Equal(t, "13 CDs", res.Query.Release)
	assert.Equal(t, "Album Artist", res.Query.Artist)
	assert.Equal(t, releaseID, res.Query.MBReleaseID)
	assert.Equal(t, artistID, res.Query.MBArtistID)
	assert.Equal(t, releaseGroupID, res.Query.MBReleaseGroupID)
	assert.Equal(t, "CD", res.Query.Format)
	assert.Equal(t, "Right Label", res.Query.Label)
	assert.Equal(t, "CAT 1", res.Query.CatalogueNum)
	assert.Equal(t, "1234567890123", res.Query.Barcode)
	assert.Equal(t, 4, res.Query.NumTracks)
	for _, field := range []string{"release", "artist", "label", "catalogue num", "barcode", "media format"} {
		assert.True(t, findDiff(t, res.Diff, field).Equal, "field %q should match", field)
	}
}

func TestArtistCreditKey(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		local string
		names []string
		equal bool
	}{
		{
			name:  "order, slashes and commas",
			local: "Takashi Mizutani / Arthur Doyle / Sabu Toyozumi",
			names: []string{"Arthur Doyle", "Takashi Mizutani", "Sabu Toyozumi"},
			equal: true,
		},
		{
			name:  "w/ and commas",
			local: "Arthur Doyle W/ Takashi Mizutani, Sabu Toyozumi",
			names: []string{"Arthur Doyle", "Takashi Mizutani", "Sabu Toyozumi"},
			equal: true,
		},
		{
			name:  "feat and ampersand",
			local: "Artist & Guest",
			names: []string{"Artist feat. Guest"},
			equal: true,
		},
		{
			name:  "comma in single artist name",
			local: "Earth, Wind & Fire",
			names: []string{"Earth, Wind & Fire"},
			equal: true,
		},
		{
			name:  "different name with comma",
			local: "Earth, Wind & Fire",
			names: []string{"Earth, Wind & Water"},
			equal: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			localKey := artistCreditKeyFromString(tt.local)
			mbKey := artistCreditKeyFromNames(tt.names)
			if tt.equal {
				assert.Equal(t, mbKey, localKey)
			} else {
				assert.NotEqual(t, mbKey, localKey)
			}
		})
	}
}

func testCredit(name, joinPhrase string) musicbrainz.ArtistCredit {
	return musicbrainz.ArtistCredit{
		Name:       name,
		JoinPhrase: joinPhrase,
		Artist:     musicbrainz.Artist{Name: name},
	}
}

func testCreditsFromNames(names []string) []musicbrainz.ArtistCredit {
	credits := make([]musicbrainz.ArtistCredit, 0, len(names))
	for i, name := range names {
		joinPhrase := ""
		if i < len(names)-1 {
			joinPhrase = ", "
		}
		credits = append(credits, testCredit(name, joinPhrase))
	}
	return credits
}

func testReleaseTags(albumArtist, trackArtist string, releaseArtists, trackArtists []musicbrainz.ArtistCredit) (*musicbrainz.Release, []musicbrainz.Track, []map[string][]string) {
	release := &musicbrainz.Release{
		Title:   "Release",
		Artists: releaseArtists,
		LabelInfo: []musicbrainz.LabelInfo{{
			Label:         musicbrainz.Label{Name: "Label"},
			CatalogNumber: "CAT",
		}},
		Media: []musicbrainz.Media{{Format: "CD"}},
	}
	tracks := []musicbrainz.Track{{Title: "Track", Artists: trackArtists}}
	tagFiles := []map[string][]string{{
		normtag.Album:        {"Release"},
		normtag.AlbumArtist:  {albumArtist},
		normtag.Label:        {"Label"},
		normtag.CatalogueNum: {"CAT"},
		normtag.MediaFormat:  {"CD"},
		normtag.Artist:       {trackArtist},
		normtag.Title:        {"Track"},
	}}
	return release, tracks, tagFiles
}

func TestDiffReleaseArtistCreditNormalisation(t *testing.T) {
	t.Parallel()

	const localCredit = "Takashi Mizutani / Arthur Doyle / Sabu Toyozumi"
	mbCredits := []musicbrainz.ArtistCredit{
		testCredit("Arthur Doyle", " W/ "),
		testCredit("Takashi Mizutani", ", "),
		testCredit("Sabu Toyozumi", ""),
	}
	release, tracks, tagFiles := testReleaseTags(localCredit, localCredit, mbCredits, mbCredits)

	score, diffs := DiffRelease(nil, release, tracks, tagFiles)
	assert.InDelta(t, 100.0, score, 0)

	var artistDiff, trackDiff *Diff
	for i := range diffs {
		switch diffs[i].Field {
		case "artist":
			artistDiff = &diffs[i]
		case "track 1":
			trackDiff = &diffs[i]
		}
	}
	require.NotNil(t, artistDiff)
	require.NotNil(t, trackDiff)
	assert.False(t, artistDiff.Equal, "raw artist strings differ, display diff should stay textual")
	assert.False(t, trackDiff.Equal, "raw track strings differ, display diff should stay textual")
	assert.NotEmpty(t, artistDiff.Before)
	assert.NotEmpty(t, artistDiff.After)
}

func TestDiffReleaseArtistCreditDifferencesPenalise(t *testing.T) {
	t.Parallel()

	const localCredit = "Takashi Mizutani / Arthur Doyle / Sabu Toyozumi"

	tests := []struct {
		name     string
		mbNames  []string
		maxScore float64
	}{
		{
			name:     "different artist name",
			mbNames:  []string{"Arthur Doyle", "Takashi Mizutani", "Miles Davis"},
			maxScore: 90,
		},
		{
			name:     "missing artist",
			mbNames:  []string{"Arthur Doyle", "Takashi Mizutani"},
			maxScore: 90,
		},
		{
			name:     "extra artist",
			mbNames:  []string{"Arthur Doyle", "Takashi Mizutani", "Sabu Toyozumi", "John Zorn"},
			maxScore: 95,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			mbCredits := testCreditsFromNames(tt.mbNames)
			albumArtist := musicbrainz.ArtistsString(mbCredits)
			release, tracks, tagFiles := testReleaseTags(albumArtist, localCredit, mbCredits, mbCredits)
			score, _ := DiffRelease(nil, release, tracks, tagFiles)
			assert.Less(t, score, tt.maxScore)
			assert.Less(t, score, 100.0)
		})
	}
}
