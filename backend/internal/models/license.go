package models

import (
	"time"

	"gorm.io/gorm"
)

type LicenseTier string

const (
	TierCommunity  LicenseTier = "community"
	TierPro        LicenseTier = "pro"
	TierEnterprise LicenseTier = "enterprise"
)

// LicenseCache stores the last known license state in the database.
// Uses a singleton pattern (single row, ID=1) via FirstOrCreate.
type LicenseCache struct {
	gorm.Model
	LicenseKey           string      `gorm:"size:512"`
	Tier                 LicenseTier `gorm:"size:32;default:community"`
	Valid                bool        `gorm:"default:false"`
	Expiry               *time.Time
	MaxHosts             int    `gorm:"default:1"`
	Features             string `gorm:"type:text"` // JSON array of feature codes
	MachineID            string `gorm:"size:256"`  // Server fingerprint (hostname + MAC)
	LicenciaActivationID string `gorm:"size:256"`  // Licencia activation id (lease `act` claim)
	LastValidated        time.Time
	LastError            string `gorm:"type:text"`
	GracePeriodEnd       *time.Time

	// PlanSlug is Licencia's resolved plan slug, e.g. "conman-owner". Kept
	// separately from Tier because a plan name is not one of the three
	// capability tiers ConMan enforces internally.
	PlanSlug string `gorm:"size:64"`
	// ProductSlug is the Licencia product the licence belongs to ("conman").
	ProductSlug          string `gorm:"size:64"`
	LicenseType          string `gorm:"size:32"`
	Limits               string `gorm:"type:text"` // JSON object of numeric entitlements
	LeaseToken           string `gorm:"type:text"` // Signed lease, authorises offline continuity
	LeaseExpiresAt       *time.Time
	CheckInIntervalHours int
	ActivationsUsed      int
	ActivationsMax       int
}

// AllFeatureCodes lists every entitlement ConMan can gate, mirroring
// licencia/conman-features.json. Licencia plans select from this set, so a key
// added here must also be added to that export.
//
// Two codes are reserved and must not be sold: health_recovery (no auto-heal
// evaluator exists) and sso (no OIDC/SAML/Keycloak login exists). Neither may
// appear in DefaultFeatures or in the sellable benefits of a plan, because a
// customer who buys an entitlement that enforces nothing was charged for
// nothing. Accepting either from a plan is harmless metadata.
var AllFeatureCodes = []string{
	"trivy", "alerts", "stacks", "multi_host", "update_check", "com0_alerts",
	"health_recovery", "volume_sizes", "file_download", "live_tuning",
	"api", "rbac", "sso", "audit_logs", "air_gapped", "workloads", "log_aggregation", "swarm",
	"replica_groups", "reports",
}

// DefaultFeatures returns the fallback feature set for a tier, used when no
// plan entitlements are available (offline, unlicensed, or a plan that names no
// features). Licencia plan entitlements always win over this list.
//
// The Community set mirrors the `community` plan in
// licencia/conman-plans.json exactly: trivy and com0_alerts are free there
// (com0 is metered, not blocked), so the offline fallback must grant them too,
// otherwise the same licence would behave differently online vs offline.
//
// Reserved codes (health_recovery, sso) are absent from every tier: they gate
// nothing today, so granting them here would only put a label on the dashboard
// for a capability the customer cannot use.
func DefaultFeatures(tier LicenseTier) []string {
	switch tier {
	case TierEnterprise:
		return []string{"stacks", "alerts", "multi_host", "update_check", "api", "com0_alerts", "trivy", "volume_sizes", "file_download", "live_tuning", "rbac", "audit_logs", "air_gapped", "workloads", "log_aggregation", "swarm", "replica_groups", "reports"}
	case TierPro:
		return []string{"stacks", "alerts", "multi_host", "update_check", "api", "com0_alerts", "trivy", "volume_sizes", "file_download", "live_tuning", "workloads", "log_aggregation", "swarm", "replica_groups", "reports"}
	default:
		return []string{"alerts", "trivy", "com0_alerts", "workloads"}
	}
}

// DefaultMaxHosts returns the default host limit for a given tier.
func DefaultMaxHosts(tier LicenseTier) int {
	switch tier {
	case TierEnterprise:
		return -1 // unlimited
	case TierPro:
		return 10
	default:
		return 1
	}
}
