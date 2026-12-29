FROM golang:1.27.5 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
COPY editor/ ./editor/
COPY internal/adept/*.go ./internal/adept/
COPY internal/epub/*.go ./internal/epub/
COPY internal/metadata/*.go ./internal/metadata/
COPY internal/library/*.go internal/library/*.sql ./internal/library/
RUN go mod vendor && \
    CGO_ENABLED=0 go build -mod=vendor -trimpath -ldflags="-s -w" -o /ebook-manager . && \
    mkdir -p /data/inbox /data/library
COPY LICENSE NOTICE Dockerfile .dockerignore ./
# Ship the exact application and dependency sources used for this binary.
RUN tar -czf /source.tar.gz LICENSE NOTICE Dockerfile .dockerignore go.mod go.sum *.go editor internal vendor

FROM scratch
LABEL org.opencontainers.image.licenses="GPL-3.0-only"
COPY --from=build /src/LICENSE /src/NOTICE /source.tar.gz /usr/share/doc/ebook-manager/
COPY --from=build /usr/local/go/LICENSE /usr/share/doc/ebook-manager/LICENSE.go
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /ebook-manager /ebook-manager
COPY --from=build --chown=10001:10001 /data /data
ENV EBOOK_LIBRARY=/data/library \
    EBOOK_INBOX=/data/inbox \
    EBOOK_ACTIVATION=/run/ebook-manager/activation
USER 10001:10001
EXPOSE 8080
ENTRYPOINT ["/ebook-manager"]
