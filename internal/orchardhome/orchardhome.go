package orchardhome

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

var ErrFailed = errors.New("failed to retrieve Orchard's home directory path")

// Path returns the path to the Orchard's home directory, creating it if necessary.
func Path() (string, error) {
	orchardDir, err := Lookup()
	if err != nil {
		return "", err
	}

	if err := os.MkdirAll(orchardDir, 0700); err != nil && !os.IsExist(err) {
		return "", fmt.Errorf("%w: cannot create directory %s: %v",
			ErrFailed, orchardDir, err)
	}

	return orchardDir, nil
}

// Lookup returns the path to the Orchard's home directory without creating it.
func Lookup() (string, error) {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("%w: failed to retrieve current user's home directory %v",
			ErrFailed, err)
	}
	if orchardHome := os.Getenv("ORCHARD_HOME"); orchardHome != "" {
		homeDir = orchardHome
	}

	return filepath.Join(homeDir, ".orchard"), nil
}
