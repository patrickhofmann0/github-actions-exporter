FROM golang:1.24 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /exporter ./cmd/github-actions-exporter

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /exporter /exporter
EXPOSE 9101
USER nonroot:nonroot
ENTRYPOINT ["/exporter"]
