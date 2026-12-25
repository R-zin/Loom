# syntax=docker/dockerfile:1
FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/ ./cmd/... && mkdir /out/data

# The fake rate-limited API for the demo: docker build --target mockupstream
FROM gcr.io/distroless/static-debian12:nonroot AS mockupstream
COPY --from=build /out/mockupstream /mockupstream
EXPOSE 9000
ENTRYPOINT ["/mockupstream"]

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/loom /loom
COPY --from=build --chown=nonroot:nonroot /out/data /data
# The metrics listener stays on loopback unless LOOM_OPS_ADDR says otherwise.
ENV LOOM_DATABASE_URL=sqlite:/data/loom.db
VOLUME /data
EXPOSE 8080
HEALTHCHECK --interval=10s --timeout=4s --start-period=10s CMD ["/loom", "healthcheck"]
ENTRYPOINT ["/loom"]
