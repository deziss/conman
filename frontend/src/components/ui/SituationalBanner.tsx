import { 
    ArrowDownTrayIcon, 
    TrashIcon, 
    ArrowPathIcon,
    CpuChipIcon,
    SparklesIcon
} from '@heroicons/react/24/outline';
import clsx from 'clsx';

export type ActionType = 'pruning' | 'pulling' | 'deleting' | 'updating' | 'restarting' | 'generic';

interface SituationalBannerProps {
    action: ActionType;
    title: string;
    description?: string;
    isVisible: boolean;
}

const actionConfig: Record<ActionType, {
    icon: any;
    color: string;
    bg: string;
    border: string;
    spin?: boolean;
}> = {
    pruning: {
        icon: TrashIcon,
        color: 'text-warning',
        bg: 'bg-warning/10',
        border: 'border-warning/30',
    },
    pulling: {
        icon: ArrowDownTrayIcon,
        color: 'text-ice',
        bg: 'bg-ice/10',
        border: 'border-ice/30',
    },
    deleting: {
        icon: TrashIcon,
        color: 'text-critical',
        bg: 'bg-critical/10',
        border: 'border-critical/30',
    },
    updating: {
        icon: SparklesIcon,
        color: 'text-info',
        bg: 'bg-info/10',
        border: 'border-info/30',
    },
    restarting: {
        icon: ArrowPathIcon,
        color: 'text-healthy',
        bg: 'bg-healthy/10',
        border: 'border-healthy/30',
        spin: true,
    },
    generic: {
        icon: CpuChipIcon,
        color: 'text-ice',
        bg: 'bg-ice/10',
        border: 'border-ice/30',
    }
};

export const SituationalBanner = ({
    action,
    title,
    description,
    isVisible
}: SituationalBannerProps) => {
    if (!isVisible) return null;

    const config = actionConfig[action] || actionConfig.generic;
    const Icon = config.icon;

    return (
        <div
            role="status"
            aria-live="polite"
            className="fixed bottom-6 right-6 z-50 animate-bounce-short max-w-md w-full shadow-2xl"
        >
            <div className={clsx(
                "rounded-2xl border p-4 backdrop-blur-xl shadow-lg transition-all flex items-start space-x-3.5",
                config.bg,
                config.border
            )}>
                {/* Icon with Spinning Ring */}
                <div className="relative flex-shrink-0 mt-0.5">
                    <div className="w-10 h-10 rounded-xl bg-surface/80 border border-border/60 flex items-center justify-center shadow-sm">
                        <Icon className={clsx("w-5 h-5", config.color, config.spin && "animate-spin")} />
                    </div>
                    <div className="absolute -inset-0.5 rounded-xl border border-ice/40 animate-ping opacity-30" />
                </div>

                <div className="flex-1 min-w-0">
                    <div className="flex items-center justify-between">
                        <h4 className="text-sm font-semibold text-ink">
                            {title}
                        </h4>
                        <div className="w-4 h-4 rounded-full border-2 border-border border-t-ice animate-spin" />
                    </div>
                    {description && (
                        <p className="text-xs text-ink-muted mt-0.5 leading-relaxed">
                            {description}
                        </p>
                    )}
                    <div className="mt-2.5 h-1 w-full bg-elevated rounded-full overflow-hidden">
                        <div className="h-full bg-ice rounded-full animate-shimmer" style={{ width: '70%' }} />
                    </div>
                </div>
            </div>
        </div>
    );
};

export default SituationalBanner;
