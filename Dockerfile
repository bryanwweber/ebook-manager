FROM golang:1.27.5 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
COPY internal/adept/*.go ./internal/adept/
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /ebook-manager . && \
    mkdir -p /data/inbox /data/library

FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /ebook-manager /ebook-manager
COPY --from=build --chown=10001:10001 /data /data
ENV EBOOK_LIBRARY=/data/library \
    EBOOK_INBOX=/data/inbox \
    EBOOK_ACTIVATION=/run/ebook-manager/activation
USER 10001:10001
EXPOSE 8080
ENTRYPOINT ["/ebook-manager"]
