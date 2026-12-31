# Build frontend, then compile the self-contained Go service.
FROM node:22-alpine AS frontend-build
WORKDIR /src/frontend
COPY frontend/package*.json ./
RUN npm ci
COPY frontend/ ./
RUN npm run build

FROM golang:1.26-alpine AS backend-build
WORKDIR /src/backend
COPY backend/go.mod backend/go.sum ./
RUN go mod download
COPY backend/ ./
COPY --from=frontend-build /src/frontend/dist/ ./web/
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/emby-panel-lite .

FROM alpine:3.21
RUN addgroup -S embypanellite && adduser -S -G embypanellite embypanellite
WORKDIR /app
COPY --from=backend-build /out/emby-panel-lite /app/emby-panel-lite
RUN mkdir -p /data && chown -R embypanellite:embypanellite /data /app
USER embypanellite
ENV DATA_DIR=/data \
    LISTEN_ADDR=0.0.0.0:58442 \
    PROXY_ADDR=0.0.0.0:58443
EXPOSE 58442 58443
VOLUME ["/data"]
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 CMD wget -qO- http://127.0.0.1:58442/api/health || exit 1
ENTRYPOINT ["/app/emby-panel-lite"]
