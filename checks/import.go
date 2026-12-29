package checks

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/google/shlex"
)

// ImportPolicy controls what an import check does when it reports warning or
// error findings.
type ImportPolicy string

const (
	ImportPolicyWarn        ImportPolicy = "warn"
	ImportPolicySkipRelease ImportPolicy = "skip-release"
	ImportPolicyAbort       ImportPolicy = "abort"
)

var (
	// ErrImportCheckSkipped is returned when an import check skips a release.
	ErrImportCheckSkipped = errors.New("import check skipped release")
	// ErrImportCheckAborted is returned when an import check aborts an import.
	ErrImportCheckAborted = errors.New("import check aborted")
)

// ParseImportPolicy parses an import check policy.
func ParseImportPolicy(value string) (ImportPolicy, error) {
	switch policy := ImportPolicy(strings.TrimSpace(value)); policy {
	case ImportPolicyWarn, ImportPolicySkipRelease, ImportPolicyAbort:
		return policy, nil
	default:
		return "", fmt.Errorf("unknown import check policy %q", value)
	}
}

// ImportSpec is a parsed -import-check option.
type ImportSpec struct {
	Name   string
	Policy ImportPolicy
}

// ParseImportSpec parses `<name> [warn|skip-release|abort]`. The policy is
// optional and defaults to warn.
func ParseImportSpec(value string) (ImportSpec, error) {
	tokens, err := shlex.Split(value)
	if err != nil {
		return ImportSpec{}, fmt.Errorf("parse import check: %w", err)
	}
	if len(tokens) == 0 || strings.TrimSpace(tokens[0]) == "" {
		return ImportSpec{}, errors.New("import check name must not be empty")
	}
	spec := ImportSpec{Name: strings.TrimSpace(tokens[0]), Policy: ImportPolicyWarn}
	if len(tokens) > 1 {
		policy, err := ParseImportPolicy(tokens[1])
		if err != nil {
			return ImportSpec{}, err
		}
		spec.Policy = policy
	}
	if len(tokens) > 2 {
		return ImportSpec{}, fmt.Errorf("unexpected import check arguments: %s", strings.Join(tokens[2:], " "))
	}
	return spec, nil
}

// ImportCheck pairs a per-release check with its import policy.
type ImportCheck struct {
	Check  SubjectCheck
	Policy ImportPolicy
}

// ResolveImportChecks resolves import check specs against the available checks.
// Only SubjectCheck implementations can be used during import.
func ResolveImportChecks(specs []ImportSpec, available []Check) ([]ImportCheck, error) {
	byName := make(map[string]Check, len(available))
	for _, c := range available {
		byName[c.Name()] = c
	}

	resolved := make([]ImportCheck, 0, len(specs))
	for _, spec := range specs {
		c, ok := byName[spec.Name]
		if !ok {
			return nil, fmt.Errorf("unknown import check %q", spec.Name)
		}
		sc, ok := c.(SubjectCheck)
		if !ok {
			return nil, fmt.Errorf("check %q cannot run on a single release import", spec.Name)
		}
		policy := spec.Policy
		if policy == "" {
			policy = ImportPolicyWarn
		}
		if _, err := ParseImportPolicy(string(policy)); err != nil {
			return nil, fmt.Errorf("import check %q: %w", spec.Name, err)
		}
		resolved = append(resolved, ImportCheck{Check: sc, Policy: policy})
	}
	return resolved, nil
}

// RunImportChecks runs import checks against a source release before matching
// or modifying files. Warning and error findings are logged. Policies stop the
// import only when at least one warning or error finding is reported.
func RunImportChecks(ctx context.Context, importChecks []ImportCheck, subject Subject) error {
	for _, ic := range importChecks {
		if err := ctx.Err(); err != nil {
			return err
		}
		if ic.Check == nil {
			return errors.New("import check must not be nil")
		}
		policy := ic.Policy
		if policy == "" {
			policy = ImportPolicyWarn
		}
		if _, err := ParseImportPolicy(string(policy)); err != nil {
			return fmt.Errorf("import check %q: %w", ic.Check.Name(), err)
		}

		findings, err := ic.Check.Check(ctx, subject)
		if err != nil {
			return fmt.Errorf("import check %q: %w", ic.Check.Name(), err)
		}
		for i := range findings {
			if findings[i].Check == "" {
				findings[i].Check = ic.Check.Name()
			}
		}
		SortFindings(findings)
		for _, f := range findings {
			logImportFinding(ctx, f)
		}
		if !HasFindingsAtOrAbove(findings, SeverityWarning) {
			continue
		}

		switch policy {
		case ImportPolicyWarn:
			continue
		case ImportPolicySkipRelease:
			return importCheckError(ErrImportCheckSkipped, ic.Check.Name(), findings)
		case ImportPolicyAbort:
			return importCheckError(ErrImportCheckAborted, ic.Check.Name(), findings)
		default:
			return fmt.Errorf("import check %q: unknown policy %q", ic.Check.Name(), policy)
		}
	}
	return nil
}

func importCheckError(base error, checkName string, findings []Finding) error {
	for _, f := range findings {
		if f.Severity.rank() < SeverityWarning.rank() {
			continue
		}
		if f.Path != "" {
			return fmt.Errorf("%w: %s: %s: %s", base, checkName, f.Path, f.Message)
		}
		return fmt.Errorf("%w: %s: %s", base, checkName, f.Message)
	}
	return fmt.Errorf("%w: %s", base, checkName)
}

func logImportFinding(ctx context.Context, f Finding) {
	attrs := []any{
		"check", f.Check,
		"severity", string(f.Severity),
		"path", f.Path,
		"message", f.Message,
	}
	if f.Severity.rank() >= SeverityWarning.rank() {
		slog.WarnContext(ctx, "import check finding", attrs...)
	} else {
		slog.InfoContext(ctx, "import check finding", attrs...)
	}
}
