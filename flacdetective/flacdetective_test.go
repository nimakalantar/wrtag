package flacdetective

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOptionsValidate(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		opts    Options
		wantErr string
	}{
		{
			name: "default",
			opts: DefaultOptions(),
		},
		{
			name: "deep and custom duration",
			opts: Options{Deep: true, SampleDuration: 15},
		},
		{
			name: "fractional duration",
			opts: Options{SampleDuration: 12.5},
		},
		{
			name: "minimum duration",
			opts: Options{SampleDuration: MinSampleDuration},
		},
		{
			name: "maximum duration",
			opts: Options{SampleDuration: MaxSampleDuration},
		},
		{
			name:    "zero duration",
			opts:    Options{},
			wantErr: "sample duration must be between 5 and 120",
		},
		{
			name:    "duration too low",
			opts:    Options{SampleDuration: 4},
			wantErr: "sample duration must be between 5 and 120",
		},
		{
			name:    "duration too high",
			opts:    Options{SampleDuration: 121},
			wantErr: "sample duration must be between 5 and 120",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			err := test.opts.Validate()
			if test.wantErr != "" {
				require.ErrorContains(t, err, test.wantErr)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestAnalysableFormats(t *testing.T) {
	t.Parallel()

	tests := []struct {
		format     string
		innerCodec string
		want       bool
	}{
		{format: "flac", want: true},
		{format: "FLAC", want: true},
		{format: "wav", want: true},
		{format: "ape", want: true},
		{format: "mp4", innerCodec: "alac", want: true},
		{format: "mp4", innerCodec: "ALAC", want: true},
		{format: "mp4", innerCodec: "aac", want: false},
		{format: "mpeg", want: false},
		{format: "ogg", innerCodec: "vorbis", want: false},
	}
	for _, test := range tests {
		got := isAnalysableFormat(test.format, test.innerCodec)
		assert.Equal(t, test.want, got, "format=%q codec=%q", test.format, test.innerCodec)
	}
}

func TestIsAnalysable(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	flac := filepath.Join(dir, "track.flac")
	mp3 := filepath.Join(dir, "track.mp3")

	flacData, err := os.ReadFile("../checks/testdata/empty.flac")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(flac, flacData, 0o644))

	mp3Data, err := os.ReadFile("../cmd/wrtag/testdata/empty.mp3")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(mp3, mp3Data, 0o644))

	assert.True(t, IsAnalysable(flac))
	assert.False(t, IsAnalysable(mp3))
	assert.False(t, IsAnalysable(filepath.Join(dir, "missing.flac")))
	assert.False(t, IsAnalysable(filepath.Join(dir, "notes.txt")))
}

func TestAnalyse(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	argsLog := filepath.Join(dir, "args.log")

	paths := []string{
		filepath.Join(dir, "1.flac"),
		filepath.Join(dir, "2.flac"),
		filepath.Join(dir, "3.flac"),
	}
	for _, path := range paths {
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte("flac"), 0o644))
	}

	script := filepath.Join(dir, "flac-detective")
	require.NoError(t, os.WriteFile(script, []byte(fmt.Sprintf(`#!/bin/sh
printf '%%s\n' "$@" > "%s"
printf '{"results":['
first=1
for f in "$@"; do
	if [ -f "$f" ]; then
		case "${f##*/}" in
		2.flac) verdict=SUSPICIOUS; score=60; reason="Probable transcoding" ;;
		3.flac) verdict=FAKE_CERTAIN; score=100; reason="Transcoding confirmed" ;;
		*) verdict=AUTHENTIC; score=5; reason="Authentic file" ;;
		esac
		if [ $first -eq 0 ]; then printf ','; fi
		first=0
		printf '{"filepath":"%%s","verdict":"%%s","score":%%s,"reason":"%%s"}' "$f" "$verdict" "$score" "$reason"
	fi
done
printf ']}\n'
`, argsLog)), 0o755))

	analyzer := &Analyzer{Options: Options{Deep: true, SampleDuration: 15}, Command: script}
	results, err := analyzer.Analyse(context.Background(), paths)
	require.NoError(t, err)
	require.Len(t, results, 3)

	assert.Equal(t, paths[0], results[0].Filepath)
	assert.Equal(t, VerdictAuthentic, results[0].Verdict)
	assert.False(t, results[0].Suspicious())
	assert.Equal(t, "5", results[0].ScoreString())

	assert.Equal(t, paths[1], results[1].Filepath)
	assert.Equal(t, VerdictSuspicious, results[1].Verdict)
	assert.True(t, results[1].Suspicious())
	assert.Equal(t, 60.0, results[1].Score)
	assert.Equal(t, "Probable transcoding", results[1].Reason)

	assert.Equal(t, VerdictFakeCertain, results[2].Verdict)
	assert.True(t, results[2].Suspicious())

	argsData, err := os.ReadFile(argsLog)
	require.NoError(t, err)
	args := strings.Split(strings.TrimSpace(string(argsData)), "\n")
	assert.Contains(t, args, "--format")
	assert.Contains(t, args, "json")
	assert.Contains(t, args, "--deep")
	assert.Contains(t, args, "--sample-duration")
	assert.Contains(t, args, "15")
	assert.Contains(t, args, "--workers")
	assert.Contains(t, args, "1")
	for _, path := range paths {
		assert.Contains(t, args, path)
	}
}

func TestAnalyseEmptyPathsDoesNotRunCommand(t *testing.T) {
	t.Parallel()

	analyzer := &Analyzer{Command: "/does/not/exist"}
	results, err := analyzer.Analyse(context.Background(), nil)
	require.NoError(t, err)
	assert.Empty(t, results)
}

func TestAnalyseContextCancelled(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := filepath.Join(dir, "1.flac")
	require.NoError(t, os.WriteFile(path, []byte("flac"), 0o644))

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	analyzer := &Analyzer{Command: "/does/not/exist"}
	_, err := analyzer.Analyse(ctx, []string{path})
	require.Error(t, err)
	assert.True(t, errors.Is(err, context.Canceled), "got %v", err)
}

func TestAnalyseErrors(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := filepath.Join(dir, "1.flac")
	require.NoError(t, os.WriteFile(path, []byte("flac"), 0o644))

	t.Run("non-zero exit", func(t *testing.T) {
		t.Parallel()
		script := filepath.Join(dir, "fail")
		require.NoError(t, os.WriteFile(script, []byte("#!/bin/sh\necho broken >&2\nexit 1\n"), 0o755))

		analyzer := &Analyzer{Command: script}
		_, err := analyzer.Analyse(context.Background(), []string{path})
		require.Error(t, err)
		assert.ErrorContains(t, err, "broken")
	})

	t.Run("bad json", func(t *testing.T) {
		t.Parallel()
		script := filepath.Join(dir, "bad-json")
		require.NoError(t, os.WriteFile(script, []byte("#!/bin/sh\necho not-json\n"), 0o755))

		analyzer := &Analyzer{Command: script}
		_, err := analyzer.Analyse(context.Background(), []string{path})
		require.Error(t, err)
		assert.ErrorContains(t, err, "decode output")
	})
}
