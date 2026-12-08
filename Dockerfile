# syntax=docker/dockerfile:1

# Tahap build: satu image menghasilkan tiga binary (api, worker, migrate),
# semuanya statis (CGO_ENABLED=0) supaya tahap runtime tidak butuh libc.
FROM golang:1.23-alpine AS build

WORKDIR /src

# go.mod/go.sum dulu: layer download dependency tetap ter-cache selama
# dependency tidak berubah.
COPY go.mod go.sum ./
RUN go mod download

COPY cmd ./cmd
COPY internal ./internal

ENV CGO_ENABLED=0 GOOS=linux
RUN go build -trimpath -ldflags="-s -w" -o /out/api ./cmd/api \
 && go build -trimpath -ldflags="-s -w" -o /out/worker ./cmd/worker \
 && go build -trimpath -ldflags="-s -w" -o /out/migrate ./cmd/migrate

# Tahap runtime: alpine secukupnya untuk ca-certificates dan wget (dipakai
# healthcheck compose). Jalan sebagai user non-root tanpa akses tulis.
FROM alpine:3.20

RUN apk add --no-cache ca-certificates \
 && adduser -D -H -u 10001 app

COPY --from=build /out/ /usr/local/bin/

USER app

# api adalah default; compose memilih binary lain lewat `command:`.
EXPOSE 8080 9091
CMD ["/usr/local/bin/api"]
