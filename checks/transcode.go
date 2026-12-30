package checks

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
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
	if reason := formatTranscodeReason(r.Reason); reason != "" {
		message += ": " + reason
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
	if reason := formatTranscodeReason(r.Reason); reason != "" {
		message += ": " + reason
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

// transcodeRuleLabels maps flac-detective's short rule codes to readable
// labels. Priority controls the order groups appear in: scoring evidence
// first, then witnesses that carry no points, then protective checks.
var transcodeRuleLabels = map[string]struct {
	label    string
	priority int
}{
	"R1":    {"MP3 bitrate", 0},
	"R2":    {"cutoff", 0},
	"R3":    {"MP3 bitrate", 0},
	"R4":    {"24-bit source", 0},
	"R5":    {"bitrate variance", 2},
	"R6":    {"high-quality check", 2},
	"R7-P1": {"silence", 0},
	"R7-P2": {"silence", 0},
	"R7-P3": {"silence", 0},
	"R8":    {"Nyquist check", 2},
	"R10":   {"segment consistency", 0},
	"R11A":  {"cassette check", 2},
	"R11B":  {"cassette check", 2},
	"R12":   {"classifier", 0},
	"R13":   {"frame grid", 0},
	"R14":   {"temporal witness", 1},
	"R15":   {"stereo witness", 1},
	"R16":   {"MP3 granule witness", 1},
	"R17":   {"band replication", 0},
	"R18":   {"stereo witness", 1},
}

// formatTranscodeReason turns flac-detective's pipe-separated rule reason into
// readable clauses with repeated rule labels merged together.
func formatTranscodeReason(reason string) string {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return ""
	}

	type group struct {
		label    string
		priority int
		details  []string
	}
	groups := make([]*group, 0)
	byLabel := make(map[string]int, len(transcodeRuleLabels))
	add := func(label, detail string, priority int) {
		detail = strings.TrimSpace(detail)
		if detail == "" {
			return
		}
		if idx, ok := byLabel[label]; ok && label != "" {
			groups[idx].details = append(groups[idx].details, detail)
			return
		}
		i := len(groups)
		if label != "" {
			byLabel[label] = i
		}
		groups = append(groups, &group{label: label, priority: priority, details: []string{detail}})
	}

	for _, raw := range strings.Split(reason, " | ") {
		item := strings.TrimSpace(raw)
		if item == "" {
			continue
		}
		if after, ok := strings.CutPrefix(item, "Constant MP3 bitrate detected (Spectral): "); ok {
			add("MP3 bitrate", "constant spectral bitrate "+after, 0)
			continue
		}
		code, detail, ok := splitTranscodeRuleReason(item)
		if !ok {
			add("", item, 2)
			continue
		}
		detail = strings.TrimSuffix(detail, " — independent witness, no points")
		if rule, ok := transcodeRuleLabels[code]; ok {
			add(rule.label, detail, rule.priority)
		} else {
			add(code, detail, 0)
		}
	}

	sort.SliceStable(groups, func(i, j int) bool {
		return groups[i].priority < groups[j].priority
	})
	parts := make([]string, 0, len(groups))
	for _, g := range groups {
		details := strings.Join(g.details, " / ")
		if g.label == "" {
			parts = append(parts, details)
		} else {
			parts = append(parts, g.label+": "+details)
		}
	}
	return strings.Join(parts, "; ")
}

// splitTranscodeRuleReason splits a leading flac-detective rule code such as
// "R1: ...", "R11A: ..." or "R7-P1: ..." from the rest of the reason.
func splitTranscodeRuleReason(item string) (code, detail string, ok bool) {
	colon := strings.IndexByte(item, ':')
	if colon < 2 || item[0] != 'R' {
		return "", "", false
	}
	rawCode := item[1:colon]
	if rawCode == "" {
		return "", "", false
	}
	digits := 0
	for i := 0; i < len(rawCode); i++ {
		switch c := rawCode[i]; {
		case c >= '0' && c <= '9':
			digits++
		case c >= 'A' && c <= 'Z':
			if i == 0 {
				return "", "", false
			}
		case c == '-':
			if i == 0 || i == len(rawCode)-1 {
				return "", "", false
			}
		default:
			return "", "", false
		}
	}
	if digits == 0 {
		return "", "", false
	}
	return "R" + rawCode, strings.TrimSpace(item[colon+1:]), true
}
