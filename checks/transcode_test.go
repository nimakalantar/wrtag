package checks_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.senan.xyz/wrtag/checks"
	"go.senan.xyz/wrtag/flacdetective"
	"go.senan.xyz/wrtag/tags"
	"go.senan.xyz/wrtag/tags/normtag"
)

func setupTranscodeTest(t *testing.T) (dir, argsLog string) {
	t.Helper()

	binDir := t.TempDir()
	argsLog = filepath.Join(t.TempDir(), "args.log")
	t.Setenv("FLAC_DETECTIVE_ARGS_LOG", argsLog)

	script := `#!/bin/sh
if [ -n "$FLAC_DETECTIVE_ARGS_LOG" ]; then
	printf '%s\n' "$@" >> "$FLAC_DETECTIVE_ARGS_LOG"
fi
printf '{"results":['
first=1
for f in "$@"; do
	case "$f" in
	*.flac)
		if [ -f "$f" ]; then
			case "${f##*/}" in
			2.flac) verdict=SUSPICIOUS; score=60; reason="Probable transcoding" ;;
			3.flac) verdict=FAKE_CERTAIN; score=100; reason="Transcoding confirmed" ;;
			*) verdict=AUTHENTIC; score=5; reason="Authentic file" ;;
			esac
			if [ $first -eq 0 ]; then printf ','; fi
			first=0
			printf '{"filepath":"%s","verdict":"%s","score":%s,"reason":"%s"}' "$f" "$verdict" "$score" "$reason"
		fi
		;;
	esac
done
printf ']}\n'
`
	scriptPath := filepath.Join(binDir, "flac-detective")
	require.NoError(t, os.WriteFile(scriptPath, []byte(script), 0o755))
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	dir = t.TempDir()
	flacData, err := os.ReadFile("testdata/empty.flac")
	require.NoError(t, err)
	mp3Data, err := os.ReadFile("../cmd/wrtag/testdata/empty.mp3")
	require.NoError(t, err)

	require.NoError(t, os.WriteFile(filepath.Join(dir, "1.flac"), flacData, 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "2.flac"), flacData, 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "3.flac"), flacData, 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "4.mp3"), mp3Data, 0o644))

	return dir, argsLog
}

func readArgs(t *testing.T, argsLog string) []string {
	t.Helper()
	data, err := os.ReadFile(argsLog)
	if os.IsNotExist(err) {
		return nil
	}
	require.NoError(t, err)
	if strings.TrimSpace(string(data)) == "" {
		return nil
	}
	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

func TestTranscodeCheckFindingsAndReadOnly(t *testing.T) { //nolint:paralleltest // uses t.Setenv
	dir, argsLog := setupTranscodeTest(t)

	tracks := []checks.Track{
		{Path: filepath.Join(dir, "1.flac"), Tags: map[string][]string{}},
		{Path: filepath.Join(dir, "2.flac"), Tags: map[string][]string{}},
		{Path: filepath.Join(dir, "3.flac"), Tags: map[string][]string{}},
		{Path: filepath.Join(dir, "4.mp3"), Tags: map[string][]string{}},
	}
	require.NoError(t, tags.WriteTags(tracks[0].Path, map[string][]string{"TITLE": {"One"}}, 0))
	before := make([][]byte, len(tracks))
	for i, track := range tracks {
		data, err := os.ReadFile(track.Path)
		require.NoError(t, err)
		before[i] = data
	}
	subject := checks.Subject{Dir: dir, Tracks: tracks}

	check := checks.NewTranscodeCheck(checks.TranscodeCheckConfig{
		Options: flacdetective.Options{Deep: true, SampleDuration: 15},
	})
	assert.Equal(t, checks.NameTranscode, check.Name())
	findings, err := check.Check(context.Background(), subject)
	require.NoError(t, err)
	require.Len(t, findings, 2)

	assert.Equal(t, checks.NameTranscode, findings[0].Check)
	assert.Equal(t, checks.SeverityWarning, findings[0].Severity)
	assert.Equal(t, tracks[1].Path, findings[0].Path)
	assert.Contains(t, findings[0].Message, "possible transcode")
	assert.Contains(t, findings[0].Message, "verdict=SUSPICIOUS")
	assert.Contains(t, findings[0].Message, "score=60")
	assert.Equal(t, "SUSPICIOUS", findings[0].Data["verdict"])
	assert.Equal(t, 60.0, findings[0].Data["score"])
	assert.Equal(t, "Probable transcoding", findings[0].Data["reason"])

	assert.Equal(t, checks.SeverityError, findings[1].Severity)
	assert.Equal(t, tracks[2].Path, findings[1].Path)
	assert.Contains(t, findings[1].Message, "verdict=FAKE_CERTAIN")
	assert.Contains(t, findings[1].Message, "score=100")
	assert.Equal(t, "FAKE_CERTAIN", findings[1].Data["verdict"])

	args := readArgs(t, argsLog)
	assert.Contains(t, args, "--format")
	assert.Contains(t, args, "json")
	assert.Contains(t, args, "--deep")
	assert.Contains(t, args, "--sample-duration")
	assert.Contains(t, args, "15")
	assert.Contains(t, args, tracks[0].Path)
	assert.Contains(t, args, tracks[1].Path)
	assert.Contains(t, args, tracks[2].Path)
	assert.NotContains(t, args, tracks[3].Path)

	// lint is read-only: no verdict tags or other file changes are written
	for i, track := range tracks {
		after, err := os.ReadFile(track.Path)
		require.NoError(t, err)
		assert.Equal(t, before[i], after, "file %q changed during lint", track.Path)
		fileTags, err := tags.ReadTags(track.Path)
		require.NoError(t, err)
		assert.Empty(t, normtag.Get(fileTags, flacdetective.TagVerdict))
		assert.Empty(t, normtag.Get(fileTags, flacdetective.TagScore))
	}
	fileTags, err := tags.ReadTags(tracks[0].Path)
	require.NoError(t, err)
	assert.Equal(t, "One", normtag.Get(fileTags, normtag.Title))
}

func TestTranscodeCheckFindingsSorted(t *testing.T) { //nolint:paralleltest // uses t.Setenv
	dir, _ := setupTranscodeTest(t)

	tracks := []checks.Track{
		{Path: filepath.Join(dir, "3.flac"), Tags: map[string][]string{}},
		{Path: filepath.Join(dir, "2.flac"), Tags: map[string][]string{}},
	}
	check := checks.NewTranscodeCheck(checks.TranscodeCheckConfig{})
	findings, err := check.Check(context.Background(), checks.Subject{Dir: dir, Tracks: tracks})
	require.NoError(t, err)
	require.Len(t, findings, 2)
	assert.Equal(t, tracks[1].Path, findings[0].Path)
	assert.Equal(t, tracks[0].Path, findings[1].Path)
}

func TestTranscodeCheckCachedCleanTagsAndForce(t *testing.T) { //nolint:paralleltest // uses t.Setenv
	dir, argsLog := setupTranscodeTest(t)
	path := filepath.Join(dir, "2.flac")

	// A cached clean verdict skips analysis when Force is false.
	subject := checks.Subject{Dir: dir, Tracks: []checks.Track{{
		Path: path,
		Tags: map[string][]string{
			flacdetective.TagVerdict: {"AUTHENTIC"},
			flacdetective.TagScore:   {"5"},
		},
	}}}
	check := checks.NewTranscodeCheck(checks.TranscodeCheckConfig{})
	findings, err := check.Check(context.Background(), subject)
	require.NoError(t, err)
	assert.Empty(t, findings)
	assert.Empty(t, readArgs(t, argsLog), "cached clean verdict must not invoke flac-detective")

	// Cached non-clean verdicts are not trusted; files are analysed directly.
	cleanPath := filepath.Join(dir, "1.flac")
	subject.Tracks[0] = checks.Track{
		Path: cleanPath,
		Tags: map[string][]string{
			flacdetective.TagVerdict: {"SUSPICIOUS"},
			flacdetective.TagScore:   {"90"},
		},
	}
	findings, err = check.Check(context.Background(), subject)
	require.NoError(t, err)
	assert.Empty(t, findings, "direct analysis says the clean file is authentic")
	assert.Contains(t, readArgs(t, argsLog), cleanPath, "cached suspicious verdict must not skip analysis")

	// A malformed cached score also falls back to direct analysis.
	require.NoError(t, os.Remove(argsLog))
	subject.Tracks[0] = checks.Track{
		Path: cleanPath,
		Tags: map[string][]string{
			flacdetective.TagVerdict: {"AUTHENTIC"},
			flacdetective.TagScore:   {"bogus"},
		},
	}
	findings, err = check.Check(context.Background(), subject)
	require.NoError(t, err)
	assert.Empty(t, findings)
	assert.Contains(t, readArgs(t, argsLog), cleanPath)

	// Force ignores cached clean tags and re-runs analysis, still read-only.
	require.NoError(t, os.Remove(argsLog))
	require.NoError(t, tags.WriteTags(path, map[string][]string{
		flacdetective.TagVerdict: {"AUTHENTIC"},
		flacdetective.TagScore:   {"5"},
	}, 0))
	subject.Tracks[0] = checks.Track{
		Path: path,
		Tags: map[string][]string{
			flacdetective.TagVerdict: {"AUTHENTIC"},
			flacdetective.TagScore:   {"5"},
		},
	}
	forced := checks.NewTranscodeCheck(checks.TranscodeCheckConfig{Force: true})
	findings, err = forced.Check(context.Background(), subject)
	require.NoError(t, err)
	require.Len(t, findings, 1)
	assert.Contains(t, findings[0].Message, "verdict=SUSPICIOUS")
	assert.Contains(t, readArgs(t, argsLog), path)
	fileTags, err := tags.ReadTags(path)
	require.NoError(t, err)
	assert.Equal(t, "AUTHENTIC", normtag.Get(fileTags, flacdetective.TagVerdict))
	assert.Equal(t, "5", normtag.Get(fileTags, flacdetective.TagScore))
}

func TestTranscodeCheckVerboseCleanFindings(t *testing.T) { //nolint:paralleltest // uses t.Setenv
	dir, _ := setupTranscodeTest(t)

	subject := checks.Subject{Dir: dir, Tracks: []checks.Track{{
		Path: filepath.Join(dir, "1.flac"),
		Tags: map[string][]string{},
	}}}

	check := checks.NewTranscodeCheck(checks.TranscodeCheckConfig{Verbose: true})
	findings, err := check.Check(context.Background(), subject)
	require.NoError(t, err)
	require.Len(t, findings, 1)
	assert.Equal(t, checks.SeverityInfo, findings[0].Severity)
	assert.Contains(t, findings[0].Message, "verdict=AUTHENTIC")
	assert.Contains(t, findings[0].Message, "score=5")
}

func TestBuiltinTranscodeCheckOptions(t *testing.T) { //nolint:paralleltest // uses t.Setenv
	dir, argsLog := setupTranscodeTest(t)

	available := checks.BuiltinChecks(checks.BuiltinOptions{
		Transcode: flacdetective.Options{Deep: true, SampleDuration: 15},
	})
	selected, err := checks.Select(available, []string{checks.NameTranscode})
	require.NoError(t, err)
	require.Len(t, selected, 1)

	subjectCheck, ok := selected[0].(checks.SubjectCheck)
	require.True(t, ok)
	findings, err := subjectCheck.Check(context.Background(), checks.Subject{
		Dir:    dir,
		Tracks: []checks.Track{{Path: filepath.Join(dir, "2.flac"), Tags: map[string][]string{}}},
	})
	require.NoError(t, err)
	require.Len(t, findings, 1)
	assert.Contains(t, findings[0].Message, "verdict=SUSPICIOUS")

	args := readArgs(t, argsLog)
	assert.Contains(t, args, "--deep")
	assert.Contains(t, args, "--sample-duration")
	assert.Contains(t, args, "15")
	assert.Contains(t, args, "--workers")
	assert.Contains(t, args, "1")
}

func TestTranscodeCheckContextCancelled(t *testing.T) { //nolint:paralleltest // uses t.Setenv
	dir, argsLog := setupTranscodeTest(t)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	check := checks.NewTranscodeCheck(checks.TranscodeCheckConfig{})
	_, err := check.Check(ctx, checks.Subject{
		Dir:    dir,
		Tracks: []checks.Track{{Path: filepath.Join(dir, "1.flac"), Tags: map[string][]string{}}},
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, context.Canceled), "got %v", err)
	assert.Empty(t, readArgs(t, argsLog))
}

func TestTranscodeCheckConcurrentUse(t *testing.T) { //nolint:paralleltest // uses t.Setenv
	dir, _ := setupTranscodeTest(t)
	flacData, err := os.ReadFile("testdata/empty.flac")
	require.NoError(t, err)

	check := checks.NewTranscodeCheck(checks.TranscodeCheckConfig{})

	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for i := range 4 {
		sub := filepath.Join(dir, fmt.Sprintf("release-%d", i))
		require.NoError(t, os.MkdirAll(sub, 0o755))
		path := filepath.Join(sub, "1.flac")
		require.NoError(t, os.WriteFile(path, flacData, 0o644))

		wg.Add(1)
		go func() {
			defer wg.Done()
			findings, err := check.Check(context.Background(), checks.Subject{
				Dir:    sub,
				Tracks: []checks.Track{{Path: path, Tags: map[string][]string{}}},
			})
			if err != nil {
				errs <- err
				return
			}
			if len(findings) != 0 {
				errs <- fmt.Errorf("unexpected findings: %v", findings)
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
}
