package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"go.senan.xyz/wrtag"
	"go.senan.xyz/wrtag/musicbrainz"
	"go.senan.xyz/wrtag/originfile"
	"go.senan.xyz/wrtag/tags"
	"go.senan.xyz/wrtag/tags/normtag"
)

func runMBUpdate(ctx context.Context, cfg *wrtag.Config, dirs []string, remove, dryRun bool) error {
	localIDs, err := collectLocalReleaseIDs(ctx, dirs)
	if err != nil {
		return fmt.Errorf("collect local releases: %w", err)
	}

	client := &cfg.MusicBrainzUserClient
	collectionID, err := client.ResolveReleaseCollection(ctx, cfg.MusicBrainzCollection)
	if err != nil {
		return fmt.Errorf("resolve collection: %w", err)
	}

	remoteIDs, err := client.CollectionReleases(ctx, collectionID)
	if err != nil {
		return fmt.Errorf("get collection releases: %w", err)
	}
	remoteSet := make(map[string]struct{}, len(remoteIDs))
	for _, id := range remoteIDs {
		remoteSet[id] = struct{}{}
	}

	localSet := make(map[string]struct{}, len(localIDs))
	for _, id := range localIDs {
		localSet[id] = struct{}{}
	}

	var toAdd []string
	for _, id := range localIDs {
		if _, ok := remoteSet[id]; !ok {
			toAdd = append(toAdd, id)
		}
	}

	var toRemove []string
	if remove {
		for _, id := range remoteIDs {
			if _, ok := localSet[id]; !ok {
				toRemove = append(toRemove, id)
			}
		}
		slices.Sort(toRemove)
	}

	if dryRun {
		for _, id := range toAdd {
			slog.InfoContext(ctx, "would add release to collection", "collection", collectionID, "release", id)
		}
		for _, id := range toRemove {
			slog.InfoContext(ctx, "would remove release from collection", "collection", collectionID, "release", id)
		}
		slog.InfoContext(ctx, "collection dry run complete", "collection", collectionID, "add", len(toAdd), "remove", len(toRemove))
		return nil
	}

	if len(toAdd) > 0 {
		if err := client.AddCollectionReleases(ctx, collectionID, toAdd); err != nil {
			return fmt.Errorf("add releases to collection: %w", err)
		}
	}
	if len(toRemove) > 0 {
		if err := client.RemoveCollectionReleases(ctx, collectionID, toRemove); err != nil {
			return fmt.Errorf("remove releases from collection: %w", err)
		}
	}

	slog.InfoContext(ctx, "collection updated", "collection", collectionID, "added", len(toAdd), "removed", len(toRemove))
	return nil
}

func collectLocalReleaseIDs(ctx context.Context, dirs []string) ([]string, error) {
	releaseDirs, err := findReleaseDirs(dirs)
	if err != nil {
		return nil, err
	}

	ids := map[string]struct{}{}
	for _, dir := range releaseDirs {
		_, _, pathTags, err := wrtag.ReadReleaseDir(dir)
		if err != nil {
			if errors.Is(err, wrtag.ErrNoTracks) {
				slog.DebugContext(ctx, "skipping dir without tracks", "path", dir)
				continue
			}
			return nil, fmt.Errorf("read release dir %q: %w", dir, err)
		}
		for _, pt := range pathTags {
			id := strings.ToLower(strings.TrimSpace(normtag.Get(pt.Tags, normtag.MusicBrainzReleaseID)))
			if id == "" {
				continue
			}
			if !musicbrainz.IsUUID(id) {
				slog.WarnContext(ctx, "skipping invalid release id", "path", pt.Path, "release", id)
				continue
			}
			ids[id] = struct{}{}
		}
	}
	return slices.Sorted(maps.Keys(ids)), nil
}

var discDirNamePattern = regexp.MustCompile(`(?i)^(disc|cd|d)[ _-]?\d+$`)

// findReleaseDirs mirrors the release-directory semantics used by imports:
// directories with direct audio are releases, multi-disc parents (origin file,
// shared release identity, or disc directory names) are one release, and an
// explicit disc directory target is promoted to its parent release.
func findReleaseDirs(targets []string) ([]string, error) {
	var dirs []string
	seen := map[string]struct{}{}
	for _, target := range targets {
		target = resolveTargetSymlink(filepath.Clean(target))
		target = promoteDiscDir(target)
		if err := collectReleaseDirs(target, seen, &dirs); err != nil {
			return nil, fmt.Errorf("walk %q: %w", target, err)
		}
	}
	slices.Sort(dirs)
	return dirs, nil
}

func resolveTargetSymlink(path string) string {
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		return path
	}
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	return path
}

func promoteDiscDir(target string) string {
	target = filepath.Clean(target)
	identity, hasAudio, err := directAudioIdentity(target)
	if err != nil || !hasAudio || identity == "" {
		return target
	}
	parent := filepath.Dir(target)
	if parent == target {
		return target
	}
	entries, err := os.ReadDir(parent)
	if err != nil {
		return target
	}
	var sameIdentity int
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		childIdentity, childHasAudio, err := directAudioIdentity(filepath.Join(parent, entry.Name()))
		if err != nil || !childHasAudio {
			continue
		}
		if childIdentity == identity {
			sameIdentity++
		}
	}
	if sameIdentity > 1 {
		return parent
	}
	return target
}

func collectReleaseDirs(dir string, seen map[string]struct{}, dirs *[]string) error {
	dir = filepath.Clean(dir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}

	var (
		hasAudioDirect bool
		hasDirectFile  bool
		childDirs      []string
	)
	for _, entry := range entries {
		path := filepath.Join(dir, entry.Name())
		if entry.IsDir() {
			childDirs = append(childDirs, path)
			continue
		}
		if entry.Type().IsRegular() {
			hasDirectFile = true
			if tags.CanRead(path) {
				hasAudioDirect = true
			}
		}
	}

	if hasAudioDirect {
		addReleaseDir(dir, seen, dirs)
		return nil
	}
	if len(childDirs) == 0 {
		if hasDirectFile {
			addReleaseDir(dir, seen, dirs)
		}
		return nil
	}

	var (
		numAudioChildren int
		audioChildNames  []string
		identities       = map[string]int{}
	)
	for _, child := range childDirs {
		identity, hasAudio, err := directAudioIdentity(child)
		if err != nil {
			return err
		}
		if !hasAudio {
			continue
		}
		numAudioChildren++
		audioChildNames = append(audioChildNames, filepath.Base(child))
		if identity != "" {
			identities[identity]++
		}
	}
	if numAudioChildren == 0 {
		for _, child := range childDirs {
			if err := collectReleaseDirs(child, seen, dirs); err != nil {
				return err
			}
		}
		return nil
	}

	if origin, err := originfile.Find(dir); err == nil && origin != nil {
		addReleaseDir(dir, seen, dirs)
		return nil
	}
	for _, count := range identities {
		if count > 1 {
			addReleaseDir(dir, seen, dirs)
			return nil
		}
	}
	if numAudioChildren > 1 && allDiscDirNames(audioChildNames) {
		addReleaseDir(dir, seen, dirs)
		return nil
	}

	for _, child := range childDirs {
		// Child directories without audio alongside release audio children are
		// artwork/metadata folders, not separate releases.
		if !hasDirectAudio(child) && numAudioChildren > 0 && !hasSubdirs(child) {
			continue
		}
		if err := collectReleaseDirs(child, seen, dirs); err != nil {
			return err
		}
	}
	return nil
}

func allDiscDirNames(names []string) bool {
	for _, name := range names {
		if !discDirNamePattern.MatchString(name) {
			return false
		}
	}
	return len(names) > 0
}

// directAudioIdentity returns the release identity of the first tagged audio
// file directly in dir, if dir has any readable audio files. Tag read errors
// are ignored during discovery and reported later when reading the release.
func directAudioIdentity(dir string) (identity string, hasAudio bool, err error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", false, err
	}
	for _, entry := range entries {
		if !entry.Type().IsRegular() {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		if !tags.CanRead(path) {
			continue
		}
		hasAudio = true
		t, tagErr := tags.ReadTags(path)
		if tagErr != nil {
			continue
		}
		if mbid := strings.ToLower(strings.TrimSpace(normtag.Get(t, normtag.MusicBrainzReleaseID))); mbid != "" {
			return "mbid:" + mbid, true, nil
		}
		album := normtag.Get(t, normtag.Album)
		artist := cmp.Or(normtag.Get(t, normtag.AlbumArtist), normtag.Get(t, normtag.Artist))
		if album != "" && artist != "" {
			return "album:" + album + "\x00" + artist, true, nil
		}
	}
	return "", hasAudio, nil
}

func hasDirectAudio(dir string) bool {
	_, hasAudio, err := directAudioIdentity(dir)
	return err == nil && hasAudio
}

func hasSubdirs(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if entry.IsDir() {
			return true
		}
	}
	return false
}

func addReleaseDir(dir string, seen map[string]struct{}, dirs *[]string) {
	if _, ok := seen[dir]; ok {
		return
	}
	seen[dir] = struct{}{}
	*dirs = append(*dirs, dir)
}
