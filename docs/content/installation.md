---
title: Installation
weight: 1
---

Agency is one static executable, `agency`, that is both the server and the CLI. Install a release as an archive or run the Docker image. To build from source instead, see [CONTRIBUTING.md](https://github.com/jakubdyszkiewicz/agency/blob/main/CONTRIBUTING.md): `mise run build` writes `bin/agency`.

## Release archives

Every `v*` release on [GitHub](https://github.com/jakubdyszkiewicz/agency/releases) has a `tar.gz` archive per platform (Linux and macOS, amd64 and arm64) and a `checksums.txt` file. Download the archive for your platform and the checksums, verify the archive and put `agency` on your PATH:

```sh
VERSION=0.1.0   # the release without its leading v
ARCHIVE="agency_${VERSION}_linux_amd64.tar.gz"   # or darwin / arm64
BASE="https://github.com/jakubdyszkiewicz/agency/releases/download/v${VERSION}"
curl -fsSLO "$BASE/$ARCHIVE" -O "$BASE/agency_${VERSION}_checksums.txt"
sha256sum --ignore-missing -c "agency_${VERSION}_checksums.txt"   # shasum -a 256 -c on macOS
tar -xzf "$ARCHIVE" agency
install -m 0755 agency ~/.local/bin/agency   # any directory on your PATH
```

The binaries are not signed or notarized. macOS may block a downloaded binary; remove the quarantine attribute with `xattr -d com.apple.quarantine agency`.

## Check the version

```sh
agency version     # also: agency --version
```

It prints the version, the commit and the build date, for example `agency 0.1.0 (commit 3a55b48…, built 2026-11-28T13:26:58Z)`. A build from source prints `dev` as the version.

## Docker image

Multi-arch images (linux/amd64 and linux/arm64) are published to the GitHub Container Registry as `ghcr.io/jakubdyszkiewicz/agency`, tagged `X.Y.Z`, `X.Y` and `latest`. The image runs `agency serve` and includes `gh` for [pull request babysitting](/features/pull-requests.md). Pin a full version in production:

```sh
docker run -d --name agency \
  -p 127.0.0.1:8080:8080 \
  -e AGENCY_SIGNING_KEY="$(cat /path/to/private/signing-key)" \
  -e AGENCY_SERVER_DB_PATH=/data/agency.db \
  -e AGENCY_SERVER_PASEO_HOST=paseo.example:6767 \
  -v agency-data:/data \
  ghcr.io/jakubdyszkiewicz/agency:0.1.0
```

- `AGENCY_SIGNING_KEY` (at least 32 bytes) signs every token. Keep it together with the database; losing it invalidates all tokens.
- `AGENCY_SERVER_DB_PATH` defaults to `/tmp/agency.db` in the image, which disappears with the container. Point it into a volume as above.
- `AGENCY_SERVER_PASEO_HOST` is the Paseo daemon endpoint. Set `AGENCY_SERVER_ADVERTISED_URL` to an address agents can reach.

Issue an admin token with `docker exec agency agency token issue --name operator`, with the signing key in the container's environment. [Run Agency in production](/guides/operations.md) covers persistent installations and the other settings, and [configuration](/reference/environment.md) lists every variable.

Next, follow the [Quick start](/getting-started.md).
