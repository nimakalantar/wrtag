package checks

import (
	"context"
	"errors"
	"sync"

	"go.senan.xyz/wrtag/musicbrainz"
)

// ReleaseGetter fetches a MusicBrainz release by ID.
type ReleaseGetter interface {
	GetRelease(ctx context.Context, mbid string) (*musicbrainz.Release, error)
}

type releaseCall struct {
	done    chan struct{}
	release *musicbrainz.Release
	err     error
}

// releaseCache caches successful release lookups and deduplicates concurrent
// in-flight lookups for the same ID. Errors are shared with current waiters
// without being cached permanently.
type releaseCache struct {
	getter ReleaseGetter

	mu       sync.Mutex
	cache    map[string]*musicbrainz.Release
	inflight map[string]*releaseCall
}

func newReleaseCache(getter ReleaseGetter) *releaseCache {
	return &releaseCache{
		getter:   getter,
		cache:    map[string]*musicbrainz.Release{},
		inflight: map[string]*releaseCall{},
	}
}

func cachedReleaseGetter(getter ReleaseGetter) ReleaseGetter {
	if getter == nil {
		return nil
	}
	if _, ok := getter.(*releaseCache); ok {
		return getter
	}
	return newReleaseCache(getter)
}

func (c *releaseCache) GetRelease(ctx context.Context, mbid string) (*musicbrainz.Release, error) {
	if c.getter == nil {
		return nil, errors.New("no release getter configured")
	}

	c.mu.Lock()
	if release, ok := c.cache[mbid]; ok {
		c.mu.Unlock()
		return release, nil
	}
	if call, ok := c.inflight[mbid]; ok {
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-call.done:
			return call.release, call.err
		}
	}
	if c.inflight == nil {
		c.inflight = map[string]*releaseCall{}
	}
	call := &releaseCall{done: make(chan struct{})}
	c.inflight[mbid] = call
	c.mu.Unlock()

	release, err := c.getter.GetRelease(ctx, mbid)

	c.mu.Lock()
	call.release, call.err = release, err
	if err == nil {
		if c.cache == nil {
			c.cache = map[string]*musicbrainz.Release{}
		}
		c.cache[mbid] = release
	}
	delete(c.inflight, mbid)
	close(call.done)
	c.mu.Unlock()
	return release, err
}
