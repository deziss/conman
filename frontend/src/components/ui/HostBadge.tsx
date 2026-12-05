import { ServerStackIcon } from '@heroicons/react/24/outline';

/**
 * The "current host" chip shown in page toolbars (Volumes, Images, Networks,
 * Stacks, Containers, container logs). It used to be hand-rolled once per
 * page with six different paddings/heights, so the row looked inconsistent
 * everywhere. One component, fixed h-8 to match the toolbar buttons it sits in.
 */
export default function HostBadge({ name }: { name?: string | null }) {
    if (!name) return null;
    return (
        <span className="inline-flex h-8 items-center gap-1.5 whitespace-nowrap rounded-lg border border-border bg-elevated px-3 text-xs font-medium text-ink">
            <ServerStackIcon className="h-4 w-4 shrink-0 text-info" />
            <span className="truncate max-w-[12rem]">{name}</span>
        </span>
    );
}
