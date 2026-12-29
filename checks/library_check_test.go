package checks_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.senan.xyz/wrtag/checks"
)

type fakeLibraryCheck struct {
	name string
	fn   func(context.Context, []string) ([]checks.Finding, error)

	calls atomic.Int32
	mu    sync.Mutex
	dirs  []string
}

func (f *fakeLibraryCheck) Name() string { return f.name }

func (f *fakeLibraryCheck) CheckLibrary(ctx context.Context, releaseDirs []string) ([]checks.Finding, error) {
	f.calls.Add(1)
	f.mu.Lock()
	f.dirs = slices.Clone(releaseDirs)
	f.mu.Unlock()
	if f.fn == nil {
		return nil, nil
	}
	return f.fn(ctx, releaseDirs)
}

func (f *fakeLibraryCheck) recordedDirs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.dirs)
}

func TestRunLibraryCheckInvokedOnce(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	releaseDirs := []string{
		filepath.Join(root, "c", "rel-c"),
		filepath.Join(root, "a", "rel-a"),
		filepath.Join(root, "b", "rel-b"),
	}
	for _, dir := range releaseDirs {
		require.NoError(t, os.MkdirAll(dir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "track.flac"), []byte("not a flac"), 0o644))
	}

	libraryCheck := &fakeLibraryCheck{name: "library", fn: func(_ context.Context, dirs []string) ([]checks.Finding, error) {
		return []checks.Finding{{
			Severity: checks.SeverityWarning,
			Path:     dirs[0],
			Message:  "library finding",
		}}, nil
	}}
	findings, err := checks.Run(context.Background(), []checks.Check{libraryCheck}, root, nil)
	require.NoError(t, err)
	require.Len(t, findings, 1)
	assert.Equal(t, "library", findings[0].Check)
	assert.Equal(t, "library finding", findings[0].Message)
	assert.Equal(t, int32(1), libraryCheck.calls.Load(), "library check should be invoked once, not per subject")
	assert.Equal(t, []string{
		filepath.Join(root, "a", "rel-a"),
		filepath.Join(root, "b", "rel-b"),
		filepath.Join(root, "c", "rel-c"),
	}, libraryCheck.recordedDirs())

	// Selecting only a library check skips the per-subject walk, so corrupt
	// audio files do not produce runner read findings.
	findings, err = checks.Run(context.Background(), []checks.Check{&fakeLibraryCheck{name: "quiet"}}, root, nil)
	require.NoError(t, err)
	assert.Empty(t, findings)
}

func TestRunLibraryCheckExplicitDirsWithoutRoot(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	relA := filepath.Join(tmp, "z", "rel-z")
	relB := filepath.Join(tmp, "a", "rel-a")
	require.NoError(t, os.MkdirAll(relA, 0o755))
	require.NoError(t, os.MkdirAll(relB, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(relA, "notes.txt"), []byte("notes"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(relB, "notes.txt"), []byte("notes"), 0o644))

	libraryCheck := &fakeLibraryCheck{name: "library"}
	findings, err := checks.Run(context.Background(), []checks.Check{libraryCheck}, "", []string{relA, relB})
	require.NoError(t, err)
	assert.Empty(t, findings)
	assert.Equal(t, int32(1), libraryCheck.calls.Load())
	assert.Equal(t, []string{relB, relA}, libraryCheck.recordedDirs())
}

func TestRunLibraryCheckErrorIsFindingAndContinues(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	releaseDir := filepath.Join(root, "release")
	require.NoError(t, os.MkdirAll(releaseDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(releaseDir, "notes.txt"), []byte("notes"), 0o644))

	failing := &fakeLibraryCheck{name: "failing", fn: func(context.Context, []string) ([]checks.Finding, error) {
		return nil, errors.New("boom")
	}}
	okLibrary := &fakeLibraryCheck{name: "ok-library", fn: func(_ context.Context, dirs []string) ([]checks.Finding, error) {
		return []checks.Finding{{Severity: checks.SeverityWarning, Path: filepath.Join(root, "z"), Message: "library still ran"}}, nil
	}}
	okSubject := fakeCheck{name: "ok-subject", fn: func(s checks.Subject) ([]checks.Finding, error) {
		return []checks.Finding{{Severity: checks.SeverityWarning, Path: s.Dir, Message: "subject still ran"}}, nil
	}}

	findings, err := checks.Run(context.Background(), []checks.Check{failing, okLibrary, okSubject}, root, nil)
	require.NoError(t, err)
	require.Len(t, findings, 3)

	var got []string
	for _, f := range findings {
		got = append(got, f.Check+"|"+string(f.Severity)+"|"+f.Path+"|"+f.Message)
	}
	assert.Equal(t, []string{
		"failing|error|" + root + "|boom",
		"ok-subject|warning|" + releaseDir + "|subject still ran",
		"ok-library|warning|" + filepath.Join(root, "z") + "|library still ran",
	}, got)
}

func TestRunDeterministicOrderWithLibraryCheck(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	relA := filepath.Join(root, "r1")
	relB := filepath.Join(root, "r2")
	require.NoError(t, os.MkdirAll(relA, 0o755))
	require.NoError(t, os.MkdirAll(relB, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(relA, "notes.txt"), []byte("notes"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(relB, "notes.txt"), []byte("notes"), 0o644))

	libraryCheck := &fakeLibraryCheck{name: "lib", fn: func(_ context.Context, _ []string) ([]checks.Finding, error) {
		return []checks.Finding{
			{Severity: checks.SeverityWarning, Path: filepath.Join(root, "z.txt"), Message: "z"},
			{Severity: checks.SeverityWarning, Path: filepath.Join(root, "a.txt"), Message: "a"},
		}, nil
	}}
	subjectCheck := fakeCheck{name: "sub", fn: func(s checks.Subject) ([]checks.Finding, error) {
		return []checks.Finding{{Severity: checks.SeverityWarning, Path: s.Dir, Message: "m"}}, nil
	}}

	findings, err := checks.Run(context.Background(), []checks.Check{libraryCheck, subjectCheck}, root, nil)
	require.NoError(t, err)
	var got []string
	for _, f := range findings {
		got = append(got, f.Path+"|"+f.Check+"|"+f.Message)
	}
	assert.Equal(t, []string{
		filepath.Join(root, "a.txt") + "|lib|a",
		relA + "|sub|m",
		relB + "|sub|m",
		filepath.Join(root, "z.txt") + "|lib|z",
	}, got)
}

func TestRunContextCancellation(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	require.NoError(t, os.MkdirAll(root, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "notes.txt"), []byte("notes"), 0o644))

	t.Run("before start", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		libraryCheck := &fakeLibraryCheck{name: "library"}
		_, err := checks.Run(ctx, []checks.Check{libraryCheck}, root, nil)
		require.ErrorIs(t, err, context.Canceled)
		assert.Zero(t, libraryCheck.calls.Load())
	})

	t.Run("during library check", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		started := make(chan struct{})
		libraryCheck := &fakeLibraryCheck{name: "library", fn: func(ctx context.Context, _ []string) ([]checks.Finding, error) {
			close(started)
			<-ctx.Done()
			return nil, ctx.Err()
		}}

		done := make(chan error, 1)
		go func() {
			_, err := checks.Run(ctx, []checks.Check{libraryCheck}, root, nil)
			done <- err
		}()
		<-started
		cancel()

		select {
		case err := <-done:
			require.ErrorIs(t, err, context.Canceled)
		case <-time.After(5 * time.Second):
			t.Fatal("Run did not stop after context cancellation")
		}
	})
}
