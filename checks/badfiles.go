package checks

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"go.senan.xyz/wrtag/coverparse"
	"go.senan.xyz/wrtag/tags"
)

// NameBadfiles is the badfiles check name.
const NameBadfiles = "badfiles"

const defaultBadfilesTimeout = 30 * time.Second

var defaultBadfilesCommands = map[string][]string{
	".flac": {"flac", "--test", "--warnings-as-errors", "--silent"},
	".mp3":  {"mp3val"},
}

// BadfilesCheckConfig configures a badfiles check.
type BadfilesCheckConfig struct {
	// Commands maps a file extension (with or without a leading dot) to an
	// external checker command. The file path is appended as the last argument.
	// Commands override the default mp3val and flac checkers.
	Commands map[string][]string
	// Timeout is the per-file checker timeout. Defaults to 30s.
	Timeout time.Duration
	// KeepFiles holds keep-file glob patterns whose matching files are ignored.
	KeepFiles map[string]struct{}
}

// BadfilesCheck reports corrupt audio files using external checkers.
//
// BadfilesCheck is safe for concurrent use from checks.Run workers. Files
// within a single subject are checked sequentially; missing checker findings
// are deduplicated per instance.
type BadfilesCheck struct {
	commands     map[string][]string
	timeout      time.Duration
	keepPatterns []string

	mu            sync.Mutex
	missingLogged map[string]struct{}
}

// NewBadfilesCheck returns a badfiles check.
func NewBadfilesCheck(cfg BadfilesCheckConfig) *BadfilesCheck {
	if cfg.Timeout <= 0 {
		cfg.Timeout = defaultBadfilesTimeout
	}

	commands := make(map[string][]string, len(defaultBadfilesCommands)+len(cfg.Commands))
	for ext, cmd := range defaultBadfilesCommands {
		if len(cmd) == 0 {
			continue
		}
		commands[normalizeExtension(ext)] = slices.Clone(cmd)
	}
	for ext, cmd := range cfg.Commands {
		ext = normalizeExtension(ext)
		if ext == "" || len(cmd) == 0 {
			continue
		}
		commands[ext] = slices.Clone(cmd)
	}

	return &BadfilesCheck{
		commands:      commands,
		timeout:       cfg.Timeout,
		keepPatterns:  sortedKeepPatterns(cfg.KeepFiles),
		missingLogged: map[string]struct{}{},
	}
}

func (c *BadfilesCheck) Name() string { return NameBadfiles }

func (c *BadfilesCheck) Check(ctx context.Context, subject Subject) ([]Finding, error) {
	kept, err := resolveKeepFiles(subject.Dir, c.keepPatterns)
	if err != nil {
		return nil, err
	}
	paths := badfilesCandidatePaths(subject, kept)
	if len(paths) == 0 {
		return nil, nil
	}

	var findings []Finding
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		ext := normalizeExtension(filepath.Ext(path))
		argv, ok := c.commands[ext]
		if !ok {
			if c.noteMissing("ext:" + ext) {
				findings = append(findings, Finding{
					Check:    c.Name(),
					Severity: SeverityInfo,
					Path:     path,
					Message:  fmt.Sprintf("no checker configured for %s", ext),
					Data:     map[string]any{"extension": ext},
				})
			}
			continue
		}
		if _, err := exec.LookPath(argv[0]); err != nil {
			if c.noteMissing("bin:" + argv[0]) {
				findings = append(findings, Finding{
					Check:    c.Name(),
					Severity: SeverityInfo,
					Path:     path,
					Message:  fmt.Sprintf("checker not found: %s", argv[0]),
					Data:     map[string]any{"checker": argv[0], "extension": ext},
				})
			}
			continue
		}

		finding, err := c.checkFile(ctx, path, argv)
		if err != nil {
			return nil, err
		}
		if finding != nil {
			findings = append(findings, *finding)
		}
	}
	return findings, nil
}

func (c *BadfilesCheck) checkFile(ctx context.Context, path string, checkerArgv []string) (*Finding, error) {
	fileCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	argv := slices.Clone(checkerArgv)
	argv = append(argv, path)
	cmd := exec.CommandContext(fileCtx, argv[0], argv[1:]...)
	cmd.WaitDelay = min(time.Second, c.timeout)
	outBytes, err := cmd.CombinedOutput()
	out := strings.TrimSpace(string(outBytes))

	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}
	checker := argv[0]
	if errors.Is(fileCtx.Err(), context.DeadlineExceeded) {
		message := fmt.Sprintf("corrupt file: checker timed out after %s", c.timeout)
		if out != "" {
			message += ": " + out
		}
		finding := badfilesFinding(path, checker, -1, out, message, SeverityError, true)
		return &finding, nil
	}

	if err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			finding := Finding{
				Check:    c.Name(),
				Severity: SeverityInfo,
				Path:     path,
				Message:  fmt.Sprintf("checker failed to run: %s: %v", checker, err),
				Data:     map[string]any{"checker": checker, "output": out},
			}
			return &finding, nil
		}
		message := "corrupt file"
		if out != "" {
			message += ": " + out
		} else {
			message += ": " + err.Error()
		}
		finding := badfilesFinding(path, checker, exitErr.ExitCode(), out, message, SeverityError, false)
		return &finding, nil
	}

	warnings := badfilesWarningLines(out)
	if len(warnings) > 0 {
		message := "corrupt file: " + strings.Join(warnings, "; ")
		finding := badfilesFinding(path, checker, 0, out, message, SeverityWarning, false)
		finding.Data["warnings"] = warnings
		return &finding, nil
	}
	return nil, nil
}

func badfilesFinding(path, checker string, exitCode int, output, message string, severity Severity, timedOut bool) Finding {
	data := map[string]any{
		"checker":   checker,
		"exit_code": exitCode,
		"output":    output,
	}
	if timedOut {
		data["timed_out"] = true
	}
	return Finding{
		Check:    NameBadfiles,
		Severity: severity,
		Path:     path,
		Message:  message,
		Data:     data,
	}
}

func badfilesWarningLines(output string) []string {
	var warnings []string
	for line := range strings.SplitSeq(output, "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if strings.HasPrefix(strings.ToUpper(line), "WARNING:") {
			warnings = append(warnings, line)
		}
	}
	return warnings
}

func (c *BadfilesCheck) noteMissing(key string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.missingLogged == nil {
		c.missingLogged = map[string]struct{}{}
	}
	if _, ok := c.missingLogged[key]; ok {
		return false
	}
	c.missingLogged[key] = struct{}{}
	return true
}

func normalizeExtension(ext string) string {
	ext = strings.ToLower(strings.TrimSpace(ext))
	if ext != "" && !strings.HasPrefix(ext, ".") {
		ext = "." + ext
	}
	return ext
}

func badfilesCandidatePaths(subject Subject, kept map[string]struct{}) []string {
	seen := map[string]struct{}{}
	var paths []string
	add := func(path string) {
		if path == "" {
			return
		}
		path = filepath.Clean(path)
		if !tags.CanRead(path) {
			return
		}
		if coverparse.IsCover(path) {
			return
		}
		if _, ok := kept[path]; ok {
			return
		}
		if _, ok := seen[path]; ok {
			return
		}
		seen[path] = struct{}{}
		paths = append(paths, path)
	}
	for _, path := range subject.Files {
		add(path)
	}
	for _, track := range subject.Tracks {
		add(track.Path)
	}
	slices.Sort(paths)
	return paths
}
