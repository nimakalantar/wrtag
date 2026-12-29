package checks_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.senan.xyz/wrtag/checks"
	"go.senan.xyz/wrtag/musicbrainz"
	"go.senan.xyz/wrtag/tags/normtag"
)

func makeMissingRelease(mbid string, tracks ...musicbrainz.Track) *musicbrainz.Release {
	release := &musicbrainz.Release{ID: mbid, Title: "Album"}
	media := musicbrainz.Media{Format: "CD", Position: 1}
	for i := range tracks {
		t := tracks[i]
		if t.Position == 0 {
			t.Position = i + 1
		}
		media.Tracks = append(media.Tracks, t)
	}
	release.Media = []musicbrainz.Media{media}
	return release
}

func TestMissingCheckCompleteRelease(t *testing.T) {
	t.Parallel()

	const mbid = "66666666-6666-6666-6666-666666666666"
	releases := &fakeReleaseGetter{releases: map[string]*musicbrainz.Release{
		mbid: makeMissingRelease(mbid,
			musicbrainz.Track{ID: "track-1", Position: 1, Title: "One"},
			musicbrainz.Track{ID: "track-2", Position: 2, Title: "Two"},
		),
	}}
	check := checks.NewMissingCheck(releases)
	assert.Equal(t, "missing", check.Name())

	subject := checks.Subject{
		Dir: "/music/release",
		Tracks: []checks.Track{
			{Path: "/music/release/01 One.flac", Tags: map[string][]string{
				normtag.MusicBrainzReleaseID: {mbid},
				normtag.Title:                {"One"},
				normtag.TrackNumber:          {"1"},
			}},
			{Path: "/music/release/02 Two.flac", Tags: map[string][]string{
				normtag.MusicBrainzReleaseID: {mbid},
				normtag.Title:                {"Two"},
				normtag.TrackNumber:          {"2"},
			}},
		},
	}
	findings, err := check.Check(context.Background(), subject)
	require.NoError(t, err)
	assert.Empty(t, findings)
	assert.Equal(t, 1, releases.callCount(mbid))
}

func TestMissingCheckMissingTrack(t *testing.T) {
	t.Parallel()

	const mbid = "77777777-7777-7777-7777-777777777777"
	releases := &fakeReleaseGetter{releases: map[string]*musicbrainz.Release{
		mbid: makeMissingRelease(mbid,
			musicbrainz.Track{ID: "track-1", Position: 1, Title: "One"},
			musicbrainz.Track{ID: "track-2", Position: 2, Title: "Two"},
			musicbrainz.Track{ID: "track-3", Position: 3, Title: "Three"},
		),
	}}
	check := checks.NewMissingCheck(releases)

	subject := checks.Subject{
		Dir: "/music/release",
		Tracks: []checks.Track{
			{Path: "/music/release/01 One.flac", Tags: map[string][]string{
				normtag.MusicBrainzReleaseID: {mbid},
				normtag.Title:                {"One"},
			}},
			{Path: "/music/release/03 Three.flac", Tags: map[string][]string{
				normtag.MusicBrainzReleaseID: {mbid},
				normtag.Title:                {"Three"},
			}},
		},
	}
	findings, err := check.Check(context.Background(), subject)
	require.NoError(t, err)
	require.Len(t, findings, 1)
	assert.Equal(t, checks.Finding{
		Check:    "missing",
		Severity: checks.SeverityWarning,
		Path:     "/music/release",
		Message:  "missing track: disc 1, track 2: Two",
		Data: map[string]any{
			"musicbrainz_albumid": mbid,
			"release_track_id":    "track-2",
			"recording_id":        "",
			"disc":                1,
			"track":               2,
			"title":               "Two",
		},
	}, findings[0])
}

func TestMissingCheckMatchesRecordingIDAndPositions(t *testing.T) {
	t.Parallel()

	const mbid = "88888888-8888-8888-8888-888888888888"
	release := makeMissingRelease(mbid,
		musicbrainz.Track{ID: "track-1", Position: 1, Title: "One"},
		musicbrainz.Track{ID: "track-2", Position: 2, Title: "Two"},
	)
	release.Media[0].Tracks[0].Recording.ID = "rec-1"
	release.Media[0].Tracks[1].Recording.ID = "rec-2"
	releases := &fakeReleaseGetter{releases: map[string]*musicbrainz.Release{mbid: release}}
	check := checks.NewMissingCheck(releases)

	subject := checks.Subject{
		Dir: "/music/release",
		Tracks: []checks.Track{
			{Path: "/music/release/one.flac", Tags: map[string][]string{
				normtag.MusicBrainzReleaseID:   {mbid},
				normtag.MusicBrainzRecordingID: {"rec-1"},
			}},
			{Path: "/music/release/two.flac", Tags: map[string][]string{
				normtag.MusicBrainzReleaseID: {mbid},
				normtag.TrackNumber:          {"2"},
			}},
		},
	}
	findings, err := check.Check(context.Background(), subject)
	require.NoError(t, err)
	assert.Empty(t, findings)
}

func TestMissingCheckSkipsNoMBIDAndReportsInconsistentMBID(t *testing.T) {
	t.Parallel()

	releases := &fakeReleaseGetter{}
	check := checks.NewMissingCheck(releases)

	findings, err := check.Check(context.Background(), checks.Subject{
		Dir: "/music/no-id",
		Tracks: []checks.Track{{Path: "/music/no-id/01.flac", Tags: map[string][]string{
			normtag.MusicBrainzReleaseID: {""},
		}}},
	})
	require.NoError(t, err)
	assert.Empty(t, findings)
	assert.Zero(t, releases.callCount(""))

	findings, err = check.Check(context.Background(), checks.Subject{
		Dir: "/music/mixed",
		Tracks: []checks.Track{
			{Path: "/music/mixed/01.flac", Tags: map[string][]string{normtag.MusicBrainzReleaseID: {"rel-1"}}},
			{Path: "/music/mixed/02.flac", Tags: map[string][]string{normtag.MusicBrainzReleaseID: {"rel-2"}}},
		},
	})
	require.NoError(t, err)
	require.Len(t, findings, 1)
	assert.Equal(t, checks.SeverityError, findings[0].Severity)
	assert.Contains(t, findings[0].Message, "inconsistent musicbrainz release ids")
	assert.Zero(t, releases.callCount("rel-1"))
}

func TestMissingCheckFetchError(t *testing.T) {
	t.Parallel()

	const mbid = "99999999-9999-9999-9999-999999999999"
	releases := &fakeReleaseGetter{err: errors.New("network down")}
	check := checks.NewMissingCheck(releases)

	findings, err := check.Check(context.Background(), checks.Subject{
		Dir: "/music/release",
		Tracks: []checks.Track{{Path: "/music/release/01.flac", Tags: map[string][]string{
			normtag.MusicBrainzReleaseID: {mbid},
		}}},
	})
	require.NoError(t, err)
	require.Len(t, findings, 1)
	assert.Equal(t, checks.SeverityError, findings[0].Severity)
	assert.Contains(t, findings[0].Message, "fetch release "+mbid)
	assert.Contains(t, findings[0].Message, "network down")
}

func TestMissingCheckRequiresReleaseGetter(t *testing.T) {
	t.Parallel()
	check := checks.NewMissingCheck(nil)
	_, err := check.Check(context.Background(), checks.Subject{Tracks: []checks.Track{{}}})
	require.ErrorContains(t, err, "no release getter configured")
}
