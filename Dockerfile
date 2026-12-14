FROM golang:1.25-alpine AS builder

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/unsung ./cmd/unsung

FROM alpine:3.20

RUN apk add --no-cache ca-certificates tzdata \
    && adduser -D -H -u 10001 unsung

WORKDIR /app
COPY --from=builder /out/unsung /usr/local/bin/unsung
COPY migrations ./migrations
COPY fixtures ./fixtures

USER unsung
EXPOSE 8080

ENTRYPOINT ["/usr/local/bin/unsung"]
