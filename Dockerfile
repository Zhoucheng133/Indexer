FROM oven/bun:1.4.4 AS frontend
WORKDIR /src/frontend
COPY frontend/package.json frontend/bun.lock ./
RUN bun install --frozen-lockfile
COPY frontend/ ./
RUN bun --bun run build

FROM golang:1.26-bookworm AS backend
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
COPY internal/ ./internal/
# go-sqlite3 requires CGO.
RUN CGO_ENABLED=1 go build -trimpath -ldflags="-s -w" -o /out/indexer .

FROM debian:bookworm-slim
WORKDIR /app
RUN mkdir db data && chown 10001:10001 db data
COPY --from=backend /out/indexer ./indexer
COPY --from=frontend /src/frontend/dist ./frontend/dist
ENV LISTEN_ADDR=0.0.0.0:3000
EXPOSE 3000
USER 10001:10001
ENTRYPOINT ["/app/indexer"]
