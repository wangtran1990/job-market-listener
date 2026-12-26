# Stage 1: Build Frontend (React + Vite + TypeScript)
FROM node:26-trixie-slim AS fe-builder
WORKDIR /fe

COPY frontend/package.json frontend/package-lock.json* ./
RUN if [ -f package-lock.json ]; then npm ci; else npm install; fi

COPY frontend/ ./
RUN npm run build

# Stage 2: Build Backend (Go binary with embedded frontend)
FROM golang:1.27-trixie AS be-builder
WORKDIR /src

COPY backend/go.mod backend/go.sum* ./
RUN go mod download

COPY backend/ ./
COPY --from=fe-builder /fe/dist ./internal/api/dist

RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/jml ./cmd/jml

# Stage 3a: Lightweight Web Runtime (no Chromium, no Poppler)
FROM debian:trixie-slim AS runtime-web

RUN apt-get update && apt-get install -y --no-install-recommends \
    ca-certificates \
    tzdata \
  && rm -rf /var/lib/apt/lists/*

RUN useradd -m -u 10001 -s /usr/sbin/nologin jml

COPY --from=be-builder /out/jml /usr/local/bin/jml

ENV BIND_ADDR=0.0.0.0 \
    WEB_ONLY=true \
    ENABLE_CV_MATCH=false

EXPOSE 8080
USER jml
ENTRYPOINT ["jml"]
CMD ["serve"]

# Stage 3b: Full Runtime (Debian Trixie Slim + Chromium + Poppler; default target)
FROM debian:trixie-slim AS runtime-full

RUN apt-get update && apt-get install -y --no-install-recommends \
    chromium \
    poppler-utils \
    ca-certificates \
    tzdata \
  && rm -rf /var/lib/apt/lists/*

RUN useradd -m -u 10001 -s /usr/sbin/nologin jml

COPY --from=be-builder /out/jml /usr/local/bin/jml

USER jml
EXPOSE 8080
ENTRYPOINT ["jml"]
CMD ["serve"]
