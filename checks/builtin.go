package checks

import "go.senan.xyz/wrtag/pathformat"

// DefaultCheckNames returns the checks enabled when wrtag lint is run without
// an explicit -check selection.
func DefaultCheckNames() []string {
	return []string{NameTags, NameOrphan}
}

// BuiltinOptions configures the built-in checks used by wrtag lint.
type BuiltinOptions struct {
	KeepTags        []string
	IgnoreTags      []string
	KeepFiles       map[string]struct{}
	PathFormat      *pathformat.Format
	Releases        ReleaseGetter
	DuplicatesAlbum bool
}

// BuiltinChecks returns the built-in tags, orphan, path, and duplicates checks.
// Duplicates is opt-in and not part of DefaultCheckNames.
func BuiltinChecks(opts BuiltinOptions) []Check {
	return []Check{
		NewTagsCheck(opts.KeepTags, opts.IgnoreTags),
		NewOrphanCheck(opts.KeepFiles),
		NewPathCheck(opts.PathFormat, opts.Releases),
		NewDuplicatesCheck(DuplicatesCheckConfig{Album: opts.DuplicatesAlbum}),
	}
}
