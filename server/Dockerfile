FROM docker.io/library/golang:1.26-alpine AS build
WORKDIR /src
COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X github.com/CodeNeedsCoffee/Percolate/server/internal/httpapi.Version=${VERSION}" -o /percolate ./cmd/percolate

FROM docker.io/library/alpine:3.22
RUN apk add --no-cache ca-certificates ffmpeg postgresql17-client && adduser -D -u 10001 percolate \
    && mkdir /library /backups && chown percolate /library /backups  # a new volume takes this ownership
COPY --from=build /percolate /usr/local/bin/percolate
USER percolate
EXPOSE 8440
ENTRYPOINT ["percolate"]
