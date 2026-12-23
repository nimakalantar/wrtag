package checks

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"go.senan.xyz/wrtag/tags/normtag"
)

// Check names.
const NameTags = "tags"

// requiredTags is the fixed default set of tags every release track is
// expected to carry. These are the tags wrtag itself writes and relies on:
// MUSICBRAINZ_ALBUMID locates the release for re-sync and path matching,
// MUSICBRAINZ_TRACKID identifies the recording, and TITLE, ARTIST, and
// TRACKNUMBER drive matching and path formatting. The set is intentionally not
// configurable; -tag-config keep and -lint-ignore-tag only suppress
// unrecognised-tag warnings.
var requiredTags = []string{
	normtag.MusicBrainzReleaseID,
	normtag.MusicBrainzRecordingID,
	normtag.Title,
	normtag.Artist,
	normtag.TrackNumber,
}

var knownTags = normtag.KnownTags()

// TagsCheck reports missing fixed required tags (see requiredTags) and
// unrecognised tags.
type TagsCheck struct {
	allowed map[string]struct{}
}

// NewTagsCheck returns a tags check. Tags listed in keepTags or ignoreTags are
// not reported as unrecognised; they do not change the required tag set.
func NewTagsCheck(keepTags, ignoreTags []string) *TagsCheck {
	allowed := make(map[string]struct{})
	for _, tag := range slices.Concat(keepTags, ignoreTags) {
		if tag = strings.TrimSpace(tag); tag != "" {
			allowed[normtag.NormKey(tag)] = struct{}{}
		}
	}
	return &TagsCheck{allowed: allowed}
}

func (c *TagsCheck) Name() string { return NameTags }

func (c *TagsCheck) Check(_ context.Context, subject Subject) ([]Finding, error) {
	var findings []Finding
	for _, track := range subject.Tracks {
		for _, tag := range requiredTags {
			if normtag.Get(track.Tags, tag) != "" {
				continue
			}
			findings = append(findings, Finding{
				Check:    c.Name(),
				Severity: SeverityError,
				Path:     track.Path,
				Message:  fmt.Sprintf("missing required tag %s", tag),
				Data:     map[string]any{"tag": tag},
			})
		}

		var unknown []string
		for rawKey, values := range track.Tags {
			if len(values) == 0 {
				continue
			}
			key := normtag.NormKey(rawKey)
			if _, ok := knownTags[key]; ok {
				continue
			}
			if _, ok := c.allowed[key]; ok {
				continue
			}
			unknown = append(unknown, key)
		}
		slices.Sort(unknown)
		for _, tag := range slices.Compact(unknown) {
			findings = append(findings, Finding{
				Check:    c.Name(),
				Severity: SeverityWarning,
				Path:     track.Path,
				Message:  fmt.Sprintf("unrecognised tag %s", tag),
				Data:     map[string]any{"tag": tag},
			})
		}
	}
	return findings, nil
}
