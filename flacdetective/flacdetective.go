// Package flacdetective wraps the flac-detective command to detect lossy audio
// transcoded to a lossless container.
package flacdetective

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"go.senan.xyz/wrtag/tags"
)

const (
	// Command is the external program name.
	Command = "flac-detective"

	// TagVerdict and TagScore are the flexible attributes written by
	// flac-detective's beets plugin. They are read as a cache by the transcode
	// check and are never written by lint.
	TagVerdict = "FLACDETECTIVE_VERDICT"
	TagScore   = "FLACDETECTIVE_SCORE"

	// VerdictAuthentic marks a file flac-detective considers authentic.
	VerdictAuthentic = "AUTHENTIC"
	// VerdictSuspicious marks a file that may be a transcode.
	VerdictSuspicious = "SUSPICIOUS"
	// VerdictFakeCertain marks a file flac-detective considers a transcode.
	VerdictFakeCertain = "FAKE_CERTAIN"

	// DefaultSampleDuration is the default number of seconds analysed.
	DefaultSampleDuration = 30
	// MinSampleDuration is the minimum allowed sample duration in seconds.
	MinSampleDuration = 5
	// MaxSampleDuration is the maximum allowed sample duration in seconds.
	MaxSampleDuration = 120
)

// Options configures analysis.
type Options struct {
	Deep           bool
	SampleDuration float64
}

// DefaultOptions returns the default analysis options.
func DefaultOptions() Options {
	return Options{SampleDuration: DefaultSampleDuration}
}

// Validate reports whether the options are usable.
func (o Options) Validate() error {
	if math.IsNaN(o.SampleDuration) || math.IsInf(o.SampleDuration, 0) ||
		o.SampleDuration < MinSampleDuration || o.SampleDuration > MaxSampleDuration {
		return fmt.Errorf("sample duration must be between %d and %d", MinSampleDuration, MaxSampleDuration)
	}
	return nil
}

func (o Options) withDefaults() Options {
	if o.SampleDuration == 0 {
		o.SampleDuration = DefaultSampleDuration
	}
	return o
}

// Result is one flac-detective verdict for a file.
type Result struct {
	Filepath string  `json:"filepath"`
	Verdict  string  `json:"verdict"`
	Score    float64 `json:"score"`
	Reason   string  `json:"reason"`
}

// Suspicious reports whether the verdict needs attention.
func (r Result) Suspicious() bool {
	return strings.EqualFold(r.Verdict, VerdictSuspicious) ||
		strings.EqualFold(r.Verdict, VerdictFakeCertain)
}

// ScoreString formats the score for findings and cached tags.
func (r Result) ScoreString() string {
	return strconv.FormatFloat(r.Score, 'f', -1, 64)
}

// Analyzer runs flac-detective over files.
//
// Analyse runs one flac-detective process at a time with --workers 1, so it
// must not be combined with an internal worker pool. Callers such as the lint
// runner already parallelize releases; concurrent Analyzers stay bounded by
// that outer concurrency.
type Analyzer struct {
	Options Options
	Command string
}

// NewAnalyzer returns an analyzer for the given options.
func NewAnalyzer(opts Options) *Analyzer {
	return &Analyzer{Options: opts.withDefaults(), Command: Command}
}

// Analyse runs flac-detective over paths and returns results in input order.
// Files without a result are skipped with a warning.
func (a *Analyzer) Analyse(ctx context.Context, paths []string) ([]Result, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(paths) == 0 {
		return nil, nil
	}

	workDir, err := os.MkdirTemp("", "wrtag-flacdetective-*")
	if err != nil {
		return nil, fmt.Errorf("create work dir: %w", err)
	}
	defer os.RemoveAll(workDir) //nolint:errcheck

	opts := a.Options.withDefaults()
	if err := opts.Validate(); err != nil {
		return nil, err
	}

	command := a.Command
	if command == "" {
		command = Command
	}

	args := []string{
		"--format", "json",
		"--no-update-check",
		"--no-cache",
		"--workers", "1",
		"--work-dir", workDir,
	}
	if opts.Deep {
		args = append(args, "--deep")
	}
	if opts.SampleDuration != DefaultSampleDuration {
		args = append(args, "--sample-duration", strconv.FormatFloat(opts.SampleDuration, 'f', -1, 64))
	}
	args = append(args, paths...)

	cmd := exec.CommandContext(ctx, command, args...) //nolint:gosec // args are fixed options and file paths

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	slog.DebugContext(ctx, "starting subprocess", "command", cmd.Args)

	if err := cmd.Run(); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, fmt.Errorf("run %s: %w", command, ctxErr)
		}
		return nil, fmt.Errorf("run %s: %w: %s", command, err, strings.TrimSpace(stderr.String()))
	}

	var report struct {
		Results []Result `json:"results"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		return nil, fmt.Errorf("decode output: %w", err)
	}

	byPath := make(map[string]Result, len(report.Results))
	for _, r := range report.Results {
		r.Verdict = strings.ToUpper(strings.TrimSpace(r.Verdict))
		byPath[filepath.Clean(r.Filepath)] = r
	}

	results := make([]Result, 0, len(paths))
	for _, path := range paths {
		r, ok := byPath[filepath.Clean(path)]
		if !ok {
			slog.WarnContext(ctx, "no result from flac-detective", "path", path)
			continue
		}
		r.Filepath = path
		results = append(results, r)
	}
	return results, nil
}

// IsAnalysable reports whether the file is in a lossless container
// flac-detective can judge. This mirrors the beets plugin's ANALYSABLE_FORMATS.
func IsAnalysable(path string) bool {
	props, err := tags.ReadProperties(path)
	if err != nil {
		return false
	}
	return isAnalysableFormat(props.Format, props.InnerCodec)
}

func isAnalysableFormat(format, innerCodec string) bool {
	switch strings.ToLower(format) {
	case "flac", "wav", "ape":
		return true
	case "mp4":
		return strings.EqualFold(innerCodec, "alac")
	default:
		return false
	}
}
