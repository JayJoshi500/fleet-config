// Command agent simulates one device.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/example/fleet-config/internal/agent"
)

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func dur(key string, def time.Duration) time.Duration {
	if v := os.Getenv(key); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			return d
		}
	}
	return def
}

func main() {
	log := slog.New(slog.NewTextHandler(os.Stdout, nil))

	var deviceID int64
	if v := os.Getenv("DEVICE_ID"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 1 {
			log.Error("DEVICE_ID must be a positive integer", "value", v)
			os.Exit(2)
		}
		deviceID = n
	} else {
		host := os.Getenv("HOSTNAME")
		if host == "" {
			host, _ = os.Hostname()
		}
		n, err := agent.DeviceIDFromHostname(host)
		if err != nil {
			log.Error("set DEVICE_ID, or run as a StatefulSet pod", "err", err)
			os.Exit(2)
		}
		deviceID = n
	}

	a := agent.New(agent.Config{
		APIURL:       env("API_URL", "http://localhost:8080"),
		DeviceID:     deviceID,
		StateDir:     env("STATE_DIR", "./.state"),
		Token:        os.Getenv("AGENT_TOKEN"),
		PollInterval: dur("POLL_INTERVAL", 30*time.Second),
		Wait:         dur("LONG_POLL_WAIT", 25*time.Second), // 0 disables long polling
		BackoffMin:   dur("BACKOFF_MIN", time.Second),
		BackoffMax:   dur("BACKOFF_MAX", 60*time.Second),
	}, log)

	if err := a.LoadState(); err != nil {
		log.Error("cannot read local state", "err", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()

	health := &http.Server{Addr: ":" + env("HEALTH_PORT", "9100"), Handler: a.HealthHandler(), ReadHeaderTimeout: 5 * time.Second}
	go func() {
		if err := health.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("health server", "err", err)
		}
	}()

	log.Info("agent started", "device_id", deviceID, "api", env("API_URL", "http://localhost:8080"))
	a.Run(ctx)

	log.Info("shutting down")
	shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = health.Shutdown(shutCtx)
}
