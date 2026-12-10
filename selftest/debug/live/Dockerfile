FROM golang:1.27.4-bookworm AS build
WORKDIR /src
COPY stalled.go ./
RUN CGO_ENABLED=0 go build -gcflags='all=-N -l' -o /stalled-worker stalled.go \
    && CGO_ENABLED=0 GOBIN=/bin go install github.com/go-delve/delve/cmd/dlv@v1.27.2

FROM ubuntu:26.04
RUN apt-get update && apt-get install -y --no-install-recommends python3-minimal \
    && rm -rf /var/lib/apt/lists/*
COPY --from=build /bin/dlv /stalled-worker /usr/local/bin/
COPY parent.py /usr/local/bin/parent.py
