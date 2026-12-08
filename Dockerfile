# syntax=docker/dockerfile:1
FROM --platform=$BUILDPLATFORM golang:1.27 AS build
ARG TARGETOS TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ cmd/
COPY internal/ internal/
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w" -o /out/cloud-in-k8s ./cmd/cloud-in-k8s

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/cloud-in-k8s /cloud-in-k8s
USER 65532:65532
ENTRYPOINT ["/cloud-in-k8s"]
