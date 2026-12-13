//go:build windows

package installer

import (
	"strings"

	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc/mgr"
)

// homeEditions are the client SKUs that cannot host containers: they ship no
// Hyper-V, so the Windows Containers feature is unavailable. Server SKUs are
// absent because every current Windows Server can host containers.
var homeEditions = []string{
	"Home", "HomeBasic", "HomePremium", "HomeSingleLanguage", "HomeChinese",
}

// HomeSKU reports whether this Windows edition cannot host containers. The
// edition registry key is readable without elevation. When it cannot be read
// the answer is false: conman refuses only on certainty.
func HomeSKU() bool {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE,
		`SOFTWARE\Microsoft\Windows NT\CurrentVersion`, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	// EditionID is the canonical value; ProductName covers older builds.
	edition, _, err := k.GetStringValue("EditionID")
	if err != nil || strings.TrimSpace(edition) == "" {
		edition, _, err = k.GetStringValue("ProductName")
		if err != nil {
			return false
		}
	}
	for _, h := range homeEditions {
		if strings.EqualFold(strings.TrimSpace(edition), h) {
			return true
		}
	}
	return false
}

// FeaturesMissing reports whether the Host Compute Service is unavailable,
// which is exactly the state that needs the Windows Containers feature enabled
// (and, right after enabling it, a reboot). Querying a service needs no
// elevation, unlike the optional-feature cmdlets.
func FeaturesMissing() bool {
	m, err := mgr.Connect()
	if err != nil {
		return false
	}
	defer m.Disconnect()
	s, err := m.OpenService("vmcompute")
	if err != nil {
		return true
	}
	defer s.Close()
	_, err = s.Query()
	return err != nil
}
