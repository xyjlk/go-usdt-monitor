# Security Policy

## Supported versions

Security fixes are provided for the latest released minor version.

| Version | Supported |
|---|---|
| 0.1.x | Yes |
| < 0.1 | No |

## Reporting a vulnerability

Please do not open a public issue for security-sensitive reports. Use GitHub's
private vulnerability reporting:

https://github.com/xyjlk/go-usdt-monitor/security/advisories/new

Include:

- the affected version or commit;
- a minimal reproduction;
- the impact and any known mitigations.

Do not include live API keys, private RPC URLs, or user data. The SDK redacts RPC
URLs from its own errors, but callers are responsible for redacting their own
logs and configuration.

## Scope notes

This SDK is a chain-event listener, not a custody or accounting system. It does
not manage private keys, sign transactions, or guarantee exactly-once delivery.
Applications must use the supplied idempotency key and handle chain
reorganizations.
