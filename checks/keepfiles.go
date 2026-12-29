package checks

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"go.senan.xyz/wrtag/fileutil"
)

func sortedKeepPatterns(keepFiles map[string]struct{}) []string {
	patterns := make([]string, 0, len(keepFiles))
	for pattern := range keepFiles {
		patterns = append(patterns, pattern)
	}
	slices.Sort(patterns)
	return patterns
}

func resolveKeepFiles(dir string, patterns []string) (map[string]struct{}, error) {
	kept := map[string]struct{}{}
	for _, pattern := range patterns {
		matches, err := fileutil.GlobDir(dir, pattern)
		if err != nil {
			return nil, fmt.Errorf("glob keep file %q: %w", pattern, err)
		}
		for _, match := range matches {
			info, err := os.Stat(match)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return nil, fmt.Errorf("stat keep file %q: %w", match, err)
			}
			if info.Mode().IsRegular() {
				kept[filepath.Clean(match)] = struct{}{}
			}
		}
	}
	return kept, nil
}
