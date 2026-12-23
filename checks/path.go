package checks

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"go.senan.xyz/natcmp"
	"go.senan.xyz/wrtag/fileutil"
	"go.senan.xyz/wrtag/musicbrainz"
	"go.senan.xyz/wrtag/pathformat"
	"go.senan.xyz/wrtag/tags"
	"go.senan.xyz/wrtag/tags/normtag"
)

const NamePath = "path"

// ReleaseGetter fetches a MusicBrainz release by ID.
type ReleaseGetter interface {
	GetRelease(ctx context.Context, mbid string) (*musicbrainz.Release, error)
}

type releaseCall struct {
	done    chan struct{}
	release *musicbrainz.Release
	err     error
}

// PathCheck reports files that do not match the expected path-format path.
//
// PathCheck is safe for concurrent use from checks.Run workers. Successful
// release lookups are cached; concurrent lookups for the same release share one
// in-flight call, and errors are shared with current waiters without being
// cached permanently.
type PathCheck struct {
	pathFormat *pathformat.Format
	releases   ReleaseGetter

	mu       sync.Mutex
	cache    map[string]*musicbrainz.Release
	inflight map[string]*releaseCall
}

// NewPathCheck returns a path-format check.
func NewPathCheck(pathFormat *pathformat.Format, releases ReleaseGetter) *PathCheck {
	return &PathCheck{
		pathFormat: pathFormat,
		releases:   releases,
		cache:      map[string]*musicbrainz.Release{},
		inflight:   map[string]*releaseCall{},
	}
}

func (c *PathCheck) Name() string { return NamePath }

func (c *PathCheck) Check(ctx context.Context, subject Subject) ([]Finding, error) {
	if c.pathFormat == nil || c.pathFormat.Root() == "" {
		return nil, errors.New("no path format configured")
	}
	if c.releases == nil {
		return nil, errors.New("no release getter configured")
	}
	if len(subject.Tracks) == 0 {
		return nil, nil
	}

	var mbids []string
	for _, track := range subject.Tracks {
		if mbid := normtag.Get(track.Tags, normtag.MusicBrainzReleaseID); mbid != "" {
			mbids = append(mbids, mbid)
		}
	}
	if len(mbids) == 0 {
		return nil, nil
	}
	slices.Sort(mbids)
	mbids = slices.Compact(mbids)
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

	release, err := c.getRelease(ctx, mbid)
	if err != nil {
		return []Finding{{
			Check:    c.Name(),
			Severity: SeverityError,
			Path:     subject.Dir,
			Message:  fmt.Sprintf("fetch release %s: %v", mbid, err),
			Data:     map[string]any{"musicbrainz_albumid": mbid},
		}}, nil
	}

	releases := musicbrainz.ReleaseTracks(release.Media)
	tracks := slices.Clone(subject.Tracks)
	slices.SortFunc(tracks, func(a, b Track) int {
		return tags.CompareTracks(a.Path, a.Tags, b.Path, b.Tags)
	})

	if len(tracks) != len(releases) {
		return []Finding{{
			Check:    c.Name(),
			Severity: SeverityWarning,
			Path:     subject.Dir,
			Message:  fmt.Sprintf("track count mismatch: %d local files, %d release tracks", len(tracks), len(releases)),
			Data: map[string]any{
				"local_tracks":   len(tracks),
				"release_tracks": len(releases),
			},
		}}, nil
	}

	origDestDir, destDir, err := c.pathFormat.DestDir(release)
	if err != nil {
		return nil, fmt.Errorf("gen dest dir: %w", err)
	}

	aligned := alignPathTracks(tracks, releases)

	var findings []Finding
	for i, track := range tracks {
		rt := aligned[i]
		expected, err := c.pathFormat.DestPath(
			*release, rt.Media, rt.Track,
			strings.ToLower(filepath.Ext(track.Path)), origDestDir, destDir,
		)
		if err != nil {
			return nil, fmt.Errorf("execute path format: %w", err)
		}

		actual := filepath.Clean(track.Path)
		// resolve symlinks on both sides so a symlinked library root or path
		// format root does not produce a false mismatch, matching ProcessDir.
		if fileutil.ResolveSymlinks(expected) == fileutil.ResolveSymlinks(actual) {
			continue
		}
		findings = append(findings, Finding{
			Check:    c.Name(),
			Severity: SeverityError,
			Path:     actual,
			Message:  fmt.Sprintf("expected path %q", expected),
			Data:     map[string]any{"expected": expected, "actual": actual},
		})
	}
	return findings, nil
}

func (c *PathCheck) getRelease(ctx context.Context, mbid string) (*musicbrainz.Release, error) {
	c.mu.Lock()
	if release, ok := c.cache[mbid]; ok {
		c.mu.Unlock()
		return release, nil
	}
	if call, ok := c.inflight[mbid]; ok {
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-call.done:
			return call.release, call.err
		}
	}
	if c.inflight == nil {
		c.inflight = map[string]*releaseCall{}
	}
	call := &releaseCall{done: make(chan struct{})}
	c.inflight[mbid] = call
	c.mu.Unlock()

	release, err := c.releases.GetRelease(ctx, mbid)

	c.mu.Lock()
	call.release, call.err = release, err
	if err == nil {
		if c.cache == nil {
			c.cache = map[string]*musicbrainz.Release{}
		}
		c.cache[mbid] = release
	}
	delete(c.inflight, mbid)
	close(call.done)
	c.mu.Unlock()
	return release, err
}

// alignPathTracks pairs sorted local tracks with release tracks in playback
// order. Stable identifiers and disc/track position tags are preferred so
// multi-disc releases do not false-positive when MusicBrainz media or track
// ordering differs from local tag ordering; remaining tracks fall back to
// natural path order.
func alignPathTracks(tracks []Track, releases []musicbrainz.ReleaseTrack) []musicbrainz.ReleaseTrack {
	matched := make([]int, len(tracks))
	for i := range matched {
		matched[i] = -1
	}
	used := make([]bool, len(releases))

	assign := func(i int, match func(musicbrainz.ReleaseTrack) bool) bool {
		if matched[i] >= 0 {
			return true
		}
		j := uniqueUnusedRelease(releases, used, match)
		if j < 0 {
			return false
		}
		matched[i] = j
		used[j] = true
		return true
	}

	for i, track := range tracks {
		if id := normtag.Get(track.Tags, normtag.MusicBrainzTrackID); id != "" {
			assign(i, func(rt musicbrainz.ReleaseTrack) bool { return rt.Track.ID == id })
		}
	}
	for i, track := range tracks {
		if matched[i] >= 0 {
			continue
		}
		if id := normtag.Get(track.Tags, normtag.MusicBrainzRecordingID); id != "" {
			assign(i, func(rt musicbrainz.ReleaseTrack) bool { return rt.Track.Recording.ID == id })
		}
	}
	for i, track := range tracks {
		if matched[i] >= 0 {
			continue
		}
		trackNo, ok := parseTagPosition(normtag.Get(track.Tags, normtag.TrackNumber))
		if !ok {
			continue
		}
		if discNo, ok := parseTagPosition(normtag.Get(track.Tags, normtag.DiscNumber)); ok {
			assign(i, func(rt musicbrainz.ReleaseTrack) bool {
				return rt.Media.Position == discNo && rt.Track.Position == trackNo
			})
			continue
		}
		assign(i, func(rt musicbrainz.ReleaseTrack) bool { return rt.Track.Position == trackNo })
	}
	for i, track := range tracks {
		if matched[i] >= 0 {
			continue
		}
		title := normtag.Get(track.Tags, normtag.Title)
		if title != "" {
			assign(i, func(rt musicbrainz.ReleaseTrack) bool { return rt.Track.Title == title })
		}
	}

	// Pair anything still unmatched in natural path order with the remaining
	// release tracks in playback order.
	var remainingLocal []int
	for i := range tracks {
		if matched[i] < 0 {
			remainingLocal = append(remainingLocal, i)
		}
	}
	slices.SortFunc(remainingLocal, func(a, b int) int {
		return natcmp.Compare(tracks[a].Path, tracks[b].Path)
	})
	var remainingRelease []int
	for j := range releases {
		if !used[j] {
			remainingRelease = append(remainingRelease, j)
		}
	}
	for k, i := range remainingLocal {
		if k >= len(remainingRelease) {
			break
		}
		matched[i] = remainingRelease[k]
		used[remainingRelease[k]] = true
	}

	aligned := make([]musicbrainz.ReleaseTrack, len(tracks))
	for i, j := range matched {
		if j >= 0 {
			aligned[i] = releases[j]
		}
	}
	return aligned
}

func uniqueUnusedRelease(releases []musicbrainz.ReleaseTrack, used []bool, match func(musicbrainz.ReleaseTrack) bool) int {
	found := -1
	for j, rt := range releases {
		if used[j] || !match(rt) {
			continue
		}
		if found >= 0 {
			return -1
		}
		found = j
	}
	return found
}

func parseTagPosition(value string) (int, bool) {
	value = strings.TrimSpace(value)
	value, _, _ = strings.Cut(value, "/")
	n, err := strconv.Atoi(strings.TrimSpace(value))
	return n, err == nil
}
