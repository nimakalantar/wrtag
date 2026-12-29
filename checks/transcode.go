package checks

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"go.senan.xyz/wrtag/flacdetective"
	"go.senan.xyz/wrtag/tags/normtag"
)

// NameTranscode is the transcode check name.
const NameTranscode = "transcode"

// TranscodeCheckConfig configures a transcode check.
type TranscodeCheckConfig struct {
	Options flacdetective.Options
	// Force ignores cached clean FLACDETECTIVE verdict tags and always
	// analyses files. Cached tags are only trusted when they are clean and
	// Force is false.
	Force bool
	// Verbose emits informational findings for clean files.
	Verbose bool
}

// TranscodeCheck reports lossy-to-lossless transcodes using flac-detective.
//
// TranscodeCheck is read-only: lint never writes FLACDETECTIVE verdict tags or
// modifies audio files. Cached clean verdict tags may be reused to skip
// analysis when Force is false; all other files are analysed directly.
type TranscodeCheck struct {
	config TranscodeCheckConfig
}

// NewTranscodeCheck returns a transcode check. A zero SampleDuration uses
// flacdetective.DefaultSampleDuration.
func NewTranscodeCheck(cfg TranscodeCheckConfig) *TranscodeCheck {
	if cfg.Options.SampleDuration == 0 {
		cfg.Options.SampleDuration = flacdetective.DefaultSampleDuration
	}
	return &TranscodeCheck{config: cfg}
}

func (c *TranscodeCheck) Name() string { return NameTranscode }

func (c *TranscodeCheck) Check(ctx context.Context, subject Subject) ([]Finding, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	var candidates []string
	var toAnalyse []string
	cached := map[string]flacdetective.Result{}
	seen := map[string]struct{}{}

	for _, track := range subject.Tracks {
		path := filepath.Clean(track.Path)
		if _, ok := seen[path]; ok {
			continue
		}
		seen[path] = struct{}{}

		if !flacdetective.IsAnalysable(path) {
			continue
		}

		if r, ok := cachedCleanResult(track); ok && !c.config.Force {
			cached[path] = r
		} else {
			toAnalyse = append(toAnalyse, path)
		}
		candidates = append(candidates, path)
	}

	analyzer := flacdetective.NewAnalyzer(c.config.Options)
	results, err := analyzer.Analyse(ctx, toAnalyse)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, err
	}
	analysed := make(map[string]flacdetective.Result, len(results))
	for _, r := range results {
		analysed[filepath.Clean(r.Filepath)] = r
	}

	var findings []Finding
	for _, path := range candidates {
		r, ok := cached[path]
		if !ok {
			r, ok = analysed[path]
		}
		if !ok {
			continue
		}

		if r.Suspicious() {
			findings = append(findings, transcodeFinding(path, r))
		} else if c.config.Verbose {
			findings = append(findings, transcodeVerboseFinding(path, r))
		}
	}
	SortFindings(findings)
	return findings, nil
}

func cachedCleanResult(track Track) (flacdetective.Result, bool) {
	verdict := strings.ToUpper(strings.TrimSpace(normtag.Get(track.Tags, flacdetective.TagVerdict)))
	if verdict != flacdetective.VerdictAuthentic {
		return flacdetective.Result{}, false
	}

	var score float64
	if scoreStr := strings.TrimSpace(normtag.Get(track.Tags, flacdetective.TagScore)); scoreStr != "" {
		v, err := strconv.ParseFloat(scoreStr, 64)
		if err != nil {
			return flacdetective.Result{}, false
		}
		score = v
	}

	return flacdetective.Result{
		Filepath: track.Path,
		Verdict:  verdict,
		Score:    score,
	}, true
}

func transcodeFinding(path string, r flacdetective.Result) Finding {
	severity := SeverityWarning
	if strings.EqualFold(r.Verdict, flacdetective.VerdictFakeCertain) {
		severity = SeverityError
	}
	message := fmt.Sprintf("possible transcode: verdict=%s score=%s", r.Verdict, r.ScoreString())
	if r.Reason != "" {
		message += ": " + r.Reason
	}
	return Finding{
		Check:    NameTranscode,
		Severity: severity,
		Path:     path,
		Message:  message,
		Data: map[string]any{
			"verdict": r.Verdict,
			"score":   r.Score,
			"reason":  r.Reason,
		},
	}
}

func transcodeVerboseFinding(path string, r flacdetective.Result) Finding {
	message := fmt.Sprintf("flac-detective verdict=%s score=%s", r.Verdict, r.ScoreString())
	if r.Reason != "" {
		message += ": " + r.Reason
	}
	return Finding{
		Check:    NameTranscode,
		Severity: SeverityInfo,
		Path:     path,
		Message:  message,
		Data: map[string]any{
			"verdict": r.Verdict,
			"score":   r.Score,
			"reason":  r.Reason,
		},
	}
}
