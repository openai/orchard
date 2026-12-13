package v1

import "strings"

// RedactProvisioningOpts hides the guest password in Tart's provisioning options
// (a comma-separated list of key=value pairs) so that they can be displayed.
func RedactProvisioningOpts(opts string) string {
	if opts == "" {
		return ""
	}

	pairs := strings.Split(opts, ",")

	for i, pair := range pairs {
		key, _, found := strings.Cut(pair, "=")
		if found && key == "password" {
			pairs[i] = key + "=********"
		}
	}

	return strings.Join(pairs, ",")
}
