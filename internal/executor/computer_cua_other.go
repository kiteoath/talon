//go:build !windows && !linux

package executor

// ConfigureCUA keeps the CLI startup path portable on platforms where
// computer.act is not advertised. The capability itself still returns
// "unsupported platform" from computer_other.go.
func ConfigureCUA(dataDir, driverPath string) {}

// CloseCUA is a no-op where computer.act is not advertised.
func CloseCUA() {}
