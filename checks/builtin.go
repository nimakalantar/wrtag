package checks

// DefaultCheckNames returns the checks enabled when wrtag lint is run without
// an explicit -check selection.
func DefaultCheckNames() []string {
	return []string{NameOrphan}
}

// BuiltinOptions configures the built-in checks used by wrtag lint.
type BuiltinOptions struct {
	KeepFiles map[string]struct{}
}

// BuiltinChecks returns the built-in checks.
func BuiltinChecks(opts BuiltinOptions) []Check {
	return []Check{
		NewOrphanCheck(opts.KeepFiles),
	}
}
