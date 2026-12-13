//go:build !windows

package installer

// HomeSKU is a Windows concept; it never gates linux.
func HomeSKU() bool { return false }

// FeaturesMissing is a Windows concept; it never gates linux.
func FeaturesMissing() bool { return false }
