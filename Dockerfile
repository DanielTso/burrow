# Build: docker build -t burrow:latest .
# Run:   scripts/burrow-docker            (see README)
FROM golang:1.27 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=docker
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /burrow ./cmd/burrow

FROM gcr.io/distroless/static:nonroot
COPY --from=build /burrow /burrow
ENV BURROW_HOME=/data
VOLUME /data
ENTRYPOINT ["/burrow"]
