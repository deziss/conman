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
import { focusRing } from '../lib/ui';

const TABS = ['Images', 'Containers', 'Volumes'] as const;

/**
 * Reports (Pro and above). Gate is computed before any hook is used and the
 * UpgradePrompt is returned after all hooks, so hook order stays stable while
 * the licence loads.
 */
export const Reports = () => {
  const { hasFeature } = useLicense();
  const gateOpen = !hasFeature('reports');

  const { currentHost } = useHost();
  const { range, query, setPreset, setCustom } = useTimeRange();
  const agentId = currentHost?.id;
  const hostName = currentHost?.name;
  const rangeName = rangeLabel(range);

  if (gateOpen) {
    return <UpgradePrompt feature="Reports" requiredTier="pro" />;
  }

  return (
    <div className="p-4 sm:p-6 space-y-5 animate-fade-in">
      <div className="flex flex-col gap-3 sm:flex-row sm:items-end sm:justify-between">
        <div>
          <h1 className="text-2xl font-bold tracking-tight text-ink">Reports</h1>
          <p className="text-sm text-ink-muted">
            {hostName ? `${hostName}: ` : ''}Images, container health and volumes for the selected window.
          </p>
        </div>
        <TimeRangePicker value={range} onPresetChange={setPreset} onCustomApply={setCustom} />
      </div>

      {!agentId ? (
        <p className="text-sm text-ink-muted">Select a host to view its reports.</p>
      ) : (
        <Tab.Group>
          <Tab.List className="flex gap-1 border-b border-border">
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
