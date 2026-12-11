# See docs/release-artifact-policy.md for the release toolchain contract.
FROM golang:1.26.11@sha256:dd1390438221f8eeb6ac8d2c298a22a55a7212a09d2e66bee100f6103e036d62 AS build

WORKDIR /app

ARG VERSION=localdev
ARG REVISION=unknown

COPY Makefile go.mod go.sum ./
COPY cmd ./cmd
COPY internal ./internal
COPY mongoarchive ./mongoarchive
COPY mongounarchive ./mongounarchive
COPY postgresarchive ./postgresarchive
COPY postgresunarchive ./postgresunarchive
COPY notification ./notification
COPY storage ./storage
COPY utils ./utils
RUN make build VERSION="${VERSION}"

# See https://hub.docker.com/_/alpine/tags
FROM alpine:3.25.0@sha256:69447917796609cfd4bc55d0e4989e311549510ca3c5ee4eb768e25dce5f78bc

ARG VERSION=localdev
ARG REVISION=unknown
ARG SOURCE=https://github.com/egose/database-tools
ARG POSTGRESQL_CLIENT_PACKAGE=postgresql18-client=18.7-r0

LABEL org.opencontainers.image.title="database-tools" \
      org.opencontainers.image.description="MongoDB and PostgreSQL archive and restore tools" \
      org.opencontainers.image.source="${SOURCE}" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.revision="${REVISION}" \
      org.opencontainers.image.licenses="Apache-2.0"

RUN adduser -D -u 1000 nonroot

RUN apk --no-cache add tzdata "${POSTGRESQL_CLIENT_PACKAGE}" \
    && install -d -m 0700 -o nonroot -g nonroot /home/nonroot/tmp /home/nonroot/work

COPY --from=build /app/dist/mongo-archive /usr/local/bin/mongo-archive
COPY --from=build /app/dist/mongo-unarchive /usr/local/bin/mongo-unarchive
COPY --from=build /app/dist/postgres-archive /usr/local/bin/postgres-archive
COPY --from=build /app/dist/postgres-unarchive /usr/local/bin/postgres-unarchive
COPY --from=build /app/dist/backup-server /usr/local/bin/backup-server

USER nonroot

WORKDIR /home/nonroot/work

ENV TZ=America/Vancouver
ENV TMPDIR=/home/nonroot/tmp
