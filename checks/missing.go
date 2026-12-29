package checks

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"go.senan.xyz/wrtag/musicbrainz"
)

const NameMissing = "missing"

// MissingCheck reports MusicBrainz release tracks that are absent from a
// release directory, identified by the release's stored MUSICBRAINZ_ALBUMID.
// Releases without a release ID are skipped.
type MissingCheck struct {
	releases ReleaseGetter
}

// NewMissingCheck returns a missing-tracks check.
func NewMissingCheck(releases ReleaseGetter) *MissingCheck {
	return &MissingCheck{releases: cachedReleaseGetter(releases)}
}

func (c *MissingCheck) Name() string { return NameMissing }

func (c *MissingCheck) Check(ctx context.Context, subject Subject) ([]Finding, error) {
	if c.releases == nil {
		return nil, errors.New("no release getter configured")
	}
	if len(subject.Tracks) == 0 {
		return nil, nil
	}

	mbids := subjectReleaseIDs(subject)
	if len(mbids) == 0 {
		return nil, nil
	}
	if len(mbids) > 1 {
		return []Finding{{
			Check:    c.Name(),
			Severity: SeverityError,
			Path:     subject.Dir,
			Message:  fmt.Sprintf("inconsistent musicbrainz release ids: %s", strings.Join(mbids, ", ")),
			Data:     map[string]any{"musicbrainz_albumids": mbids},
		}}, nil
	}
	mbid := mbids[0]

	release, err := c.releases.GetRelease(ctx, mbid)
	if err != nil {
		return []Finding{{
			Check:    c.Name(),
			Severity: SeverityError,
			Path:     subject.Dir,
			Message:  fmt.Sprintf("fetch release %s: %v", mbid, err),
			Data:     map[string]any{"musicbrainz_albumid": mbid},
		}}, nil
	}

	releaseTracks := musicbrainz.ReleaseTracks(release.Media)
	_, used := matchReleaseTracks(subject.Tracks, releaseTracks)

	var findings []Finding
	for i, rt := range releaseTracks {
		if used[i] {
			continue
		}
		findings = append(findings, missingTrackFinding(subject.Dir, mbid, rt))
	}
	return findings, nil
}

func missingTrackFinding(dir, mbid string, rt musicbrainz.ReleaseTrack) Finding {
	title := rt.Track.Title
	if title == "" {
		title = "(untitled)"
	}
	return Finding{
		Check:    NameMissing,
		Severity: SeverityWarning,
		Path:     dir,
		Message:  fmt.Sprintf("missing track: disc %d, track %d: %s", rt.Media.Position, rt.Track.Position, title),
		Data: map[string]any{
			"musicbrainz_albumid": mbid,
			"release_track_id":    rt.Track.ID,
			"recording_id":        rt.Track.Recording.ID,
			"disc":                rt.Media.Position,
			"track":               rt.Track.Position,
			"title":               rt.Track.Title,
		},
	}
}
