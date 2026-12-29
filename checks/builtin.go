package checks

import (
	"time"

	"go.senan.xyz/wrtag/pathformat"
)

// DefaultCheckNames returns the checks enabled when wrtag lint is run without
// an explicit -check selection.
func DefaultCheckNames() []string {
	return []string{NameTags, NameOrphan}
}

// BuiltinOptions configures the built-in checks used by wrtag lint.
type BuiltinOptions struct {
	KeepTags         []string
	IgnoreTags       []string
	KeepFiles        map[string]struct{}
	PathFormat       *pathformat.Format
	Releases         ReleaseGetter
	BadfilesCommands map[string][]string
	BadfilesTimeout  time.Duration
	DuplicatesAlbum  bool
}

// BuiltinChecks returns the built-in tags, orphan, path, badfiles, and
// duplicates checks.
func BuiltinChecks(opts BuiltinOptions) []Check {
	return []Check{
		NewTagsCheck(opts.KeepTags, opts.IgnoreTags),
		NewOrphanCheck(opts.KeepFiles),
		NewPathCheck(opts.PathFormat, opts.Releases),
		NewBadfilesCheck(BadfilesCheckConfig{
			Commands:  opts.BadfilesCommands,
			Timeout:   opts.BadfilesTimeout,
			KeepFiles: opts.KeepFiles,
		}),
		NewDuplicatesCheck(DuplicatesCheckConfig{Album: opts.DuplicatesAlbum}),
	}
}
