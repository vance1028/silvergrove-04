# syntax=docker/dockerfile:1

# ---- Build stage ----
# Uses the pinned Go 1.26 image (never "latest"). $BUILDPLATFORM lets buildx
# run the compiler natively and cross-compile via GOARCH for amd64/arm64.
FROM --platform=$BUILDPLATFORM golang:1.26 AS builder
ARG TARGETOS=linux
ARG TARGETARCH
WORKDIR /src
COPY go.mod ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -ldflags="-s -w" -trimpath -o /out/freightcoord ./cmd/server

# ---- Runtime stage ----
# Minimal image: only the static binary + CA certs + timezone data.
FROM alpine:3.20
RUN apk add --no-cache ca-certificates tzdata
COPY --from=builder /out/freightcoord /usr/local/bin/freightcoord
EXPOSE 52958
ENTRYPOINT ["freightcoord"]
