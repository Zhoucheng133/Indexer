package main

import (
	"context"
	"net"
	"runtime"
	"slices"
	"sync/atomic"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/disk"
	"github.com/shirou/gopsutil/v4/mem"
	netstat "github.com/shirou/gopsutil/v4/net"
)

type metricSample struct {
	Timestamp int64    `json:"timestamp"`
	CPU       *float64 `json:"cpu"`
	Memory    *float64 `json:"memory"`
	Upload    *float64 `json:"upload"`
	Download  *float64 `json:"download"`
}

type metrics struct {
	metricSample
	OS      string   `json:"os"`
	Storage *float64 `json:"storage"`
}

type metricSnapshot struct {
	current metrics
	history metricWindow
}

type networkSample struct {
	timestamp  time.Time
	interfaces map[string]netstat.IOCountersStat
}

func readNetwork(ctx context.Context) networkSample {
	interfaces, err := net.Interfaces()
	if err != nil {
		return networkSample{}
	}
	counters, err := netstat.IOCountersWithContext(ctx, true)
	if err != nil {
		return networkSample{}
	}
	active := make(map[string]bool, len(interfaces))
	for _, iface := range interfaces {
		active[iface.Name] = iface.Flags&net.FlagUp != 0 && iface.Flags&net.FlagLoopback == 0
	}
	sample := networkSample{time.Now(), make(map[string]netstat.IOCountersStat)}
	for _, counter := range counters {
		if active[counter.Name] {
			sample.interfaces[counter.Name] = counter
		}
	}
	return sample
}

func networkRates(previous, current networkSample) (up, down *float64) {
	seconds := current.timestamp.Sub(previous.timestamp).Seconds()
	if seconds <= 0 || previous.interfaces == nil || current.interfaces == nil {
		return nil, nil
	}
	var sent, received uint64
	for name, counter := range current.interfaces {
		old, ok := previous.interfaces[name]
		if !ok {
			continue
		}
		if counter.BytesSent >= old.BytesSent {
			sent += counter.BytesSent - old.BytesSent
		}
		if counter.BytesRecv >= old.BytesRecv {
			received += counter.BytesRecv - old.BytesRecv
		}
	}
	u, d := float64(sent)/seconds, float64(received)/seconds
	return &u, &d
}

// Published windows are immutable so concurrent readers see a consistent sample set.
type metricWindow []metricSample

func (w metricWindow) recent(now int64) metricWindow {
	cutoff := now - time.Minute.Milliseconds()
	for len(w) > 0 && w[0].Timestamp <= cutoff {
		w = w[1:]
	}
	return w
}

func (w metricWindow) withSample(sample metricSample) metricWindow {
	w = w.recent(sample.Timestamp)
	if len(w) >= 60 {
		w = w[len(w)-59:]
	}
	return append(slices.Clone(w), sample)
}

// Share one sampling interval across all open dashboards.
func metricsHandler(app *fiber.App, dir string) fiber.Handler {
	var snapshot atomic.Pointer[metricSnapshot]
	snapshot.Store(&metricSnapshot{current: metrics{OS: runtime.GOOS}, history: metricWindow{}})
	ctx, cancel := context.WithCancel(context.Background())
	app.Hooks().OnPreShutdown(func() error { cancel(); return nil })
	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		var previous networkSample
		for {
			sample := metrics{OS: runtime.GOOS}
			current := readNetwork(ctx)
			sample.Upload, sample.Download = networkRates(previous, current)
			previous = current
			if v, err := cpu.PercentWithContext(ctx, 0, false); err == nil && len(v) > 0 {
				sample.CPU = &v[0]
			}
			if v, err := mem.VirtualMemoryWithContext(ctx); err == nil {
				sample.Memory = &v.UsedPercent
			}
			if v, err := disk.UsageWithContext(ctx, dir); err == nil {
				sample.Storage = &v.UsedPercent
			}
			sample.Timestamp = time.Now().UnixMilli()
			snapshot.Store(&metricSnapshot{
				current: sample,
				history: snapshot.Load().history.withSample(sample.metricSample),
			})
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	return func(c fiber.Ctx) error {
		now := time.Now().UnixMilli()
		state := snapshot.Load()
		window := state.history.recent(now)
		latest := metrics{OS: runtime.GOOS}
		if len(window) > 0 {
			latest = state.current
		}
		if c.Query("history") == "1" {
			return c.JSON(fiber.Map{"current": latest, "samples": window, "windowEnd": now})
		}
		return c.JSON(latest)
	}
}
