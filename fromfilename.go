package wrtag

import (
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.senan.xyz/wrtag/tags/normtag"
)

// fromFilenamePatterns is an ordered list of filename patterns inspired by
// beets' fromfilename plugin. More specific patterns come first: the track -
// artist - title and track artist - title patterns run before track title so a
// numbered filename like "01 - Song One" isn't parsed as an artist, and
// track title runs before artist - title so "01 - Song One" isn't parsed as
// artist "01".
var fromFilenamePatterns = []*regexp.Regexp{
	// track - artist - title [- tag]
	regexp.MustCompile(`(?i)^(?P<track>\d+)\.?\s*-\s*(?P<artist>.+?)\s*-\s*(?P<title>.+?)(\s*-\s*(?P<tag>.*))?$`),
	// track artist - title [- tag]
	regexp.MustCompile(`(?i)^(?P<track>\d+)\.?\s+(?P<artist>.+?)\s+-\s+(?P<title>.+?)(\s+-\s+(?P<tag>.*))?$`),
	// track.total artist - title [- tag]
	regexp.MustCompile(`(?i)^(?P<track>\d+)\.\d+\s+(?P<artist>.+?)\s+-\s+(?P<title>.+?)(?:\s+-\s+(?P<tag>.*))?$`),
	// track.total title
	regexp.MustCompile(`(?i)^(?P<track>\d+)\.\d+\s+(?P<title>.+)$`),
	// track title
	regexp.MustCompile(`(?i)^(?P<track>\d+)\.?[\s_-]+(?P<title>.+)$`),
	// artist - title [- tag]
	regexp.MustCompile(`(?i)^(?P<artist>.+?)\s*-\s*(?P<title>.+?)(\s*-\s*(?P<tag>.*))?$`),
	// title by artist
	regexp.MustCompile(`(?i)^(?P<title>.+) by (?P<artist>.+)$`),
	// track ...
	regexp.MustCompile(`(?i)^(track ?)?(?P<track>\d+).*$`),
	// title
	regexp.MustCompile(`(?i)^(?P<title>.+)$`),
}

// enrichFromFilename fills missing title, artist, and track number tags from
// audio filenames. It only runs when at least one track has no title, applies
// one consistent filename pattern to the whole release, and never overwrites
// existing tags. It only modifies tags in memory; source files are never
// written to.
func enrichFromFilename(pathTags []PathTags) {
	if len(pathTags) == 0 {
		return
	}

	var missingTitle bool
	for _, pt := range pathTags {
		if badTitle(normtag.Get(pt.Tags, normtag.Title)) {
			missingTitle = true
			break
		}
	}
	if !missingTitle {
		return
	}

	names := make([]string, 0, len(pathTags))
	for _, pt := range pathTags {
		base := filepath.Base(pt.Path)
		names = append(names, strings.TrimSuffix(base, filepath.Ext(base)))
	}

	var partial bool
	for i, pattern := range fromFilenamePatterns {
		titleOnly := i == len(fromFilenamePatterns)-1

		matches := filenameMatches(pattern, names)
		if matches == nil {
			if !titleOnly && slices.ContainsFunc(names, pattern.MatchString) {
				partial = true
			}
			continue
		}
		if titleOnly && partial {
			return
		}

		hasName, ok := applyFilenameMatches(pathTags, matches)
		if !ok {
			return
		}
		if titleOnly {
			return
		}
		if hasName {
			return
		}
	}
}

// filenameTrackNumbers extracts a consistent track number from filenames when
// one numbered pattern matches every track. Track numbers must be unique
// within each (disc, directory). Repeated numbers across known discs in one
// directory are allowed, while duplicate numbers involving unknown disc
// numbers stay ambiguous and are rejected. It returns false when filenames
// have no unambiguous numbered pattern.
func filenameTrackNumbers(pathTags []PathTags) (map[string]string, bool) {
	if len(pathTags) == 0 {
		return nil, false
	}
	names := make([]string, len(pathTags))
	for i, pt := range pathTags {
		base := filepath.Base(pt.Path)
		names[i] = strings.TrimSuffix(base, filepath.Ext(base))
	}

	for _, pattern := range fromFilenamePatterns {
		if !slices.Contains(pattern.SubexpNames(), "track") {
			continue
		}
		matches := filenameMatches(pattern, names)
		if matches == nil {
			continue
		}
		tracks := make(map[string]string, len(pathTags))
		type trackKey struct{ disc, dir, num string }
		seen := map[trackKey]struct{}{}
		type dirNumber struct{ dir, num string }
		dirNumberDisc := map[dirNumber]string{}
		valid := true
		for i, m := range matches {
			n, err := strconv.Atoi(m["track"])
			if err != nil || n <= 0 || n > 999 {
				valid = false
				break
			}
			num := strconv.Itoa(n)
			dir := filepath.Dir(pathTags[i].Path)
			disc := normtag.Get(pathTags[i].Tags, normtag.DiscNumber)
			key := trackKey{disc: disc, dir: dir, num: num}
			if _, dup := seen[key]; dup {
				valid = false
				break
			}
			seen[key] = struct{}{}
			dn := dirNumber{dir: dir, num: num}
			if prevDisc, exists := dirNumberDisc[dn]; exists {
				// A duplicate filename number in one directory is only safe
				// when every copy carries a known disc number. Otherwise the
				// missing disc could still belong to the same disc and sort
				// before the known ones.
				if prevDisc == "" || disc == "" {
					valid = false
					break
				}
			} else {
				dirNumberDisc[dn] = disc
			}
			tracks[pathTags[i].Path] = num
		}
		if valid {
			return tracks, true
		}
	}
	return nil, false
}

var discNumberSuffixPattern = regexp.MustCompile(`(?i)^(.+?)\s*\(\s*(?:disc|disk|cd)\s*(\d+)\s*\)\s*$`)

// inferDiscNumbers fills missing disc numbers from album tags of the form
// "<base> (disc N)" (also accepting disk/CD, case-insensitively). It only
// infers when a sibling track in the same release shares the album base or
// already carries a real disc number, so lone tracks and unrelated album
// titles are left alone. Existing disc numbers are never overwritten and
// source files are never modified.
func inferDiscNumbers(pathTags []PathTags) {
	if len(pathTags) < 2 {
		return
	}
	for i := range pathTags {
		if normtag.Get(pathTags[i].Tags, normtag.DiscNumber) != "" {
			continue
		}
		base, disc, ok := parseAlbumDiscSuffix(normtag.Get(pathTags[i].Tags, normtag.Album))
		if !ok {
			continue
		}
		if !hasDiscSiblingEvidence(pathTags, i, base, disc) {
			continue
		}
		setMissingTag(&pathTags[i], normtag.DiscNumber, disc)
	}
}

func parseAlbumDiscSuffix(album string) (base, disc string, ok bool) {
	matches := discNumberSuffixPattern.FindStringSubmatch(album)
	if matches == nil {
		return "", "", false
	}
	base = strings.TrimSpace(matches[1])
	if base == "" {
		return "", "", false
	}
	n, err := strconv.Atoi(matches[2])
	if err != nil || n < 1 || n > 999 {
		return "", "", false
	}
	return base, strconv.Itoa(n), true
}

func hasDiscSiblingEvidence(pathTags []PathTags, index int, base, disc string) bool {
	for j := range pathTags {
		if j == index {
			continue
		}
		if normtag.Get(pathTags[j].Tags, normtag.DiscNumber) != "" {
			return true
		}
		siblingAlbum := strings.TrimSpace(normtag.Get(pathTags[j].Tags, normtag.Album))
		if strings.EqualFold(siblingAlbum, base) {
			return true
		}
		if siblingBase, siblingDisc, ok := parseAlbumDiscSuffix(siblingAlbum); ok &&
			strings.EqualFold(siblingBase, base) && siblingDisc != disc {
			return true
		}
	}
	return false
}

var releaseDirPattern = regexp.MustCompile(`^\((\d{1,4})\)\s+(.+)$`)

// enrichFromPath fills missing release-level tags from the enclosing directory
// layout. It recognises the layout produced by the default path format,
// <AlbumArtist>/(<Year>) <Album>, relative to pathRoot when srcDir is inside
// it, and falls back to the last two path components otherwise. Only missing
// tags are filled and source files are never modified.
func enrichFromPath(srcDir, pathRoot string, pathTags []PathTags) {
	if len(pathTags) == 0 {
		return
	}

	artistDir, albumDir, ok := releasePathDirs(srcDir, pathRoot)
	if !ok {
		return
	}
	matches := releaseDirPattern.FindStringSubmatch(albumDir)
	if matches == nil {
		return
	}

	year, album := matches[1], matches[2]

	for i := range pathTags {
		pt := &pathTags[i]
		if pt.Tags == nil {
			pt.Tags = map[string][]string{}
		}

		setMissingTag(pt, normtag.Album, album)
		setMissingTag(pt, normtag.AlbumArtist, artistDir)
		if !isVariousArtist(artistDir) && !strings.Contains(artistDir, ";") {
			setMissingTag(pt, normtag.Artist, artistDir)
		}
		if len(year) == 4 {
			setMissingTag(pt, normtag.Date, year)
		}
	}
}

func releasePathDirs(srcDir, pathRoot string) (artist, album string, ok bool) {
	dir := filepath.Clean(srcDir)
	var parts []string
	if pathRoot != "" {
		root := filepath.Clean(pathRoot)
		if rel, err := filepath.Rel(root, dir); err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			parts = strings.Split(rel, string(filepath.Separator))
		}
	}
	if len(parts) == 0 {
		album = filepath.Base(dir)
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", "", false
		}
		artist = filepath.Base(parent)
		if parent == filepath.Dir(parent) {
			artist = ""
		}
		return artist, album, true
	}
	album = parts[len(parts)-1]
	if len(parts) >= 2 {
		artist = parts[len(parts)-2]
	}
	return artist, album, true
}

func setMissingTag(pt *PathTags, field, value string) {
	if value == "" || normtag.Get(pt.Tags, field) != "" {
		return
	}
	normtag.Set(pt.Tags, field, value)
}

func isVariousArtist(artist string) bool {
	switch strings.ToLower(strings.TrimSpace(artist)) {
	case "various artists", "v/a", "v_a", "va":
		return true
	default:
		return false
	}
}

func badTitle(title string) bool {
	return title == ""
}

func filenameMatches(pattern *regexp.Regexp, names []string) []map[string]string {
	groupNames := pattern.SubexpNames()
	matches := make([]map[string]string, 0, len(names))
	for _, name := range names {
		sub := pattern.FindStringSubmatch(name)
		if sub == nil {
			return nil
		}
		m := make(map[string]string, len(groupNames))
		for i, groupName := range groupNames {
			if groupName != "" {
				m[groupName] = sub[i]
			}
		}
		if len(m) == 0 {
			return nil
		}
		matches = append(matches, m)
	}
	return matches
}

// applyFilenameMatches applies parsed fields to any missing tags and reports
// whether the pattern yielded a title or artist. It returns ok=false when both
// the artist and title fields vary, meaning the pattern is ambiguous.
func applyFilenameMatches(pathTags []PathTags, matches []map[string]string) (hasName, ok bool) {
	first := matches[0]
	_, hasTrack := first["track"]
	artist, hasArtist := first["artist"]
	title, hasTitle := first["title"]

	var artistValue, titleField string
	switch {
	case hasArtist && hasTitle:
		switch {
		case equalFilenameField(matches, "artist"):
			artistValue = artist
			titleField = "title"
		case equalFilenameField(matches, "title"):
			artistValue = title
			titleField = "artist"
		default:
			return false, false
		}
		hasName = true
	case hasArtist:
		artistValue = artist
		hasName = true
	case hasTitle:
		titleField = "title"
		hasName = true
	}

	for i := range pathTags {
		pt := &pathTags[i]
		if pt.Tags == nil {
			pt.Tags = map[string][]string{}
		}
		if artistValue != "" && normtag.Get(pt.Tags, normtag.Artist) == "" {
			normtag.Set(pt.Tags, normtag.Artist, artistValue)
		}
		if titleField != "" && badTitle(normtag.Get(pt.Tags, normtag.Title)) {
			normtag.Set(pt.Tags, normtag.Title, matches[i][titleField])
		}
		if hasTrack && normtag.Get(pt.Tags, normtag.TrackNumber) == "" {
			if n, err := strconv.Atoi(matches[i]["track"]); err == nil {
				normtag.Set(pt.Tags, normtag.TrackNumber, strconv.Itoa(n))
			}
		}
	}
	return hasName, true
}

// propagateReleaseTags fills missing release-level tag fields from sibling
// tracks when all tracks that already have the field agree on its value. This
// handles releases where only some files carry album/artist/date metadata.
func propagateReleaseTags(pathTags []PathTags) {
	if len(pathTags) < 2 {
		return
	}

	fields := []string{
		normtag.MusicBrainzReleaseID,
		normtag.MusicBrainzReleaseGroupID,
		normtag.MusicBrainzAlbumArtistID,
		normtag.MusicBrainzAlbumComment,
		normtag.Album,
		normtag.AlbumArtist,
		normtag.AlbumArtists,
		normtag.AlbumArtistCredit,
		normtag.AlbumArtistsCredit,
		normtag.Date,
		normtag.OriginalDate,
		normtag.MediaFormat,
		normtag.Label,
		normtag.CatalogueNum,
		normtag.Barcode,
		normtag.Compilation,
		normtag.ReleaseType,
		normtag.Artist,
		normtag.ArtistCredit,
	}
	for _, field := range fields {
		var value []string
		uniform := true
		for _, pt := range pathTags {
			values := normtag.Values(pt.Tags, field)
			if len(values) == 0 || values[0] == "" {
				continue
			}
			if value == nil {
				value = values
				continue
			}
			if !slices.Equal(value, values) {
				uniform = false
				break
			}
		}
		if !uniform || len(value) == 0 {
			continue
		}
		for i := range pathTags {
			if normtag.Get(pathTags[i].Tags, field) != "" {
				continue
			}
			if pathTags[i].Tags == nil {
				pathTags[i].Tags = map[string][]string{}
			}
			normtag.Set(pathTags[i].Tags, field, value...)
		}
	}
}

func equalFilenameField(matches []map[string]string, field string) bool {
	for _, m := range matches[1:] {
		if m[field] != matches[0][field] {
			return false
		}
	}
	return true
}
