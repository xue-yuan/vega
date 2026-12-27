# syntax=docker/dockerfile:1
#
# Runs the server on any container host (Fly.io, Railway, Render, a VPS). The
# binary carries its migrations and HTML pages, so the image is the binary and
# nothing else.

FROM golang:1.27-alpine AS build
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/server . \
 && mkdir -p /out/data/uploads

# distroless/static ships CA certificates (for Postgres/Redis/S3 over TLS and
# Google token validation) and runs as an unprivileged user.
FROM gcr.io/distroless/static-debian12:nonroot

COPY --from=build /out/server /server
# Only used with UPLOAD_STORAGE=local. Mount a volume here, or uploads vanish
# with the container.
COPY --from=build --chown=nonroot:nonroot /out/data /data

ENV PORT=8000 \
    UPLOADS_DIR=/data/uploads

EXPOSE 8000
ENTRYPOINT ["/server"]
