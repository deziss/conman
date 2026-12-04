package license

import (
	"crypto/sha256"
	"fmt"
	"net"
	"os"
	"sort"
	"strings"
)

// GenerateFingerprint creates the stable machine identifier sent to Licencia as
// `hardwareId`, which is what a licence seat is bound to.
//
// It must be stable across restarts *and* across container recreations, so the
// MAC address alone is not enough: recreating the ConMan container in Docker
// assigns a new MAC, which Licencia counts as a second machine and answers
// MAX_ACTIVATIONS_REACHED against a single-seat licence. Deployments that run
// in containers, VMs that get cloned, or hosts with unstable NIC ordering should
// pin the value with LICENCIA_HARDWARE_ID.
func GenerateFingerprint() string {
	if pinned := strings.TrimSpace(os.Getenv("LICENCIA_HARDWARE_ID")); pinned != "" {
		return pinned
	}

	hostname, _ := os.Hostname()
	mac := firstMACAddress()

	raw := fmt.Sprintf("conman:%s:%s", hostname, mac)
	hash := sha256.Sum256([]byte(raw))
	return fmt.Sprintf("%x", hash)
}

// FingerprintPinned reports whether the hardware id came from configuration
// rather than being derived, so the UI can explain why it looks opaque.
func FingerprintPinned() bool {
	return strings.TrimSpace(os.Getenv("LICENCIA_HARDWARE_ID")) != ""
}

// HostnameForLicense is the device name reported to Licencia. It is what an
// administrator sees in the activation list, so it is exposed rather than
// inlined.
func HostnameForLicense() string {
	name, err := os.Hostname()
	if err != nil || strings.TrimSpace(name) == "" {
		return "conman-server"
	}
	return name
}

func firstMACAddress() string {
	interfaces, err := net.Interfaces()
	if err != nil {
		return "unknown"
	}

	// Sort for determinism
	sort.Slice(interfaces, func(i, j int) bool {
		return interfaces[i].Name < interfaces[j].Name
	})

	for _, iface := range interfaces {
		if iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		if len(iface.HardwareAddr) == 0 {
			continue
		}
		return iface.HardwareAddr.String()
	}
	return "no-mac"
}
