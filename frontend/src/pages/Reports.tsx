import { Tab } from '@headlessui/react';
import { clsx } from 'clsx';
import { useLicense } from '../contexts/LicenseContext';
import { useHost } from '../contexts/HostContext';
import { UpgradePrompt } from '../components/ui/UpgradePrompt';
import { TimeRangePicker } from '../components/ui/TimeRangePicker';
import { useTimeRange, rangeLabel } from '../hooks/useTimeRange';
import { ImagesReport } from '../components/reports/ImagesReport';
import { ContainersReport } from '../components/reports/ContainersReport';
import { VolumesReport } from '../components/reports/VolumesReport';
import { controlBase, focusRing, sectionLabel } from '../lib/ui';

const TABS = ['Images', 'Containers', 'Volumes'] as const;

/**
 * Reports (Pro and above). Gate is computed before any hook is used and the
 * UpgradePrompt is returned after all hooks, so hook order stays stable while
 * the licence loads.
 *
 * Everything here is scoped to a single host, because the report endpoints are
 * host-scoped (`GET /agents/{id}/reports/{images,containers,volumes}`). The
 * host is usually the one already selected in the top bar, but a visitor who
 * arrives on /reports with nothing selected used to see one dead sentence and
 * no way forward, so the page carries its own host filter.
 */
export const Reports = () => {
  const { hasFeature } = useLicense();
  const gateOpen = !hasFeature('reports');

  const { currentHost, hosts, setCurrentHost } = useHost();
  const availableHosts = hosts ?? [];
  const { range, query, setPreset, setCustom } = useTimeRange();
  const agentId = currentHost?.id;
  const hostName = currentHost?.name;
  const rangeName = rangeLabel(range);

  if (gateOpen) {
    return <UpgradePrompt feature="Reports" requiredTier="pro" />;
  }

  const handleHostChange = (id: string) => {
    const next = availableHosts.find((h) => h.id === id);
    if (next) setCurrentHost(next);
  };

  return (
    <div className="p-4 sm:p-6 space-y-5 animate-fade-in">
      <div className="flex flex-col gap-3 sm:flex-row sm:items-end sm:justify-between">
        <div>
          <h1 className="page-title text-ink">Reports</h1>
          <p className="text-sm text-ink-muted">
            {hostName ? `${hostName}: ` : ''}Images, container health and volumes for the selected window.
          </p>
        </div>
        <div className="flex flex-wrap items-end gap-3">
          {availableHosts.length > 0 && (
            <div className="flex flex-col gap-1">
              <label htmlFor="report-host" className={sectionLabel}>
                Host
              </label>
              <select
                id="report-host"
                data-testid="reports-host-filter"
                value={agentId ?? ''}
                onChange={(e) => handleHostChange(e.target.value)}
                className={clsx(controlBase, 'w-auto min-w-[12rem] py-1.5')}
              >
                {!agentId && <option value="">Select a host</option>}
                {availableHosts.map((h) => (
                  <option key={h.id} value={h.id}>
                    {h.name}
                  </option>
                ))}
              </select>
            </div>
          )}
          <TimeRangePicker value={range} onPresetChange={setPreset} onCustomApply={setCustom} />
        </div>
      </div>

      {!agentId ? (
        <div className="rounded-ui border border-border bg-surface p-6 text-center">
          <p className="text-sm font-medium text-ink">
            {availableHosts.length === 0
              ? 'No containerd hosts connected'
              : 'Pick a host to build its report'}
          </p>
          <p className="mt-1 text-sm text-ink-muted">
            {availableHosts.length === 0
              ? 'Reports are read from an agent. Connect a host under Hosts and its images, containers and volumes will appear here.'
              : `Reports cover one host at a time. Choose from the ${availableHosts.length} ${availableHosts.length === 1 ? 'host' : 'hosts'} above.`}
          </p>
        </div>
      ) : (
        <Tab.Group>
          <Tab.List aria-label="Report sections" className="flex gap-1 border-b border-border">
            {TABS.map(name => (
              <Tab
                key={name}
                className={({ selected }) =>
                  clsx(
                    '-mb-px border-b-2 px-3 py-2 text-sm font-medium transition-colors',
                    focusRing,
                    selected
                      ? 'border-copper text-ink'
                      : 'border-transparent text-ink-muted hover:text-ink',
                  )
                }
              >
                {name}
              </Tab>
            ))}
          </Tab.List>
          <Tab.Panels className="pt-5">
            <Tab.Panel>
              <ImagesReport agentId={agentId} hostName={hostName} rangeName={rangeName} query={query} />
            </Tab.Panel>
            <Tab.Panel>
              <ContainersReport agentId={agentId} hostName={hostName} rangeName={rangeName} query={query} />
            </Tab.Panel>
            <Tab.Panel>
              <VolumesReport agentId={agentId} hostName={hostName} rangeName={rangeName} query={query} />
            </Tab.Panel>
          </Tab.Panels>
        </Tab.Group>
      )}
    </div>
  );
};
