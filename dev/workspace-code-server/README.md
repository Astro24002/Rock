# Local code-server environment

An optional usable Web IDE image for the Docker runtime (Linux amd64). Download the pinned upstream release and build from the repository root:

```bash
mkdir -p .local/controlplane-dev/code-server-release
curl -fL -C - -o .local/controlplane-dev/code-server-release/code-server.tar.gz \
  https://github.com/coder/code-server/releases/download/v4.143.1/code-server-4.143.1-linux-amd64.tar.gz
docker build --build-context code_server_release=.local/controlplane-dev/code-server-release \
  -f dev/workspace-code-server/Dockerfile -t rock-workspace-code-server:local .
```

Push it to your image registry and register its **immutable digest** in Development Environments. Use IDE port `8080`, entry path `/`, health path `/healthz`, SSH port `2222`, SSH user `coder`, run user `1000:1000`, and the image's default entrypoint. Do not publish the image's unauthenticated IDE directly; Rock's authenticated gateway is its access boundary.

Code and IDE state use the Workspace volume. Editor data and the generated SSH host key live under `.git/rock-environment`, keeping them out of normal commits. In Docker, the SSH daemon reads authorized keys synchronized by the Worker under `.git/rock-environment/ssh/authorized_keys`. In a Kubernetes Sandbox, the Worker mounts the public-key ConfigMap read-only at `/run/rock-ssh`; `ROCK_SSH_AUTHORIZED_KEYS_FILE` selects this projection. The image reads it through a root-owned AuthorizedKeysCommand with StrictModes enabled. Users authenticate through the restricted SSH gateway; keys are registered and revoked in the console. Passwords, agent forwarding and TCP forwarding are disabled. No AI tools or provider credentials are bundled.

The Dockerfile pins the Ubuntu base digest and verifies the code-server 4.143.1 archive against the SHA-256 published on the [upstream release](https://github.com/coder/code-server/releases/tag/v4.143.1). The named build context keeps the downloaded archive separate from project source. Workspace records always pin the resulting image digest. Update and rebuild deliberately instead of changing an existing environment version. Other architectures require their matching release and checksum.
