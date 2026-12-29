package wrtag

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.senan.xyz/wrtag/checks"
)

type recordingImportCheck struct {
	name     string
	findings []checks.Finding
	err      error
	calls    int
	subject  checks.Subject
}

func (c *recordingImportCheck) Name() string { return c.name }

func (c *recordingImportCheck) Check(_ context.Context, subject checks.Subject) ([]checks.Finding, error) {
	c.calls++
	c.subject = subject
	return c.findings, c.err
}

func TestProcessDirImportCheckSkipStopsBeforeMatch(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	srcDir := filepath.Join(root, "source")
	makeKatModaSource(t, srcDir)
	cfg := newProcessDirTestConfig(t, root, processDirTestPathFormat)
	// If matching were attempted it would fail with a connection error instead.
	cfg.MusicBrainzClient.BaseURL = "http://127.0.0.1:1/ws/2/"

	check := &recordingImportCheck{
		name: "fake",
		findings: []checks.Finding{{
			Severity: checks.SeverityError,
			Path:     filepath.Join(srcDir, "1.flac"),
			Message:  "corrupt file",
		}},
	}
	cfg.ImportChecks = []checks.ImportCheck{{Check: check, Policy: checks.ImportPolicySkipRelease}}

	_, err := ProcessDir(context.Background(), cfg, NewMove(false), srcDir, Always, katModaMBID)
	require.ErrorIs(t, err, checks.ErrImportCheckSkipped)
	assert.Contains(t, err.Error(), "import check")
	resolvedSrcDir, err := filepath.EvalSymlinks(srcDir)
	require.NoError(t, err)
	assert.Equal(t, 1, check.calls)
	assert.Equal(t, resolvedSrcDir, check.subject.Dir)
	assert.Equal(t, cfg.PathFormat.Root(), check.subject.Root)
	assert.Len(t, check.subject.Tracks, 3)
	assert.GreaterOrEqual(t, len(check.subject.Files), 3)

	for _, name := range []string{"1.flac", "2.flac", "3.flac"} {
		_, err := os.Stat(filepath.Join(srcDir, name))
		require.NoError(t, err)
	}
	_, err = os.Stat(filepath.Join(root, "albums", "Kat Moda", "1.flac"))
	require.ErrorIs(t, err, os.ErrNotExist)
}

func TestProcessDirImportCheckWarnContinuesImport(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	srcDir := filepath.Join(root, "source")
	makeKatModaSource(t, srcDir)
	cfg := newProcessDirTestConfig(t, root, processDirTestPathFormat)

	check := &recordingImportCheck{
		name: "fake",
		findings: []checks.Finding{{
			Severity: checks.SeverityWarning,
			Path:     filepath.Join(srcDir, "1.flac"),
			Message:  "warning only",
		}},
	}
	cfg.ImportChecks = []checks.ImportCheck{{Check: check, Policy: checks.ImportPolicyWarn}}

	result, err := ProcessDir(context.Background(), cfg, NewCopy(false), srcDir, Always, katModaMBID)
	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Equal(t, 1, check.calls)
	_, err = os.Stat(filepath.Join(root, "albums", "Kat Moda", "1.flac"))
	require.NoError(t, err)
}
