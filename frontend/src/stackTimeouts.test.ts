/**
 * Guard for the stack import/export timeout chain.
 *
 * A git import or push runs for minutes. Four layers sit between the browser
 * and `git clone`, and the *shortest* one decides when the operation fails —
 * which is a miserable bug to debug, because each layer reports the failure
 * differently (axios abort, listener reset, proxy timeout, agent context
 * deadline) and only the last one names git.
 *
 * The chain has to stay strictly decreasing, so the layer closest to the work
 * is the one that gives up first and can say why:
 *
 *   browser > control-plane listener > agent proxy > agent git budget
 *
 * An earlier revision had the proxy at 30s while the agent budgeted 120s, so
 * every slow clone died at the control plane with an anonymous 502. Each number
 * is a named constant in another module, so this test reads the real values
 * instead of restating them.
 */
import { existsSync, readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { describe, expect, it } from 'vitest';

function findRepoRoot(): string {
  let dir = process.cwd();
  for (let up = 0; up < 6; up += 1) {
    if (existsSync(resolve(dir, 'agent', 'internal', 'stack', 'gitrepo.go'))) return dir;
    dir = resolve(dir, '..');
  }
  throw new Error(`agent/internal/stack/gitrepo.go not found while walking up from ${process.cwd()}`);
}

const repoRoot = findRepoRoot();

/** First `name = <n> * time.<Unit>` in a Go source file, returned in seconds. */
function goSecondsConstant(relPath: string, name: string): number {
  const source = readFileSync(resolve(repoRoot, relPath), 'utf8');
  const match = source.match(new RegExp(`${name}\\s*=\\s*(\\d+)\\s*\\*\\s*time\\.Second`));
  if (!match) throw new Error(`${name} not found as an N * time.Second constant in ${relPath}`);
  return Number(match[1]);
}

/** First `name = <number>` in a TypeScript file (module-level constant). */
function numberConst(relPath: string, name: string): number {
  const source = readFileSync(resolve(repoRoot, relPath), 'utf8');
  const match = source.match(new RegExp(`${name}\\s*=\\s*(\\d+)`));
  if (!match) throw new Error(`${name} not found in ${relPath}`);
  return Number(match[1]);
}

const agentGitTimeoutMs = goSecondsConstant('agent/internal/stack/gitrepo.go', 'DefaultGitTimeout') * 1000;
const proxyLongMs = goSecondsConstant('backend/internal/api/agent_proxy.go', 'AgentProxyLongTimeout') * 1000;
const proxyLongHeaderMs =
  goSecondsConstant('backend/internal/api/agent_proxy.go', 'agentProxyLongHeaderTimeout') * 1000;
const browserStackOpMs = numberConst('frontend/src/services/api.ts', 'STACK_OP_TIMEOUT');

/**
 * The listener is not a hand-typed number: `serverWriteTimeout` is defined as
 * `api.AgentProxyLongTimeout + <margin>`, so moving the proxy budget moves the
 * listener with it. Assert that derivation rather than a literal, otherwise this
 * test would pin a number the server never uses.
 */
function listenerMarginSeconds(): number {
  const source = readFileSync(resolve(repoRoot, 'backend/cmd/server/main.go'), 'utf8');
  const match = source.match(/serverWriteTimeout\s*=\s*api\.AgentProxyLongTimeout\s*\+\s*(\d+)\s*\*\s*time\.Second/);
  if (!match) {
    throw new Error(
      'serverWriteTimeout must be derived from api.AgentProxyLongTimeout; a hand-typed literal ' +
        'here is what let the listener cut a proxied git clone',
    );
  }
  return Number(match[1]);
}

const listenerMs = proxyLongMs + listenerMarginSeconds() * 1000;

describe('stack operation timeout chain', () => {
  it('lets the agent give up before the proxy does', () => {
    expect(proxyLongMs).toBeGreaterThan(agentGitTimeoutMs);
  });

  it('does not cut the response header before the agent can answer', () => {
    expect(proxyLongHeaderMs).toBeGreaterThanOrEqual(agentGitTimeoutMs);
  });

  it('lets the proxy give up before the control-plane listener does', () => {
    expect(listenerMs).toBeGreaterThan(proxyLongMs);
  });

  it('lets the listener give up before the browser does', () => {
    expect(browserStackOpMs).toBeGreaterThan(listenerMs);
  });

  it('gives stack operations the shared budget rather than a one-off number', () => {
    const modals = ['ImportStackModal.tsx', 'ExportStackModal.tsx'];
    const offenders: string[] = [];
    for (const file of modals) {
      const source = readFileSync(resolve(repoRoot, 'frontend/src/components/stacks', file), 'utf8');
      // `timeout: 180000` would work today and rot the moment the server budget
      // moves, so the constant is the only accepted spelling.
      for (const line of source.split('\n')) {
        if (/timeout:\s*\d/.test(line)) offenders.push(`${file}: ${line.trim()}`);
      }
    }
    expect(offenders).toEqual([]);
  });
});
