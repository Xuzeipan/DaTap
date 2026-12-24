//go:build !darwin && !windows

package app

func cleanupLegacyOSInstall(enableAutostart func() error) bool {
	return false
}
