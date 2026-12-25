FROM golang:1.27-alpine AS builder

WORKDIR /src

COPY src/go.mod src/go.sum ./
RUN go mod download

COPY src/ .
RUN go build -ldflags="-s -w" -o /gomailtest ./cmd/gomailtest


FROM alpine:3.21

RUN apk add --no-cache ca-certificates tzdata

COPY --from=builder /gomailtest /usr/local/bin/gomailtest

EXPOSE 8080

ENTRYPOINT ["gomailtest"]
CMD ["serve"]
