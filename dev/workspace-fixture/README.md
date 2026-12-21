# Workspace Runtime Test Fixture

This image is only for integration checks. It supplies Git, a real HTTP health endpoint on 8080 and an SSH protocol server on 2222 that rejects all user logins. It is not an IDE or a default development environment.

Build from the repository root:

```bash
docker build -t rock-workspace-runtime-fixture:local -f dev/workspace-fixture/Dockerfile .
```

Push the image to a test registry reachable by the local Docker daemon and use its resulting immutable `image@sha256:...` reference. Then run the opt-in adapter test with a statically linked Linux Worker matching the Docker host architecture:

```bash
cd backend
CGO_ENABLED=0 go build -o /tmp/rock-runtime-test-probe ./cmd/controlplane-worker
ROCK_RUNTIME_TEST_IMAGE='your-test-registry/fixture@sha256:...' \
ROCK_RUNTIME_TEST_PROBE=/tmp/rock-runtime-test-probe \
  go test ./internal/controlplane/workspaceruntime -run TestDockerProvisioning -count=1 -v
```

The test requires `/var/run/docker.sock` and public access to the small `octocat/Hello-World` repository. It creates and removes only its own Workspace containers, networks and volumes under `rock-runtime-check`. It verifies a fixed Commit, independent service checks, retained user files, cleanup of an abandoned initialization container, resource ownership refusal and readiness timeout.
