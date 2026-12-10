package service

import (
	"context"
	"time"

	"github.com/daemonx666/code-speed/internal/icloudsync"
	"github.com/daemonx666/code-speed/internal/monitor"
	"github.com/daemonx666/code-speed/internal/settings"
)

const icloudInterval = time.Minute

func (s *Service) signalICloud() {
	select {
	case s.icloudWake <- struct{}{}:
	default:
	}
}

// RequestICloudSync queues a refresh without blocking the panel on iCloud
// I/O. The worker checks the setting again before starting the pass.
func (s *Service) RequestICloudSync() bool {
	if !settings.ICloudSupported() || !s.Settings().ICloudSync {
		return false
	}
	s.signalICloud()
	return true
}

func (s *Service) runICloud(ctx context.Context, m *monitor.Monitor) {
	ticks := time.NewTicker(icloudInterval)
	defer ticks.Stop()
	for ctx.Err() == nil {
		s.syncICloud(ctx, m)
		select {
		case <-ctx.Done():
			return
		case <-ticks.C:
		case <-s.icloudWake:
		}
	}
}

func (s *Service) syncICloud(ctx context.Context, m *monitor.Monitor) {
	s.mu.Lock()
	if ctx.Err() != nil || s.mon != m || !s.settings.ICloudSync {
		s.mu.Unlock()
		return
	}
	syncCtx, cancel := context.WithCancel(ctx)
	s.icloudCancel = cancel
	s.mu.Unlock()
	defer cancel()

	now := time.Now()
	s.icloud.Sync(syncCtx, m.Engine.DeviceUsage(now), now)
}

func (s *Service) ICloudUsage(from, to string) icloudsync.View {
	supported := settings.ICloudSupported()
	if !supported || !s.Settings().ICloudSync {
		return icloudsync.View{Supported: supported}
	}
	v := s.icloud.View(from, to)
	v.Supported, v.Enabled = true, true
	return v
}
