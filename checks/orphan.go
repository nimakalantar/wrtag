package checks

import (
	"context"
	"path/filepath"

	"go.senan.xyz/wrtag/coverparse"
	"go.senan.xyz/wrtag/tags"
)

const NameOrphan = "orphan"

// OrphanCheck reports files that are not audio, not cover art, and not
// matched by a keep-file pattern.
type OrphanCheck struct {
	keepPatterns []string
}

// NewOrphanCheck returns an orphan check keeping files matched by the given
// glob patterns. Patterns are matched against the release directory the same
// way wrtag's keep-file handling does.
func NewOrphanCheck(keepFiles map[string]struct{}) *OrphanCheck {
	return &OrphanCheck{keepPatterns: sortedKeepPatterns(keepFiles)}
}

func (c *OrphanCheck) Name() string { return NameOrphan }

func (c *OrphanCheck) Check(_ context.Context, subject Subject) ([]Finding, error) {
	kept, err := resolveKeepFiles(subject.Dir, c.keepPatterns)
	if err != nil {
		return nil, err
	}

	var findings []Finding
	for _, path := range subject.Files {
		if tags.CanRead(path) {
			continue
		}
		if coverparse.IsCover(path) {
			continue
		}
		if _, ok := kept[filepath.Clean(path)]; ok {
			continue
		}
		findings = append(findings, Finding{
			Check:    c.Name(),
			Severity: SeverityWarning,
			Path:     path,
			Message:  "orphan file",
		})
	}
	return findings, nil
}
