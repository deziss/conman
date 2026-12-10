export type LicenseTier = 'community' | 'pro' | 'enterprise';

export interface LicenseInfo {
  tier: LicenseTier;
  valid: boolean;
  max_hosts: number;
  current_hosts: number;
  features: string[];
  expiry: string | null;
  grace_period: boolean;
  grace_period_end: string | null;
  last_validated: string;
  error: string;
  license_key_masked: string;

  /**
   * Licencia's resolved plan slug, e.g. `conman-owner`.
   *
   * Deliberately surfaced instead of being collapsed into `tier`: Licencia
   * names plans (`conman-owner`, a lifetime founder plan, a partner plan) and
   * those names are not one of the three capability tiers ConMan enforces.
   * Showing it tells the user which plan they actually hold.
   */
  plan_slug?: string;
  product_slug?: string;
  license_type?: string;
  /** True when the licence ran out, as opposed to being revoked or mistyped. */
  expired?: boolean;

  /** Entitlements come from a locally verified lease rather than a live check. */
  offline_lease?: boolean;
  lease_expires_at?: string | null;
  /** Check-in cadence Licencia requested, in hours. */
  check_in_interval_hours?: number;
  /** How long entitlements survive an outage, in hours, as published by Licencia. */
  grace_period_hours?: number;

  activations_used?: number;
  activations_max?: number;
  /** Licence is valid but every seat is taken; reactivating can fix it. */
  seat_blocked?: boolean;

  /** Every numeric entitlement Licencia resolved, so new limits reach the UI without a release. */
  limits?: Record<string, number>;
  max_users?: number;
}

/** Seat usage read from Licencia without consuming an activation. */
export interface SeatStatus {
  valid: boolean;
  code: string;
  detail?: string;
  status?: string;
  type?: string;
  expires_at?: string | null;
  product?: string;
  activations_used: number;
  activations_max: number;
  seat_available: boolean;
  unreachable: boolean;
  error?: string;
}

export interface PlanInfo {
  id: string;
  slug: string;
  name: string;
  tier: LicenseTier | string;
  badge?: string;
  description: string;
  monthly_price_usd: number;
  yearly_price_usd: number;
  currency?: string;
  billing_cycle?: string;
  /** -1 means unlimited. */
  max_hosts: number;
  popular: boolean;
  features: string[];
  benefits: string[];
  checkout_url: string;
}

export interface PlansResponse {
  provider: string;
  licencia_url: string;
  plans: PlanInfo[];
  /** "licencia" when prices came from the live catalogue, "bundled" when offline. */
  source: string;
}

/** Machine-readable failure codes returned by POST /license/activate. */
export type LicenseErrorCode =
  | 'SEAT_LIMIT_REACHED'
  | 'LICENCIA_RESPONSE_UNTRUSTED'
  | 'LICENCIA_API_KEY_REJECTED'
  | 'LICENSE_REVOKED'
  | 'LICENSE_EXPIRED'
  | 'LICENSE_NOT_FOUND'
  | 'LICENCIA_UNREACHABLE'
  | 'LICENSE_VALIDATION_FAILED';

/** Guidance shown for each activation failure, since the remedy differs. */
export const LICENSE_ERROR_HINTS: Record<string, string> = {
  SEAT_LIMIT_REACHED:
    'This licence is active but every seat is in use. Release it from another machine, or use Reactivate if this machine was rebuilt.',
  LICENCIA_UNREACHABLE:
    'Licencia could not be reached. Your entitlements stay active during the grace period, so no action is needed yet.',
  LICENCIA_RESPONSE_UNTRUSTED:
    'Licencia answered, but the response could not be authenticated against its published signing key. Check LICENCIA_TENANT_SLUG and the network path.',
  LICENCIA_API_KEY_REJECTED:
    "The server's LICENCIA_API_KEY was refused. This is a server configuration problem, not a problem with your licence.",
  LICENSE_REVOKED: 'This licence key has been revoked.',
  LICENSE_EXPIRED: 'This licence has expired. Renew it to restore your features.',
  LICENSE_NOT_FOUND: 'No licence with that key exists.',
};

export const TIER_LABELS: Record<LicenseTier, string> = {
  community: 'Community',
  pro: 'Pro',
  enterprise: 'Enterprise',
};

export const TIER_COLORS: Record<LicenseTier, string> = {
  community: 'text-ink-muted bg-elevated/10 border-border/20',
  pro: 'text-ice bg-ice/10 border-ice/20',
  enterprise: 'text-copper bg-copper/10 border-copper/20',
};

/** Just the label colour, for places a bordered chip would be too loud (sidebar footer). */
export const TIER_TEXT_COLOR: Record<LicenseTier, string> = {
  community: 'text-ink-muted',
  pro: 'text-ice',
  enterprise: 'text-copper',
};

export const FEATURE_LABELS: Record<string, string> = {
  stacks: 'Stack Management',
  alerts: 'Alert System',
  multi_host: 'Multi-Host',
  update_check: 'Image Update Checking',
  trivy: 'Trivy Vulnerability Scanner',
  com0_alerts: 'Com0 Multi-Channel Alerts',
  health_recovery: 'Container Health Auto-Recovery',
  volume_sizes: 'Volume Size Reporting',
  file_download: 'Container File Downloads',
  live_tuning: 'Live Resource Tuning',
  api: 'Self-Service API Keys',
  rbac: 'Role-Based Access Control',
  sso: 'Single Sign-On',
  audit_logs: 'Audit Logs',
  air_gapped: 'Air-Gapped Operation',
  workloads: 'Namespaces & Workloads',
  log_aggregation: 'Consolidated Logs',
  swarm: 'Swarm Services',
  replica_groups: 'Replica Groups',
  reports: 'Reports',
};

/**
 * Every entitlement ConMan can gate. Mirrors `AllFeatureCodes` on the backend
 * and `licencia/conman-features.json`, so a plan edited in Licencia always has
 * a label here.
 */
export const ALL_FEATURES = [
  'stacks',
  'alerts',
  'multi_host',
  'update_check',
  'trivy',
  'com0_alerts',
  'health_recovery',
  'volume_sizes',
  'file_download',
  'live_tuning',
  'api',
  'rbac',
  'sso',
  'audit_logs',
  'air_gapped',
  'workloads',
  'log_aggregation',
  'swarm',
  'replica_groups',
  'reports',
];

/** Human labels for the numeric entitlements Licencia plans can publish. */
export const LIMIT_LABELS: Record<string, string> = {
  max_hosts: 'Hosts',
  max_users: 'Users',
  com0_messages: 'Com0 messages / month',
};
