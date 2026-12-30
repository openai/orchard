package config

import (
	"github.com/cirruslabs/orchard/internal/orchardhome"
	"github.com/gofrs/flock"
	"os"
)

func (handle *Handle) Lock() (func(), error) {
	// Make sure that the directory for the lock and configuration files exists
	if _, err := orchardhome.Path(); err != nil {
		return nil, err
	}

	lockPath := handle.configPath + ".lock"

	lock := flock.New(lockPath)

	if err := lock.Lock(); err != nil {
		return nil, err
	}

	return func() {
		_ = lock.Unlock()
		_ = os.Remove(lockPath)
	}, nil
}
