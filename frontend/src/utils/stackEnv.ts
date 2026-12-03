// Pure helpers and types for the stack details flow, kept out of the page
// component (react-refresh only-export-components) so they can be imported
// and tested independently.

export interface Stack {
    ID: number;
    Name: string;
    Status: string;
    Message: string;
    ComposeContent: string;
    EnvContent: string;
    CreatedAt: string;
    containers: {
        Name: string;
        State: string;
        Service: string;
        // Mirrors service.ContainerInfo.Publishers in backend/internal/service/compose.go
        Publishers: {
            URL: string;
            TargetPort: number;
            PublishedPort: number;
            Protocol: string;
        }[];
    }[];
}

/**
 * Raw `.env` as learned from `GET /stacks/{id}/environment`.
 * `null` means the environment is UNAVAILABLE (403 missing `stacks_secrets:read`,
 * or any other failure) — which is deliberately different from `''`, an
 * environment that was loaded and is genuinely empty.
 */
export type StackEnvironmentState = string | null;

/** Only a string means the real `.env` is known and may be written back. */
export const isEnvAvailable = (env: StackEnvironmentState): env is string => typeof env === 'string';

/**
 * Builds the display view of a stack. Unavailable and empty both render as a
 * blank editor; use `isEnvAvailable` to decide whether the value is writable.
 */
export const mergeStackEnvironment = (stack: Stack, envContent: StackEnvironmentState): Stack => ({
    ...stack,
    EnvContent: typeof envContent === 'string' ? envContent : ''
});

export interface StackUpdatePayload {
    name?: string;
    compose_content: string;
    env_content?: string;
}

/**
 * `PUT /stacks/{id}` body. The backend treats a present `env_content` key as an
 * explicit replacement (it truncates the on-disk `.env` and redeploys), so the
 * key is emitted only when the current `.env` was actually loaded. Never send
 * a value that was never read.
 */
export const buildStackUpdatePayload = (args: {
    name?: string;
    composeContent: string;
    envText: string;
    envAvailable: boolean;
}): StackUpdatePayload => {
    const payload: StackUpdatePayload = { name: args.name, compose_content: args.composeContent };
    if (args.envAvailable) payload.env_content = args.envText;
    return payload;
};
