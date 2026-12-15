# control-pane: see README.md
FROM golang:1.27-alpine AS build
WORKDIR /src
COPY . .
RUN CGO_ENABLED=0 go test ./... && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /control-pane .

# only the static binary: systemctl and journalctl are the host's own, run through /host
FROM scratch
COPY --from=build /control-pane /control-pane
ENTRYPOINT ["/control-pane"]
