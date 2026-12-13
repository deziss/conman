import { Fragment, useState } from 'react';
import { Dialog, Transition, Tab } from '@headlessui/react';
import { ClipboardDocumentIcon, XMarkIcon } from '@heroicons/react/24/outline';
import { toast } from 'react-hot-toast';
import api from '../services/api';

interface AddHostModalProps {
    isOpen: boolean;
    onClose: () => void;
    onHostAdded: () => void;
}

type RuntimeType = 'docker' | 'podman' | 'kiri' | 'containerd';

const runtimeConfig: Record<RuntimeType, { label: string; color: string }> = {
    docker: { label: 'Docker', color: 'bg-runtime-docker' },
    podman: { label: 'Podman', color: 'bg-runtime-podman' },
    kiri: { label: 'Kiri', color: 'bg-runtime-kiri' },
    containerd: { label: 'Containerd', color: 'bg-runtime-containerd' },
};

export const AddHostModal = ({ isOpen, onClose, onHostAdded }: AddHostModalProps) => {
    const [name, setName] = useState('');
    const [url, setUrl] = useState('');
    const [runtime, setRuntime] = useState<RuntimeType>('docker');
    const [, setMode] = useState<'agent' | 'manual'>('agent');
    const [loading, setLoading] = useState(false);

    const serverUrl = `${window.location.protocol}//${window.location.hostname}:${window.location.port}`;
    const agentName = name || 'my-agent';

    const getInstallCommand = (): string => {
        switch (runtime) {
            case 'docker':
                return `docker run -d --name conman-agent \\
  -e AGENT_NAME=${agentName} \\
  -e CONMAN_SERVER_URL=${serverUrl} \\
  -e CONMAN_SERVER_TOKEN=\${AGENT_TOKEN} \\
  -v /var/run/docker.sock:/var/run/docker.sock:ro \\
  deziss/conman-agent:latest`;
            case 'podman':
                return `podman run -d --name conman-agent \\
  -e AGENT_NAME=${agentName} \\
  -e CONMAN_SERVER_URL=${serverUrl} \\
  -e CONMAN_SERVER_TOKEN=\${AGENT_TOKEN} \\
  -e RUNTIME_TYPE=podman \\
  -v /run/podman/podman.sock:/run/podman/podman.sock:ro \\
  deziss/conman-agent:latest`;
            case 'kiri':
                return `# Linux — install Kiri (Docker Engine API compatible) from its releases
# .deb (Debian/Ubuntu)
curl -sSL https://github.com/libracoder/kiri/releases/latest/download/kiri_latest_amd64.deb -o kiri.deb
sudo dpkg -i kiri.deb

# .rpm (Fedora/RHEL) — use this instead of the .deb above
# curl -sSL https://github.com/libracoder/kiri/releases/latest/download/kiri_latest_x86_64.rpm -o kiri.rpm
# sudo rpm -i kiri.rpm

# Let your user talk to the daemon without sudo
sudo kiri host-access $USER

# Windows — download and run the per-user MSI instead:
#   https://github.com/libracoder/kiri/releases/latest (kiri-setup-*.msi)
# Kiri serves the Docker API on \\\\.\\pipe\\kiri, and deliberately releases
# \\\\.\\pipe\\docker_engine back to Docker Desktop, so point the agent at kiri.

curl -sSL https://github.com/deziss/conman-agent/releases/latest/download/conman-agent \\
  -o /usr/local/bin/conman-agent && chmod +x /usr/local/bin/conman-agent

AGENT_NAME=${agentName} CONMAN_SERVER_URL=${serverUrl} CONMAN_SERVER_TOKEN=\${AGENT_TOKEN} \\
RUNTIME_TYPE=kiri RUNTIME_SOCKET_PATH=/run/kiri/docker.sock /usr/local/bin/conman-agent`;
            case 'containerd':
                return `# Download the agent binary (no Docker required)
curl -sSL https://github.com/deziss/conman-agent/releases/latest/download/conman-agent \\
  -o /usr/local/bin/conman-agent && chmod +x /usr/local/bin/conman-agent

# Create systemd service
cat <<EOF | sudo tee /etc/systemd/system/conman-agent.service
[Unit]
Description=Conman Agent (containerd)
After=containerd.service

[Service]
Environment=AGENT_NAME=${agentName}
Environment=CONMAN_SERVER_URL=${serverUrl}
Environment=CONMAN_SERVER_TOKEN=\${AGENT_TOKEN}
Environment=RUNTIME_TYPE=containerd
Environment=RUNTIME_SOCKET_PATH=/run/containerd/containerd.sock
ExecStart=/usr/local/bin/conman-agent
Restart=always
RestartSec=5

[Install]
WantedBy=multi-user.target
EOF

sudo systemctl daemon-reload
sudo systemctl enable --now conman-agent`;
        }
    };

    const installCommand = getInstallCommand();

    const handleCopy = () => {
        navigator.clipboard.writeText(installCommand);
        toast.success("Command copied to clipboard");
    };

    const handleManualRegister = async () => {
        if (!name) return toast.error("Name is required");
        setLoading(true);
        try {
             const id = crypto.randomUUID();
             await api.post('/agents/register', {
                 agent_id: id,
                 agent_name: name,
                 mode: 'manual',
                 runtime_type: runtime,
                 scrape_url: url,
                 host_info: { runtime_type: runtime }
             });
             toast.success("Host registered successfully");
             onHostAdded();
             onClose();
        } catch (error) {
            toast.error("Failed to register host");
        } finally {
            setLoading(false);
        }
    };

    return (
        <Transition.Root show={isOpen} as={Fragment}>
            // Closing mid-registration abandons a request whose result the
            // operator cannot see, and the agent may still come back registered
            // with a token that was never shown. Escape and backdrop clicks route
            // through here, so both are covered. Axios times out at 30s, so this
            // can never strand the dialog permanently.
            <Dialog as="div" className="relative z-50" onClose={() => { if (!loading) onClose(); }}>
                 <Transition.Child
                    as={Fragment}
                    enter="ease-out duration-300"
                    enterFrom="opacity-0"
                    enterTo="opacity-100"
                    leave="ease-in duration-200"
                    leaveFrom="opacity-100"
                    leaveTo="opacity-0"
                >
                    <div className="fixed inset-0 bg-scrim/60 backdrop-blur-sm transition-opacity" />
                </Transition.Child>

                <div className="fixed inset-0 z-10 overflow-y-auto">
                    <div className="flex min-h-full items-end justify-center p-4 text-center sm:items-center sm:p-0">
                        <Transition.Child
                            as={Fragment}
                            enter="ease-out duration-300"
                            enterFrom="opacity-0 translate-y-4 sm:translate-y-0 sm:scale-95"
                            enterTo="opacity-100 translate-y-0 sm:scale-100"
                            leave="ease-in duration-200"
                            leaveFrom="opacity-100 translate-y-0 sm:scale-100"
                            leaveTo="opacity-0 translate-y-4 sm:translate-y-0 sm:scale-95"
                        >
                            <Dialog.Panel className="relative transform overflow-hidden rounded-2xl bg-surface border border-border text-left shadow-2xl transition-all sm:my-8 sm:w-full sm:max-w-xl">
                                <div className="absolute right-0 top-0 hidden pr-4 pt-4 sm:block">
                                    <button
                                        type="button"
                                        className="rounded-lg p-1 text-ink-muted hover:text-ink hover:bg-elevated dark:hover:bg-surface/5 focus:outline-none focus-visible:ring-2 focus-visible:ring-ice transition-colors disabled:opacity-40 disabled:cursor-not-allowed"
                                        onClick={onClose}
                                        disabled={loading}
                                        title={loading ? 'Wait for registration to finish' : undefined}
                                    >
                                        <span className="sr-only">Close</span>
                                        <XMarkIcon className="h-6 w-6" aria-hidden="true" />
                                    </button>
                                </div>

                                <div className="p-6">
                                    <Dialog.Title as="h3" className="text-xl font-bold leading-6 text-ink mb-6">
                                        Add New Host
                                    </Dialog.Title>

                                    {/* Runtime Selector */}
                                    <div className="mb-5">
                                        <label className="block text-sm font-medium text-ink mb-2">Container Runtime</label>
                                        <div className="flex space-x-2">
                                            {(Object.keys(runtimeConfig) as RuntimeType[]).map((rt) => (
                                                <button
                                                    key={rt}
                                                    onClick={() => setRuntime(rt)}
                                                    className={`flex-1 px-4 py-2.5 rounded-lg text-sm font-medium transition-all duration-200 border ${
                                                        runtime === rt
                                                            ? `${runtimeConfig[rt].color} text-on-accent border-transparent shadow-lg`
                                                            : 'bg-elevated text-ink-muted border-border hover:bg-border hover:text-ink'
                                                    }`}
                                                >
                                                    {runtimeConfig[rt].label}
                                                </button>
                                            ))}
                                        </div>
                                    </div>

                                    <Tab.Group onChange={(idx) => setMode(idx === 0 ? 'agent' : 'manual')}>
                                        <Tab.List className="flex space-x-1 rounded-xl bg-elevated p-1 mb-6 border border-border/50">
                                            {['Connect Agent', 'Manual Registration'].map((category) => (
                                                <Tab
                                                    key={category}
                                                    className={({ selected }) =>
                                                        `w-full rounded-lg py-2.5 text-sm font-medium leading-5 transition-all focus:outline-none focus-visible:ring-2 focus-visible:ring-ice
                                                        ${selected ? 'bg-surface text-ice shadow-sm' : 'text-ink-muted hover:text-ink'}`
                                                    }
                                                >
                                                    {category}
                                                </Tab>
                                            ))}
                                        </Tab.List>
                                        <Tab.Panels>
                                            <Tab.Panel>
                                                <div className="space-y-4">
                                                    <div>
                                                        <label className="block text-sm font-medium text-ink mb-1">Agent Name</label>
                                                        <input
                                                            type="text"
                                                            value={name}
                                                            onChange={(e) => setName(e.target.value)}
                                                            className="w-full bg-elevated border border-border rounded-lg px-4 py-2 text-ink placeholder:text-ink-muted/60 focus:ring-2 focus:ring-ice focus:border-ice outline-none"
                                                            placeholder="e.g. production-db-01"
                                                        />
                                                    </div>
                                                    <div className="bg-canvas p-4 rounded-lg border border-border relative group max-h-64 overflow-y-auto">
                                                         <div className="absolute right-2 top-2 opacity-0 group-hover:opacity-100 transition-opacity z-10">
                                                            <button onClick={handleCopy} className="p-1.5 bg-elevated rounded hover:bg-border text-ink-muted">
                                                                <ClipboardDocumentIcon className="w-4 h-4" />
                                                            </button>
                                                         </div>
                                                         <code className="text-xs font-mono text-healthy break-all whitespace-pre-wrap">
                                                            {installCommand}
                                                         </code>
                                                    </div>
                                                    <p className="text-xs text-ink-muted">
                                                        {runtime === 'containerd'
                                                            ? 'Run these commands on the target host. No Docker installation required — connects directly to containerd.'
                                                            : `Run this command on the target host to install and connect the ${runtimeConfig[runtime].label} agent.`
                                                        }
                                                    </p>
                                                </div>
                                            </Tab.Panel>
                                            <Tab.Panel>
                                                 <div className="space-y-4">
                                                    <div>
                                                        <label className="block text-sm font-medium text-ink mb-1">Host Name</label>
                                                        <input
                                                            type="text"
                                                            value={name}
                                                            onChange={(e) => setName(e.target.value)}
                                                            className="w-full bg-elevated border border-border rounded-lg px-4 py-2 text-ink placeholder:text-ink-muted/60 focus:ring-2 focus:ring-ice focus:border-ice outline-none"
                                                            placeholder="e.g. legacy-server"
                                                        />
                                                    </div>
                                                    <div>
                                                        <label className="block text-sm font-medium text-ink mb-1">Scrape URL (Optional)</label>
                                                        <input
                                                            type="text"
                                                            value={url}
                                                            onChange={(e) => setUrl(e.target.value)}
                                                            className="w-full bg-elevated border border-border rounded-lg px-4 py-2 text-ink placeholder:text-ink-muted/60 focus:ring-2 focus:ring-ice focus:border-ice outline-none"
                                                            placeholder="http://192.168.1.50:9090"
                                                        />
                                                    </div>
                                                    <div className="pt-4 flex justify-end">
                                                        <button
                                                            onClick={handleManualRegister}
                                                            disabled={loading || !name}
                                                            className="bg-copper hover:bg-copper-strong text-on-accent px-4 py-2 rounded-lg font-medium transition-colors disabled:opacity-50"
                                                        >
                                                            {loading ? 'Registering...' : 'Register Host'}
                                                        </button>
                                                    </div>
                                                 </div>
                                            </Tab.Panel>
                                        </Tab.Panels>
                                    </Tab.Group>
                                </div>
                            </Dialog.Panel>
                        </Transition.Child>
                    </div>
                </div>
            </Dialog>
        </Transition.Root>
    );
};
