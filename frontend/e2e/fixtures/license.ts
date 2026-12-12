import type { LicenseInfo } from '../../src/types/license';

const NOW = new Date().toISOString();

/** Pro plan: every feature the new pages gate on is entitled. */
export const PRO_LICENSE: LicenseInfo = {
  tier: 'pro',
  valid: true,
  max_hosts: 10,
  current_hosts: 3,
  features: [
    'workloads',
    'stacks',
    'multi_host',
    'update_check',
    'api',
    'log_aggregation',
    'swarm',
    'replica_groups',
    'reports',
    'live_tuning',
    'alerts',
    'trivy',
    'com0_alerts',
  ],
  expiry: '2099-01-01T00:00:00Z',
  grace_period: false,
  grace_period_end: null,
  last_validated: NOW,
  error: '',
  license_key_masked: 'VISUAL-****-****-0000',
  plan_slug: 'pro',
  activations_used: 1,
  activations_max: 5,
};

/** Community plan: workloads and the basic dashboard only, no log aggregation, swarm or replica groups. */
export const COMMUNITY_LICENSE: LicenseInfo = {
  tier: 'community',
  valid: true,
  max_hosts: 1,
  current_hosts: 3,
  features: ['workloads', 'alerts', 'trivy', 'com0_alerts'],
  expiry: null,
  grace_period: false,
  grace_period_end: null,
  last_validated: NOW,
  error: '',
  license_key_masked: '',
  plan_slug: 'community',
};
