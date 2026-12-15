import { describe, it, expect } from 'vitest';
import { parseContainerPorts } from './ports';

// protocol.Port JSON shape as the agents emit it.
const port = (over: Record<string, unknown>) => ({
  private_port: 80,
  public_port: 8080,
  type: 'tcp',
  ...over,
});

describe('parseContainerPorts bind IP display', () => {
  it('shows a plain pub:priv for the wildcard bind', () => {
    const [p] = parseContainerPorts([port({ ip: '0.0.0.0' })], 'conman-host');
    expect(p.display).toBe('8080:80');
    expect(p.url).toBe('http://localhost:8080');
  });

  it('omits the prefix when no bind IP is reported', () => {
    const [p] = parseContainerPorts([port({})], 'conman-host');
    expect(p.display).toBe('8080:80');
    expect(p.url).toBe('http://localhost:8080');
  });

  it.each(['127.0.0.1', '10.0.0.5', '::1'])('prefixes the specific bind %s into display and URL', (ip) => {
    const [p] = parseContainerPorts([port({ ip })], 'conman-host');
    expect(p.display).toBe(`${ip}:8080:80`);
    expect(p.url).toBe(`http://${ip}:8080`);
  });

  it('treats the "*" wildcard as unpinned', () => {
    const [p] = parseContainerPorts([port({ ip: '*' })], 'conman-host');
    expect(p.display).toBe('8080:80');
  });

  it('uses the remote agent IP for unpinned ports on remote hosts', () => {
    const [p] = parseContainerPorts([port({ ip: '0.0.0.0' })], { name: 'edge', ip: '10.10.110.42' });
    expect(p.display).toBe('8080:80');
    expect(p.url).toBe('http://10.10.110.42:8080');
  });
});
