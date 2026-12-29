package checks

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"go.senan.xyz/wrtag/library"
	"go.senan.xyz/wrtag/tags/normtag"
)

const NameDuplicates = "duplicates"

// DuplicatesCheckConfig configures a duplicates check.
type DuplicatesCheckConfig struct {
	// Album groups release directories by MUSICBRAINZ_ALBUMID instead of
	// grouping tracks by MUSICBRAINZ_ALBUMID and MUSICBRAINZ_TRACKID.
	Album bool
}

// DuplicatesCheck finds tracks or albums that appear in more than one path
// across the library.
//
// DuplicatesCheck is a LibraryCheck. It is immutable after construction and
// safe for concurrent use with other checks.
type DuplicatesCheck struct {
	album bool
}

// NewDuplicatesCheck returns a duplicates check.
func NewDuplicatesCheck(cfg DuplicatesCheckConfig) *DuplicatesCheck {
	return &DuplicatesCheck{album: cfg.Album}
}

func (c *DuplicatesCheck) Name() string { return NameDuplicates }

// CheckLibrary scans every release directory once and reports duplicate track
// groups, or duplicate album directories when configured. Per-release scan and
// read errors are reported as read findings without stopping the remaining
// directories.
func (c *DuplicatesCheck) CheckLibrary(ctx context.Context, releaseDirs []string) ([]Finding, error) {
	releases, findings, err := scanDuplicateReleases(ctx, releaseDirs)
	if err != nil {
		return nil, err
	}
	if c.album {
		findings = append(findings, duplicateAlbumFindings(releases)...)
	} else {
		findings = append(findings, duplicateTrackFindings(releases)...)
	}
	SortFindings(findings)
	return findings, nil
}

type duplicateRelease struct {
	dir    string
	tracks []library.Track
}

func scanDuplicateReleases(ctx context.Context, releaseDirs []string) ([]duplicateRelease, []Finding, error) {
	releases := make([]duplicateRelease, 0, len(releaseDirs))
	var findings []Finding
	for _, dir := range releaseDirs {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		rel, err := library.Scan(dir)
		if err != nil {
			findings = append(findings, Finding{
				Check:    NameRead,
				Severity: SeverityError,
				Path:     filepath.Clean(dir),
				Message:  err.Error(),
			})
			continue
		}
		for _, err := range rel.Errors {
			findings = append(findings, Finding{
				Check:    NameRead,
				Severity: SeverityError,
				Path:     rel.Dir,
				Message:  err.Error(),
			})
		}
		releases = append(releases, duplicateRelease{dir: rel.Dir, tracks: rel.Tracks})
	}
	return releases, findings, nil
}

type duplicateTrackKey struct {
	releaseID   string
	recordingID string
}

func duplicateTrackFindings(releases []duplicateRelease) []Finding {
	groups := map[duplicateTrackKey]map[string]struct{}{}
	for _, rel := range releases {
		for _, track := range rel.tracks {
			releaseID := normtag.Get(track.Tags, normtag.MusicBrainzReleaseID)
			recordingID := normtag.Get(track.Tags, normtag.MusicBrainzRecordingID)
			if releaseID == "" || recordingID == "" {
				continue
			}
			key := duplicateTrackKey{releaseID: releaseID, recordingID: recordingID}
			if groups[key] == nil {
				groups[key] = map[string]struct{}{}
			}
			groups[key][filepath.Clean(track.Path)] = struct{}{}
		}
	}

	var findings []Finding
	for key, pathSet := range groups {
		if len(pathSet) < 2 {
			continue
		}
		paths := sortedSetKeys(pathSet)
		findings = append(findings, Finding{
			Check:    NameDuplicates,
			Severity: SeverityWarning,
			Path:     paths[0],
			Message:  fmt.Sprintf("duplicate track: %d copies: %s", len(paths), strings.Join(paths, ", ")),
			Data: map[string]any{
				"keys": map[string]string{
					normtag.MusicBrainzReleaseID:   key.releaseID,
					normtag.MusicBrainzRecordingID: key.recordingID,
				},
				"paths": paths,
				"count": len(paths),
			},
		})
	}
	return findings
}

type duplicateAlbumGroup struct {
	dirs  map[string]struct{}
	paths map[string]struct{}
}

func duplicateAlbumFindings(releases []duplicateRelease) []Finding {
	groups := map[string]*duplicateAlbumGroup{}
	for _, rel := range releases {
		albumID := releaseAlbumID(rel.tracks)
		if albumID == "" {
			continue
		}
		group := groups[albumID]
		if group == nil {
			group = &duplicateAlbumGroup{
				dirs:  map[string]struct{}{},
				paths: map[string]struct{}{},
			}
			groups[albumID] = group
		}
		group.dirs[filepath.Clean(rel.dir)] = struct{}{}
		for _, track := range rel.tracks {
			group.paths[filepath.Clean(track.Path)] = struct{}{}
		}
	}

	var findings []Finding
	for albumID, group := range groups {
		if len(group.dirs) < 2 {
			continue
		}
		dirs := sortedSetKeys(group.dirs)
		paths := sortedSetKeys(group.paths)
		findings = append(findings, Finding{
			Check:    NameDuplicates,
			Severity: SeverityWarning,
			Path:     dirs[0],
			Message:  fmt.Sprintf("duplicate album: %d copies: %s", len(dirs), strings.Join(dirs, ", ")),
			Data: map[string]any{
				"keys": map[string]string{
					normtag.MusicBrainzReleaseID: albumID,
				},
				"dirs":  dirs,
				"paths": paths,
				"count": len(dirs),
			},
		})
	}
	return findings
}

func releaseAlbumID(tracks []library.Track) string {
	for _, track := range tracks {
		if id := normtag.Get(track.Tags, normtag.MusicBrainzReleaseID); id != "" {
			return id
		}
	}
	return ""
}

func sortedSetKeys(set map[string]struct{}) []string {
	keys := make([]string, 0, len(set))
	for key := range set {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}
