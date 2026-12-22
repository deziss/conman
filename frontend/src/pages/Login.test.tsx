import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter } from 'react-router-dom';

/**
 * The previous sign-in form was a bare card: labels were not associated with
 * their inputs, autoComplete="off" blocked password managers, submission had no
 * state, and failures were painted on screen without being announced. These
 * tests pin the fixes rather than the styling.
 */
// vi.mock factories are hoisted above these declarations, so the doubles have to
// be created through vi.hoisted to be initialised first.
const mocks = vi.hoisted(() => ({ login: vi.fn(), navigate: vi.fn() }));
const { login } = mocks;

vi.mock('../services/api', () => ({
  default: { post: (...args: unknown[]) => mocks.login(...args) },
}));
vi.mock('../contexts/AuthContext', () => ({
  useAuth: () => ({
    login: mocks.login,
    isAuthenticated: false,
    loading: false,
    logout: vi.fn(),
    user: null,
  }),
}));
vi.mock('../contexts/ThemeContext', () => ({
  useTheme: () => ({ theme: 'dark', toggleTheme: vi.fn(), setTheme: vi.fn() }),
}));
vi.mock('react-router-dom', async () => {
  const actual = await vi.importActual<typeof import('react-router-dom')>('react-router-dom');
  return { ...actual, useNavigate: () => mocks.navigate };
});

const renderLogin = async () => {
  const { Login } = await import('../pages/Login');
  return render(
    <MemoryRouter>
      <Login />
    </MemoryRouter>
  );
};

beforeEach(() => {
  vi.clearAllMocks();
});

describe('Login form semantics', () => {
  it('associates every visible label with a real control', async () => {
    await renderLogin();
    const labels = Array.from(document.querySelectorAll('label'));
    expect(labels.length).toBeGreaterThan(1);
    for (const label of labels) {
      const forId = label.getAttribute('for');
      expect(forId, 'label without a for attribute').toBeTruthy();
      expect(
        document.getElementById(forId as string),
        `label "${label.textContent}" points at a missing id`
      ).not.toBeNull();
    }
  });

  it('lets a password manager fill the account', async () => {
    await renderLogin();
    expect(screen.getByLabelText('Email').getAttribute('autocomplete')).toBe('username');
    expect(screen.getByLabelText('Password').getAttribute('autocomplete')).toBe(
      'current-password'
    );
    expect(document.querySelector('form')?.getAttribute('autocomplete')).not.toBe('off');
  });

  it('reveals the password on request instead of forcing retyping', async () => {
    const user = userEvent.setup();
    await renderLogin();
    const input = screen.getByLabelText('Password');
    expect(input).toHaveAttribute('type', 'password');
    await user.click(screen.getByRole('button', { name: /show/i }));
    expect(input).toHaveAttribute('type', 'text');
  });

  it('refuses an empty submission without calling the API', async () => {
    const user = userEvent.setup();
    await renderLogin();
    await user.click(screen.getByRole('button', { name: /sign in/i }));
    expect(login).not.toHaveBeenCalled();
    expect(screen.getByRole('status')).toBeTruthy();
  });

  it('marks the invalid field for assistive tech', async () => {
    const user = userEvent.setup();
    await renderLogin();
    await user.type(screen.getByLabelText('Email'), 'ops@example.com');
    await user.click(screen.getByRole('button', { name: /sign in/i }));
    const password = screen.getByLabelText('Password');
    expect(password).toHaveAttribute('aria-invalid', 'true');
    const describedBy = password.getAttribute('aria-describedby');
    expect(describedBy).toBeTruthy();
    for (const id of describedBy!.split(' ')) {
      expect(document.getElementById(id)).not.toBeNull();
    }
  });

  it('sends the credentials in the username field the API expects', async () => {
    const user = userEvent.setup();
    login.mockResolvedValue({ data: { access_token: 'tok' } });
    await renderLogin();
    await user.type(screen.getByLabelText('Email'), 'admin@example.com');
    await user.type(screen.getByLabelText('Password'), 'secret');
    await user.click(screen.getByRole('button', { name: /sign in/i }));
    expect(login).toHaveBeenCalledWith('/auth/login', {
      username: 'admin@example.com',
      password: 'secret',
    });
  });

  it('does not reveal whether the account exists when the API rejects', async () => {
    const user = userEvent.setup();
    login.mockRejectedValue(new Error('Request failed with status code 401'));
    await renderLogin();
    await user.type(screen.getByLabelText('Email'), 'nobody@example.com');
    await user.type(screen.getByLabelText('Password'), 'wrong');
    await user.click(screen.getByRole('button', { name: /sign in/i }));
    const message = await screen.findByRole('status');
    expect(message.textContent).toMatch(/not accepted/i);
    expect(message.textContent?.toLowerCase()).not.toContain('unknown');
    expect(message.textContent).not.toMatch(/401|axios|Request failed/);
  });
});