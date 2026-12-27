# Security

## Report a weakness

Please do not open a public issue. Use
[Report a vulnerability](https://github.com/GrimbiXcode/Go-RED/security/advisories/new)
on GitHub: only the maintainers can read it. Say which version it is, what
somebody could do, and how to see it. If the page is not available, open an issue
that only asks for a private contact.

This is a project without paid staff, so there is no promised time for an answer.
When it is fixed, the notes of the release say so, and name you if you like.

## Supported versions

Only the latest release gets fixes.

## What helps you check a release

- `gh attestation verify <file> -R GrimbiXcode/Go-RED` tells whether a download was built from this repository.
- The `*.sbom.json` files list what is inside each archive and the editor (SPDX).
- `checksums.txt` has the SHA-256 of every file.

How to run Go-RED safely is in
[docs/CONFIGURATION.md](docs/CONFIGURATION.md#who-can-reach-the-server).
