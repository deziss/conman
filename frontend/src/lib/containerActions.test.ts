import { describe, it, expect } from 'vitest';
import {
  actionTitle,
  getContainerActions,
  getHostCapabilitiesAll,
  getHostCapability,
  type ContainerActionKey,
} from './containerActions';
import type { HostCapabilities } from '../types/host';

const host = (capabilities?: HostCapabilities) => ({
  host_info: capabilities === undefined ? {} : { capabilities },
});

const app = { name: 'web', image: 'nginx:alpine', state: 'running' };
const system = { name: 'conman-server', image: 'conman-server:latest', state: 'running' };

describe('getContainerActions: back-compat', () => {
  it('allows everything when the host has no capabilities map (older agents)', () => {
    const acts = getContainerActions(app, host());
    for (const key of Object.keys(acts) as ContainerActionKey[]) {
      expect(acts[key].enabled, key).toBe(true);
      expect(acts[key].reason, key).toBeUndefined();
    }
  });

  it('allows everything when there is no host at all', () => {
    const acts = getContainerActions(app, null);
    expect(acts.stop.enabled).toBe(true);
    expect(acts.exec.enabled).toBe(true);
  });

  it('treats a capability key the agent did not report as supported', () => {
    const acts = getContainerActions(app, host({ 'container.start': { supported: true } }));
    expect(acts.exec.enabled).toBe(true);
    expect(acts.kill.enabled).toBe(true);
  });
});

describe('getContainerActions: host capabilities', () => {
  it('disables an unsupported action with the agent reason and leaves others alone', () => {
    const acts = getContainerActions(
      app,
      host({
        'container.stop': { supported: false, via: 'cli', reason: 'containerd is monitor-only' },
        'container.start': { supported: true },
      }),
    );
    expect(acts.stop).toEqual({ enabled: false, reason: 'containerd is monitor-only' });
    expect(acts.start.enabled).toBe(true);
  });

  it('falls back to a generic reason when the agent gives none', () => {
    const acts = getContainerActions(app, host({ 'container.kill': { supported: false } }));
    expect(acts.kill.enabled).toBe(false);
    expect(acts.kill.reason).toMatch(/not supported/i);
  });

  it('maps pause and unpause onto container.pause', () => {
    const caps = { 'container.pause': { supported: false, reason: 'no pause' } };
    const acts = getContainerActions(app, host(caps));
    expect(acts.pause.enabled).toBe(false);
    expect(acts.unpause.enabled).toBe(false);
    expect(acts.unpause.reason).toBe('no pause');
  });

  it('maps files.read and files.write to their own keys', () => {
    const acts = getContainerActions(app, host({ 'container.files.write': { supported: false, reason: 'ro' } }));
    expect(acts['files.read'].enabled).toBe(true);
    expect(acts['files.write'].enabled).toBe(false);
  });
});

describe('getContainerActions: Conman system containers', () => {
  it('blocks stop, kill, pause and remove but keeps start and restart', () => {
    const acts = getContainerActions(system, host());
    expect(acts.stop.enabled).toBe(false);
    expect(acts.kill.enabled).toBe(false);
    expect(acts.pause.enabled).toBe(false);
    expect(acts.remove.enabled).toBe(false);
    expect(acts.restart.enabled).toBe(true);
    expect(acts.start.enabled).toBe(true);
    expect(acts.stop.reason).toMatch(/Protected/);
  });

  it('accepts the inspect-style Name/Image fields', () => {
    const acts = getContainerActions({ Name: '/conman-agent', Image: 'x' }, host());
    expect(acts.remove.enabled).toBe(false);
  });
});

describe('getContainerActions: kubelet ownership', () => {
  const pod = {
    name: 'api-7f9c',
    image: 'api:1',
    state: 'running',
    ownership: { kind: 'kubelet' as const, scope: 'default', workload: 'api-7f9c', pod: 'api-7f9c' },
  };

  it('blocks start, remove and update with kubectl hints', () => {
    const acts = getContainerActions(pod, host());
    expect(acts.start.enabled).toBe(false);
    expect(acts.remove.enabled).toBe(false);
    expect(acts.update.enabled).toBe(false);
    expect(acts.remove.hint).toBe('kubectl delete pod api-7f9c -n default');
    expect(acts.start.reason).toMatch(/kubelet/i);
  });

  it('allows stop, kill and restart with the re-create warning', () => {
    const acts = getContainerActions(pod, host());
    for (const key of ['stop', 'kill', 'restart'] as const) {
      expect(acts[key].enabled, key).toBe(true);
      expect(acts[key].warning, key).toBe('Kubelet will re-create it');
    }
  });

  it('blocks stop, kill, restart and pause in kube-system by default', () => {
    const sys = { ...pod, ownership: { kind: 'kubelet' as const, scope: 'kube-system', pod: 'coredns' } };
    const acts = getContainerActions(sys, host());
    for (const key of ['stop', 'kill', 'restart', 'pause'] as const) {
      expect(acts[key].enabled, key).toBe(false);
      expect(acts[key].reason, key).toMatch(/kube-system/);
    }
    // Start still gets the kubelet block; the namespace rule does not add a second message.
    expect(acts.start.enabled).toBe(false);
  });

  it('honours a custom protected namespace list', () => {
    const sys = { ...pod, ownership: { kind: 'kubelet' as const, scope: 'kube-system' } };
    const acts = getContainerActions(sys, host(), { protectedNamespaces: ['payments'] });
    expect(acts.stop.enabled).toBe(true);
    const pay = { ...pod, ownership: { kind: 'kubelet' as const, scope: 'payments' } };
    expect(getContainerActions(pay, host(), { protectedNamespaces: ['payments'] }).stop.enabled).toBe(false);
  });

  it('lets a capability block win over the kubelet warning', () => {
    const acts = getContainerActions(pod, host({ 'container.stop': { supported: false, reason: 'no stop' } }));
    expect(acts.stop.enabled).toBe(false);
    expect(acts.stop.reason).toBe('no stop');
    expect(acts.stop.warning).toBeUndefined();
  });
});

describe('getContainerActions: swarm and replica groups', () => {
  it('blocks remove for swarm tasks and warns on stop', () => {
    const task = { name: 'svc.1', image: 'x', ownership: { kind: 'swarm' as const, workload: 'svc' } };
    const acts = getContainerActions(task, host());
    expect(acts.remove.enabled).toBe(false);
    expect(acts.remove.reason).toMatch(/svc/);
    expect(acts.stop.enabled).toBe(true);
    expect(acts.stop.warning).toMatch(/reschedule/);
  });

  it('tells the user to scale down a replica group instead of removing a member', () => {
    const member = { name: 'grp-2', image: 'x', ownership: { kind: 'replica_group' as const, workload: 'grp' } };
    const acts = getContainerActions(member, host());
    expect(acts.remove.enabled).toBe(false);
    expect(acts.remove.reason).toMatch(/scale down the group/);
    expect(acts.stop.enabled).toBe(true);
  });

  it('warns that the replica controller restarts a stopped or killed member', () => {
    const member = { name: 'grp-2', image: 'x', ownership: { kind: 'replica_group' as const, workload: 'grp' } };
    const acts = getContainerActions(member, host());
    expect(acts.stop.warning).toMatch(/replica controller will restart/);
    expect(acts.kill.warning).toMatch(/replica controller will restart/);
    expect(acts.restart.warning).toBeUndefined();
  });

  it('leaves compose and podman-pod containers unrestricted by ownership', () => {
    const compose = { name: 'db', image: 'pg', ownership: { kind: 'compose' as const } };
    const pod = { name: 'p', image: 'x', ownership: { kind: 'podman_pod' as const } };
    expect(getContainerActions(compose, host()).remove.enabled).toBe(true);
    expect(getContainerActions(pod, host()).remove.enabled).toBe(true);
  });
});

describe('helpers', () => {
  it('getHostCapability reports missing maps and keys as supported', () => {
    expect(getHostCapability(host(), 'image.prune')).toEqual({ supported: true });
    expect(getHostCapability(host({}), 'image.prune')).toEqual({ supported: true });
  });

  it('getHostCapabilitiesAll returns the first unsupported key', () => {
    const h = host({
      'volume.remove': { supported: false, reason: 'volumes read-only' },
      'image.prune': { supported: false, reason: 'later' },
    });
    const res = getHostCapabilitiesAll(h, ['container.remove', 'volume.remove', 'image.prune']);
    expect(res).toEqual({ supported: false, reason: 'volumes read-only' });
    expect(getHostCapabilitiesAll(h, ['container.remove'])).toEqual({ supported: true });
  });

  it('actionTitle shows the reason when blocked, the label otherwise, and appends warnings', () => {
    expect(actionTitle({ enabled: false, reason: 'nope' }, 'Stop')).toBe('nope');
    expect(actionTitle({ enabled: true }, 'Stop')).toBe('Stop');
    expect(actionTitle({ enabled: true, warning: 'careful' }, 'Stop')).toBe('Stop (careful)');
  });
});
