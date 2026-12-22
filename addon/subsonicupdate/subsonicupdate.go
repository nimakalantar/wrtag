package subsonicupdate

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"go.senan.xyz/wrtag/addon"
)

func init() {
	addon.Register("subsonicupdate", NewSubsonicUpdateAddon)
}

// Addon triggers a Subsonic library scan once per imported batch.
type Addon struct {
	mu       sync.Mutex
	dirty    bool
	services addon.Services
}

func NewSubsonicUpdateAddon(conf string) (*Addon, error) {
	if strings.TrimSpace(conf) != "" {
		return nil, fmt.Errorf("unknown option %q", conf)
	}
	return &Addon{}, nil
}

func (a *Addon) Check() error {
	return nil
}

func (a *Addon) Configure(services addon.Services) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.services = services
}

func (a *Addon) ProcessRelease(ctx context.Context, cover string, paths []string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.dirty = true
	return nil
}

func (a *Addon) Flush(ctx context.Context) error {
	a.mu.Lock()
	dirty := a.dirty
	a.dirty = false
	services := a.services
	a.mu.Unlock()

	if !dirty {
		return nil
	}
	if services.Subsonic == nil {
		return errors.New("subsonicupdate addon not configured")
	}
	return services.Subsonic.StartScan(ctx)
}

func (a *Addon) String() string {
	return "subsonicupdate"
}
