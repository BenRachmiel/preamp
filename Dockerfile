FROM golang:1.26-alpine AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w -X github.com/BenRachmiel/preamp/internal/api.ServerVersion=$VERSION" -o /preamp ./cmd/preamp/

FROM scratch
COPY --from=builder /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=builder /preamp /preamp
EXPOSE 4533 4534
ENTRYPOINT ["/preamp"]
