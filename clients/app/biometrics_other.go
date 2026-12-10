//go:build !darwin || ios

package app

func biometricsAvailable() bool {
	return false
}

func authenticateWithBiometrics(_ string) error {
	return nil
}
