package api

import (
	"errors"

	"github.com/example/fleet-config/internal/store"
)

func errorsIs(err, target error) bool { return errors.Is(err, target) }

func asConflict(err error, target **store.ConflictError) bool { return errors.As(err, target) }

// deviceView is a device plus its current config version.
type deviceView struct {
	store.Device
	Current *store.ConfigVersion `json:"current,omitempty"`
}
