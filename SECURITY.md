# Security Policy

AirGap-LLM is meant to run on computers the user may not fully control, so we treat
local attack surface seriously.

## Threat model (v0.1)

| Concern | Mitigation |
|---|---|
| Network exposure | UI and model servers bind to 127.0.0.1 only. |
| Malicious websites in the same browser (CSRF) | Every API call requires a random per-session token embedded in the UI page. |
| DNS rebinding | Requests whose `Host` is not `127.0.0.1`/`localhost` are rejected. |
| Other local processes using a loaded model | Each llama.cpp server is started with a random `--api-key` known only to the AirGap-LLM proxy. (llamafile is not protected this way.) |
| Tampered / corrupted downloads | SHA-256 verification against Hugging Face LFS hashes and GitHub asset digests; downloads restricted to HTTPS on Hugging Face/GitHub hosts (redirects included). |
| Path traversal | Model file names are validated; archive extraction rejects paths escaping the target folder. |
| XSS from model names/outputs | All remote and model text is HTML-escaped before rendering; strict Content-Security-Policy (no inline scripts, no external origins). |
| Orphaned processes | Engines run in a Windows Job Object / Unix process group and are stopped on exit. |

Known limits: data on the stick (models, chats) is not encrypted yet. Anyone with the
stick can read your saved chats. Encryption is on the roadmap.

## Reporting a vulnerability

Please open a private security advisory on GitHub
(Security → Report a vulnerability) rather than a public issue.
