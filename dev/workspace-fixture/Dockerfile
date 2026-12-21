FROM golang:1.25.11-alpine AS build
WORKDIR /src
COPY backend/go.mod backend/go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY backend/internal/controlplane/workspaceruntime/testdata/fixture/ ./fixture/
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -trimpath -o /runtime-fixture ./fixture

FROM golang:1.25.11-alpine
RUN apk add --no-cache git ca-certificates
COPY --from=build /runtime-fixture /runtime-fixture
USER 1000:1000
ENTRYPOINT ["/runtime-fixture"]
