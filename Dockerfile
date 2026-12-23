# syntax=docker/dockerfile:1

FROM golang:1.27.5-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/venicevote ./cmd/server && mkdir /out/data

# Sam program, certyfikaty i strefy czasowe: bez powłoki i menedżera pakietów.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/venicevote /venicevote
# Nowy wolumen przejmuje właściciela tego katalogu.
COPY --from=build --chown=65532:65532 /out/data /data
ENV DB_PATH=/data/venicevote.db
EXPOSE 8082
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 CMD ["/venicevote", "health"]
ENTRYPOINT ["/venicevote"]
