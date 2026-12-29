package checks

import (
	"cmp"
	"context"
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
)

// Select returns the named checks from available in the requested order.
// Duplicate names are ignored. When names is empty, all available checks are
// returned.
func Select(available []Check, names []string) ([]Check, error) {
	if len(names) == 0 {
		return slices.Clone(available), nil
	}
	byName := make(map[string]Check, len(available))
	for _, c := range available {
		byName[c.Name()] = c
	}

	selected := make([]Check, 0, len(names))
	seen := map[string]struct{}{}
	for _, name := range names {
		if _, ok := seen[name]; ok {
			continue
		}
		c, ok := byName[name]
		if !ok {
			return nil, fmt.Errorf("unknown check %q", name)
		}
		seen[name] = struct{}{}
		selected = append(selected, c)
	}
	return selected, nil
}

// Run walks the library and runs the selected checks. SubjectChecks run
// concurrently across release directories (one release in a subject) and
// LibraryChecks are each invoked once with the sorted, deduplicated release
// directories. Check errors and subject loading errors are reported as
// findings so one bad check or release does not abort the whole run. Findings
// are returned in deterministic order, and context cancellation returns
// ctx.Err().
//
// Selected checks may run concurrently with each other and from multiple
// worker goroutines, so each check implementation must be safe for concurrent
// use. Within a single release subject, subject checks run sequentially in the
// selected order.
func Run(ctx context.Context, checks []Check, root string, dirs []string) ([]Finding, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	var (
		subjectChecks []SubjectCheck
		libraryChecks []LibraryCheck
	)
	for _, c := range checks {
		switch c := c.(type) {
		case LibraryCheck:
			libraryChecks = append(libraryChecks, c)
		case SubjectCheck:
			subjectChecks = append(subjectChecks, c)
		default:
			return nil, fmt.Errorf("check %q does not implement SubjectCheck or LibraryCheck", c.Name())
		}
	}

	releaseDirs, err := LibraryDirs(root, dirs)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	var (
		mu       sync.Mutex
		findings []Finding
		wg       sync.WaitGroup
	)

	for _, c := range libraryChecks {
		wg.Go(func() {
			if ctx.Err() != nil {
				return
			}
			fs, err := c.CheckLibrary(ctx, releaseDirs)
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				path := ""
				if root != "" {
					path = filepath.Clean(root)
				}
				mu.Lock()
				findings = append(findings, Finding{
					Check:    c.Name(),
					Severity: SeverityError,
					Path:     path,
					Message:  err.Error(),
				})
				mu.Unlock()
				return
			}
			for i := range fs {
				if fs[i].Check == "" {
					fs[i].Check = c.Name()
				}
			}
			if len(fs) == 0 {
				return
			}
			mu.Lock()
			findings = append(findings, fs...)
			mu.Unlock()
		})
	}

	if len(subjectChecks) > 0 && len(releaseDirs) > 0 {
		workers := min(runtime.NumCPU(), len(releaseDirs))
		if workers < 1 {
			workers = 1
		}

		jobs := make(chan string)
		for range workers {
			wg.Go(func() {
				for dir := range jobs {
					if ctx.Err() != nil {
						return
					}
					fs := checkDir(ctx, subjectChecks, root, dir)
					if len(fs) == 0 {
						continue
					}
					mu.Lock()
					findings = append(findings, fs...)
					mu.Unlock()
				}
			})
		}
		wg.Go(func() {
			defer close(jobs)
			for _, dir := range releaseDirs {
				select {
				case <-ctx.Done():
					return
				case jobs <- dir:
				}
			}
		})
	}
	wg.Wait()

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	SortFindings(findings)
	// Library checks may rescan releases and report the same read errors that
	// the per-subject walk already reported. Keep one copy.
	findings = slices.CompactFunc(findings, func(a, b Finding) bool {
		return a.Check == NameRead && b.Check == NameRead &&
			a.Severity == b.Severity && a.Path == b.Path && a.Message == b.Message
	})
	return findings, nil
}

func checkDir(ctx context.Context, checks []SubjectCheck, root, dir string) []Finding {
	subject, err := LoadSubject(root, dir)
	if err != nil {
		// The subject could not be loaded at all, so there is nothing for
		// checks to inspect. Report the read error and continue elsewhere.
		return []Finding{{
			Check:    NameRead,
			Severity: SeverityError,
			Path:     filepath.Clean(dir),
			Message:  err.Error(),
		}}
	}

	var findings []Finding
	for _, err := range subject.Errors {
		findings = append(findings, Finding{
			Check:    NameRead,
			Severity: SeverityError,
			Path:     subject.Dir,
			Message:  err.Error(),
		})
	}
	for _, c := range checks {
		if ctx.Err() != nil {
			return findings
		}
		fs, err := c.Check(ctx, subject)
		if err != nil {
			if ctx.Err() != nil {
				return findings
			}
			findings = append(findings, Finding{
				Check:    c.Name(),
				Severity: SeverityError,
				Path:     subject.Dir,
				Message:  err.Error(),
			})
			continue
		}
		for i := range fs {
			if fs[i].Check == "" {
				fs[i].Check = c.Name()
			}
			findings = append(findings, fs[i])
		}
	}
	return findings
}

// SortFindings sorts findings in deterministic order.
func SortFindings(findings []Finding) {
	slices.SortStableFunc(findings, func(a, b Finding) int {
		return cmp.Or(
			cmp.Compare(a.Path, b.Path),
			cmp.Compare(a.Check, b.Check),
			cmp.Compare(a.Severity.rank(), b.Severity.rank()),
			cmp.Compare(a.Message, b.Message),
		)
	})
}

// HasFindingsAtOrAbove reports whether any finding has at least the given severity.
func HasFindingsAtOrAbove(findings []Finding, severity Severity) bool {
	for _, f := range findings {
		if f.Severity.rank() >= severity.rank() {
			return true
		}
	}
	return false
}
