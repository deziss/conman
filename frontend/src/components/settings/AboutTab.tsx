import React, { useState } from 'react';
import { APP_CONFIG } from '../../constants/app';
import { GlassCard } from '../ui/GlassCard';
import { UpdatesModal } from '../modals/UpdatesModal';
import { SupportModal } from '../modals/SupportModal';
import { inlineTargetIce } from '../../lib/ui';
import { clsx } from 'clsx';

export const AboutTab: React.FC = () => {
    const [isUpdatesOpen, setIsUpdatesOpen] = useState(false);
    const [isSupportOpen, setIsSupportOpen] = useState(false);

    return (
        <>
            <GlassCard className="p-8 text-center space-y-6">
                <div className="flex justify-center mb-6">
                    <div className="relative">
                        <div className="absolute inset-0 bg-ice blur-2xl opacity-20 rounded-full animate-pulse" />
                        {/* At 4xl the two-tone split reads as a deliberate lockup,
                            which is what it failed to at 18px in the sidebar. */}
                        <h1 className="relative font-mono text-4xl font-bold tracking-tighter">
                            <span className="text-ice">CON</span>
                            <span className="text-copper">MAN</span>
                        </h1>
                    </div>
                </div>

                <p className="text-lg text-ink-muted font-medium max-w-lg mx-auto leading-relaxed">
                    The next-generation Docker container manager designed for performance, aesthetics, and ease of use.
                </p>

                <div className="flex justify-center items-center space-x-6 py-6">
                    <div className="text-center px-6 border-r border-border">
                        <p className="text-xs text-ink-muted uppercase tracking-widest font-semibold">Version</p>
                        <p className="text-xl font-mono text-ink mt-1">{APP_CONFIG.VERSION}</p>
                    </div>
                    <div className="text-center px-6">
                        <p className="text-xs text-ink-muted uppercase tracking-widest font-semibold">Build</p>
                        <p className="text-xl font-mono text-ink mt-1">{APP_CONFIG.BUILD}</p>
                    </div>
                </div>

                <div className="pt-6 border-t border-border">
                    <p className="text-sm text-ink-muted">
                        Designed & Developed by <span className="font-semibold text-ink">{APP_CONFIG.AUTHOR}</span>
                    </p>
                    <div className="flex justify-center items-center space-x-6 mt-4">
                        <a 
                            href={APP_CONFIG.GITHUB_URL} 
                            target="_blank" 
                            rel="noreferrer" 
                            className={clsx(inlineTargetIce, 'text-xs font-semibold text-ink-muted')}
                        >
                            GitHub
                        </a>
                        <button 
                            type="button" 
                            onClick={() => setIsUpdatesOpen(true)} 
                            className="text-xs font-semibold text-ink-muted hover:text-ice transition-colors focus:outline-none focus-visible:ring-2 focus-visible:ring-ice"
                        >
                            Updates
                        </button>
                        <button 
                            type="button" 
                            onClick={() => setIsSupportOpen(true)} 
                            className="text-xs font-semibold text-ink-muted hover:text-ink transition-colors focus:outline-none focus-visible:ring-2 focus-visible:ring-ice"
                        >
                            Support
                        </button>
                    </div>
                </div>
            </GlassCard>

            <UpdatesModal isOpen={isUpdatesOpen} onClose={() => setIsUpdatesOpen(false)} />
            <SupportModal isOpen={isSupportOpen} onClose={() => setIsSupportOpen(false)} />
        </>
    );
};
