package store

import (
	"context"
	"encoding/json"

	"github.com/example/fleet-config/internal/validate"
)

// SeedDemo creates one site with three devices if the database has no sites.
// On a fresh database the devices get ids 1..3, which the agent StatefulSet
// (agent-0..agent-2 -> device 1..3) relies on.
func (s *Store) SeedDemo(ctx context.Context) (bool, error) {
	sites, err := s.ListSites(ctx)
	if err != nil {
		return false, err
	}
	if len(sites) > 0 {
		return false, nil
	}
	site, err := s.CreateSite(ctx, "North Sea Platform A", "Europe/Oslo")
	if err != nil {
		return false, err
	}
	for _, d := range []struct{ name, typ string }{{"cam-01", "camera"}, {"cam-02", "camera"}, {"sensor-01", "sensor"}} {
		if _, _, err := s.CreateDevice(ctx, site.ID, d.name, d.typ, json.RawMessage(validate.DefaultConfig), "seed"); err != nil {
			return false, err
		}
	}
	return true, nil
}
