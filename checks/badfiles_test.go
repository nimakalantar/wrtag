package checks_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.senan.xyz/wrtag/checks"
)

func writeBadfilesScript(t *testing.T, dir, name, script string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	require.NoError(t, os.WriteFile(path, []byte(script), 0o755))
	return path
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

func TestBadfilesCheckFixtures(t *testing.T) {
	t.Parallel()

	binDir := t.TempDir()
	logPath := filepath.Join(t.TempDir(), "args.log")

	flacScript := writeBadfilesScript(t, binDir, "flac-check", "#!/bin/sh\n"+
		"printf 'flac %s\\n' \"$*\" >> "+shellQuote(logPath)+"\n"+
		"case \"$*\" in\n"+
		"  *bad.flac|*kept.flac) echo 'Error: corrupt frame'; exit 1 ;;\n"+
		"esac\n"+
		"exit 0\n")
	mp3Script := writeBadfilesScript(t, binDir, "mp3-check", "#!/bin/sh\n"+
		"printf 'mp3 %s\\n' \"$*\" >> "+shellQuote(logPath)+"\n"+
		"case \"$*\" in\n"+
		"  *warn.mp3) echo 'WARNING: Garbage at the end'; exit 0 ;;\n"+
		"  *bad.mp3) echo 'Error: invalid frame'; exit 1 ;;\n"+
		"esac\n"+
		"exit 0\n")

	dir := t.TempDir()
	files := map[string]string{
		"bad.flac":  "bad",
		"bad.mp3":   "bad",
		"cover.jpg": "cover",
		"good.flac": "good",
		"kept.flac": "kept",
		"notes.txt": "notes",
		"ok.mp3":    "good",
		"warn.mp3":  "warn",
	}
	paths := make(map[string]string, len(files))
	var subjectFiles []string
	for name, data := range files {
		path := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(path, []byte(data), 0o644))
		paths[name] = path
		subjectFiles = append(subjectFiles, path)
	}
	// Duplicate and track paths are deduplicated and sorted.
	subjectFiles = append(subjectFiles, paths["bad.flac"], paths["good.flac"])

	check := checks.NewBadfilesCheck(checks.BadfilesCheckConfig{
		Commands: map[string][]string{
			"FLAC": {flacScript, "--strict"},
			"MP3":  {mp3Script},
		},
		KeepFiles: map[string]struct{}{"kept.flac": {}},
	})
	assert.Equal(t, "badfiles", check.Name())

	findings, err := check.Check(context.Background(), checks.Subject{
		Dir:   dir,
		Files: subjectFiles,
		Tracks: []checks.Track{
			{Path: paths["good.flac"]},
		},
	})
	require.NoError(t, err)
	require.Len(t, findings, 3)

	assert.Equal(t, checks.Finding{
		Check:    "badfiles",
		Severity: checks.SeverityError,
		Path:     paths["bad.flac"],
		Message:  "corrupt file: Error: corrupt frame",
		Data: map[string]any{
			"checker":   flacScript,
			"exit_code": 1,
			"output":    "Error: corrupt frame",
		},
	}, findings[0])

	assert.Equal(t, checks.Finding{
		Check:    "badfiles",
		Severity: checks.SeverityError,
		Path:     paths["bad.mp3"],
		Message:  "corrupt file: Error: invalid frame",
		Data: map[string]any{
			"checker":   mp3Script,
			"exit_code": 1,
			"output":    "Error: invalid frame",
		},
	}, findings[1])

	assert.Equal(t, checks.Finding{
		Check:    "badfiles",
		Severity: checks.SeverityWarning,
		Path:     paths["warn.mp3"],
		Message:  "corrupt file: WARNING: Garbage at the end",
		Data: map[string]any{
			"checker":   mp3Script,
			"exit_code": 0,
			"output":    "WARNING: Garbage at the end",
			"warnings":  []string{"WARNING: Garbage at the end"},
		},
	}, findings[2])

	logData, err := os.ReadFile(logPath)
	require.NoError(t, err)
	assert.Equal(t, strings.Join([]string{
		"flac --strict " + paths["bad.flac"],
		"mp3 " + paths["bad.mp3"],
		"flac --strict " + paths["good.flac"],
		"mp3 " + paths["ok.mp3"],
		"mp3 " + paths["warn.mp3"],
		"",
	}, "\n"), string(logData))
}

func TestBadfilesCheckMissingAndUnknownExtensions(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	flac1 := filepath.Join(dir, "01.flac")
	flac2 := filepath.Join(dir, "02.flac")
	ogg1 := filepath.Join(dir, "03.ogg")
	ogg2 := filepath.Join(dir, "04.ogg")
	notes := filepath.Join(dir, "notes.txt")
	for _, path := range []string{flac1, flac2, ogg1, ogg2, notes} {
		require.NoError(t, os.WriteFile(path, []byte("x"), 0o644))
	}

	missing := filepath.Join(dir, "missing-checker")
	check := checks.NewBadfilesCheck(checks.BadfilesCheckConfig{
		Commands: map[string][]string{".flac": {missing}},
	})
	findings, err := check.Check(context.Background(), checks.Subject{
		Dir:   dir,
		Files: []string{flac1, flac2, ogg1, ogg2, notes},
	})
	require.NoError(t, err)
	require.Len(t, findings, 2)

	assert.Equal(t, checks.Finding{
		Check:    "badfiles",
		Severity: checks.SeverityInfo,
		Path:     flac1,
		Message:  "checker not found: " + missing,
		Data:     map[string]any{"checker": missing, "extension": ".flac"},
	}, findings[0])
	assert.Equal(t, checks.Finding{
		Check:    "badfiles",
		Severity: checks.SeverityInfo,
		Path:     ogg1,
		Message:  "no checker configured for .ogg",
		Data:     map[string]any{"extension": ".ogg"},
	}, findings[1])
}

func TestBadfilesCheckTimeout(t *testing.T) {
	t.Parallel()

	binDir := t.TempDir()
	sleeper := writeBadfilesScript(t, binDir, "sleep-check", "#!/bin/sh\nsleep 5\n")

	dir := t.TempDir()
	one := filepath.Join(dir, "one.flac")
	require.NoError(t, os.WriteFile(one, []byte("one"), 0o644))

	check := checks.NewBadfilesCheck(checks.BadfilesCheckConfig{
		Commands: map[string][]string{".flac": {sleeper}},
		Timeout:  100 * time.Millisecond,
	})
	start := time.Now()
	findings, err := check.Check(context.Background(), checks.Subject{Dir: dir, Files: []string{one}})
	elapsed := time.Since(start)
	require.NoError(t, err)
	require.Len(t, findings, 1)

	assert.Equal(t, checks.SeverityError, findings[0].Severity)
	assert.Equal(t, "corrupt file: checker timed out after 100ms", findings[0].Message)
	assert.Equal(t, sleeper, findings[0].Data["checker"])
	assert.Equal(t, -1, findings[0].Data["exit_code"])
	assert.Equal(t, true, findings[0].Data["timed_out"])
	assert.Less(t, elapsed, 2*time.Second)
}

func TestBadfilesCheckCorruptAudioCandidate(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	flac, err := os.ReadFile("testdata/empty.flac")
	require.NoError(t, err)
	goodPath := filepath.Join(dir, "01 good.flac")
	corruptPath := filepath.Join(dir, "02 bad.flac")
	require.NoError(t, os.WriteFile(goodPath, flac, 0o644))
	require.NoError(t, os.WriteFile(corruptPath, []byte("not a flac"), 0o644))

	subject, err := checks.LoadSubject("", dir)
	require.NoError(t, err)
	require.Len(t, subject.Tracks, 1)
	assert.Equal(t, goodPath, subject.Tracks[0].Path)
	require.NotEmpty(t, subject.Errors)

	binDir := t.TempDir()
	script := writeBadfilesScript(t, binDir, "flac-check", "#!/bin/sh\n"+
		"case \"$1\" in\n"+
		"  *bad.flac) echo 'Error: invalid flac'; exit 1 ;;\n"+
		"esac\n"+
		"exit 0\n")
	check := checks.NewBadfilesCheck(checks.BadfilesCheckConfig{
		Commands: map[string][]string{".flac": {script}},
	})

	findings, err := check.Check(context.Background(), subject)
	require.NoError(t, err)
	require.Len(t, findings, 1)
	assert.Equal(t, corruptPath, findings[0].Path)
	assert.Equal(t, checks.SeverityError, findings[0].Severity)
	assert.Equal(t, "corrupt file: Error: invalid flac", findings[0].Message)
}

func TestBadfilesBuiltinChecks(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	bad := filepath.Join(dir, "bad.flac")
	kept := filepath.Join(dir, "kept.flac")
	require.NoError(t, os.WriteFile(bad, []byte("x"), 0o644))
	require.NoError(t, os.WriteFile(kept, []byte("x"), 0o644))

	script := writeBadfilesScript(t, t.TempDir(), "fail-check", "#!/bin/sh\nexit 1\n")
	available := checks.BuiltinChecks(checks.BuiltinOptions{
		BadfilesCommands: map[string][]string{".flac": {script}},
		BadfilesTimeout:  2 * time.Second,
		KeepFiles:        map[string]struct{}{"kept.flac": {}},
	})
	selected, err := checks.Select(available, []string{checks.NameBadfiles})
	require.NoError(t, err)
	require.Len(t, selected, 1)
	assert.Equal(t, checks.NameBadfiles, selected[0].Name())

	subjectCheck, ok := selected[0].(checks.SubjectCheck)
	require.True(t, ok)
	findings, err := subjectCheck.Check(context.Background(), checks.Subject{
		Dir:   dir,
		Files: []string{bad, kept},
	})
	require.NoError(t, err)
	require.Len(t, findings, 1)
	assert.Equal(t, bad, findings[0].Path)
	assert.Equal(t, checks.SeverityError, findings[0].Severity)
}

func TestBadfilesCheckConcurrent(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	flacPath := filepath.Join(dir, "track.flac")
	mp3Path := filepath.Join(dir, "track.mp3")
	require.NoError(t, os.WriteFile(flacPath, []byte("x"), 0o644))
	require.NoError(t, os.WriteFile(mp3Path, []byte("x"), 0o644))

	script := writeBadfilesScript(t, t.TempDir(), "ok-check", "#!/bin/sh\nexit 0\n")
	missing := filepath.Join(t.TempDir(), "missing-checker")
	check := checks.NewBadfilesCheck(checks.BadfilesCheckConfig{
		Commands: map[string][]string{
			".flac": {script},
			".mp3":  {missing},
		},
	})
	subject := checks.Subject{Dir: dir, Files: []string{flacPath, mp3Path}}

	type result struct {
		findings []checks.Finding
		err      error
	}
	const workers = 8
	results := make(chan result, workers)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			findings, err := check.Check(context.Background(), subject)
			results <- result{findings, err}
		}()
	}
	wg.Wait()
	close(results)

	var got []checks.Finding
	for res := range results {
		require.NoError(t, res.err)
		got = append(got, res.findings...)
	}
	// The missing checker is reported once per check instance, not per
	// concurrent release or file.
	require.Len(t, got, 1)
	assert.Equal(t, mp3Path, got[0].Path)
	assert.Equal(t, checks.SeverityInfo, got[0].Severity)
	assert.Equal(t, "checker not found: "+missing, got[0].Message)
}
