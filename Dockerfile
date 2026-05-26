FROM golang:1.21-alpine AS builder
WORKDIR /app
COPY go.mod go.sum* ./
RUN go mod download 2>/dev/null || true
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -o ais-generator .

FROM alpine:3.18
WORKDIR /root/
COPY --from=builder /app/ais-generator .
ENV PORT=48333
ENV INTERVAL_MS=3000
EXPOSE 48333
CMD ["./ais-generator"]
